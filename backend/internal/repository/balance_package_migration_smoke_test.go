//go:build balance_smoke

package repository

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	dbmigrations "github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func TestBalancePackageSchemaMigration_DoesNotMutateLegacySubscriptions(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	userID := smokeUser(t, db, 0)

	var groupID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups
		(name,status,subscription_type,daily_limit_usd,monthly_limit_usd)
		VALUES ($1,'active','subscription',3,20) RETURNING id`,
		"schema-only-subscription-"+time.Now().Format("150405.000000000")).Scan(&groupID))
	var subscriptionID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions
		(user_id,group_id,starts_at,expires_at,status)
		VALUES ($1,$2,NOW(),NOW()+INTERVAL '30 days','active') RETURNING id`, userID, groupID).Scan(&subscriptionID))
	var planID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans
		(group_id,name,price,validity_days,validity_unit,currency)
		VALUES ($1,'schema-only plan',9.99,30,'days','USD') RETURNING id`, groupID).Scan(&planID))

	migrationSQL, err := dbmigrations.FS.ReadFile("192_balance_packages.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err)

	var subscriptionCount, planCount, groupCount int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_subscriptions WHERE id=$1`, subscriptionID).Scan(&subscriptionCount))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscription_plans WHERE id=$1`, planID).Scan(&planCount))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM groups WHERE id=$1 AND subscription_type='subscription'`, groupID).Scan(&groupCount))
	require.Equal(t, 1, subscriptionCount)
	require.Equal(t, 1, planCount)
	require.Equal(t, 1, groupCount)
}

func TestBalancePackageWindowLimitMigration_PreservesUsageExpiryAndLegacyBalance(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	userID := smokeUser(t, db, 0)

	_, err := db.ExecContext(ctx, `ALTER TABLE balance_package_plans ALTER COLUMN monthly_limit_usd DROP NOT NULL;
		ALTER TABLE balance_package_order_snapshots ALTER COLUMN monthly_limit_usd DROP NOT NULL;
		ALTER TABLE user_balance_packages ALTER COLUMN monthly_limit_usd DROP NOT NULL`)
	require.NoError(t, err)

	var planID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO balance_package_plans
		(name,price,currency,balance_amount,validity_days,validity_unit,monthly_limit_usd)
		VALUES ('migration 196 smoke',10,'USD',12,30,'days',NULL) RETURNING id`).Scan(&planID))
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM balance_package_plans WHERE id=$1`, planID) })

	windowStart := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Microsecond)
	expiresAt := time.Now().UTC().Add(20 * 24 * time.Hour).Truncate(time.Microsecond)
	var packageID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_balance_packages
		(user_id,plan_id,name,status,total_amount,remaining_amount,monthly_limit_usd,
		 daily_usage_usd,weekly_usage_usd,monthly_usage_usd,
		 daily_window_start,weekly_window_start,monthly_window_start,starts_at,expires_at)
		VALUES ($1,$2,'migration 196 package','exhausted',12,0,NULL,1.25,2.5,3.75,$3,$3,$3,NOW(),$4)
		RETURNING id`, userID, planID, windowStart, expiresAt).Scan(&packageID))

	migrationSQL, err := dbmigrations.FS.ReadFile("196_balance_packages_window_limits.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err, "migration must be idempotent")

	var status string
	var monthlyLimit, remaining, dailyUsage, weeklyUsage, monthlyUsage float64
	var migratedDailyStart, migratedWeeklyStart, migratedMonthlyStart, migratedExpiry time.Time
	require.NoError(t, db.QueryRowContext(ctx, `SELECT status,monthly_limit_usd,remaining_amount,
		daily_usage_usd,weekly_usage_usd,monthly_usage_usd,
		daily_window_start,weekly_window_start,monthly_window_start,expires_at
		FROM user_balance_packages WHERE id=$1`, packageID).Scan(
		&status, &monthlyLimit, &remaining, &dailyUsage, &weeklyUsage, &monthlyUsage,
		&migratedDailyStart, &migratedWeeklyStart, &migratedMonthlyStart, &migratedExpiry,
	))
	require.Equal(t, service.BalancePackageStatusActive, status)
	require.InDelta(t, 12, monthlyLimit, 0.000001)
	require.Zero(t, remaining, "legacy remaining balance must be retained for rollback")
	require.InDelta(t, 1.25, dailyUsage, 0.000001)
	require.InDelta(t, 2.5, weeklyUsage, 0.000001)
	require.InDelta(t, 3.75, monthlyUsage, 0.000001)
	require.WithinDuration(t, windowStart, migratedDailyStart, time.Microsecond)
	require.WithinDuration(t, windowStart, migratedWeeklyStart, time.Microsecond)
	require.WithinDuration(t, windowStart, migratedMonthlyStart, time.Microsecond)
	require.WithinDuration(t, expiresAt, migratedExpiry, time.Microsecond)

	var previousStatus string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT previous_status
		FROM balance_package_window_limit_migration_backup WHERE package_id=$1`, packageID).Scan(&previousStatus))
	require.Equal(t, service.BalancePackageStatusExhausted, previousStatus)
}

func TestLegacySubscriptionCutover_ConvertsRemapsBacksUpAndHardDeletes(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	userID := smokeUser(t, db, 0)

	_, _ = db.ExecContext(ctx, `DELETE FROM legacy_subscription_cutover_runs_192`)
	_, _ = db.ExecContext(ctx, `DELETE FROM legacy_subscription_backup_192`)
	_, _ = db.ExecContext(ctx, `DELETE FROM legacy_subscription_ops_remediation_runs_193`)
	_, _ = db.ExecContext(ctx, `DELETE FROM legacy_subscription_ops_backup_193`)
	_, err := db.ExecContext(ctx, `
		DELETE FROM user_subscriptions;
		DELETE FROM subscription_plans;
		DELETE FROM groups WHERE subscription_type='subscription'`)
	require.NoError(t, err)

	var targetGroupID int64
	err = db.QueryRowContext(ctx, `SELECT id FROM groups WHERE name='GPT-Plus' AND deleted_at IS NULL LIMIT 1`).Scan(&targetGroupID)
	if err != nil {
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups
			(name,status,subscription_type,platform)
			VALUES ('GPT-Plus','active','standard','openai') RETURNING id`).Scan(&targetGroupID))
	}

	var legacyGroupID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups
		(name,status,subscription_type,platform,daily_limit_usd,weekly_limit_usd,monthly_limit_usd)
		VALUES ('Legacy Lite','active','subscription','openai',17,0,50) RETURNING id`).Scan(&legacyGroupID))

	var planID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans
		(group_id,name,description,price,original_price,validity_days,validity_unit,features,product_name,for_sale,sort_order,currency)
		VALUES ($1,'Lite','legacy',4.80,5,30,'days','feature','product',TRUE,0,'CNY') RETURNING id`, legacyGroupID).Scan(&planID))

	startsAt := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Microsecond)
	expiresAt := time.Now().UTC().Add(20 * 24 * time.Hour).Truncate(time.Microsecond)
	var validSubscriptionID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions
		(user_id,group_id,starts_at,expires_at,status,daily_usage_usd,weekly_usage_usd,monthly_usage_usd,
		 daily_window_start,weekly_window_start,monthly_window_start)
		VALUES ($1,$2,$3,$4,'active',1.2345678901,2.2345678901,3.2345678901,$3,$3,$3) RETURNING id`,
		userID, legacyGroupID, startsAt, expiresAt).Scan(&validSubscriptionID))
	var invalidSubscriptionID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions
		(user_id,group_id,starts_at,expires_at,status,deleted_at)
		VALUES ($1,$2,$3,$4,'active',NOW()) RETURNING id`, userID, legacyGroupID, startsAt, expiresAt).Scan(&invalidSubscriptionID))

	var accountID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO accounts (name,platform,type)
		VALUES ('cutover account','openai','apikey') RETURNING id`).Scan(&accountID))
	_, err = db.ExecContext(ctx, `INSERT INTO account_groups (account_id,group_id) VALUES ($1,$2),($1,$3)`, accountID, targetGroupID, legacyGroupID)
	require.NoError(t, err)

	var apiKeyID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys (user_id,key,name,group_id)
		VALUES ($1,$2,'cutover key',$3) RETURNING id`, userID, "sk-cutover-"+time.Now().Format("150405000000000"), legacyGroupID).Scan(&apiKeyID))
	var usageLogID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO usage_logs
		(user_id,api_key_id,account_id,model,input_tokens,output_tokens,total_cost,actual_cost,group_id,subscription_id)
		VALUES ($1,$2,$3,'gpt-test',1,1,0.01,0.01,$4,$5) RETURNING id`,
		userID, apiKeyID, accountID, legacyGroupID, validSubscriptionID).Scan(&usageLogID))

	opsBucket := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC).
		Add(time.Duration(time.Now().UnixNano()%1_000_000) * time.Hour)
	var opsErrorID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO ops_error_logs
		(error_phase,error_type,severity,status_code,is_business_limited,group_id,platform,created_at)
		VALUES ('upstream','cutover_test','error',500,FALSE,$1,'openai',$2) RETURNING id`, legacyGroupID, opsBucket.Add(5*time.Minute)).Scan(&opsErrorID))
	_, err = db.ExecContext(ctx, `UPDATE usage_logs SET created_at=$1 WHERE id=$2`, opsBucket.Add(10*time.Minute), usageLogID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO ops_metrics_hourly
		(bucket_start,platform,group_id,success_count,error_count_total,error_count_sla,token_consumed)
		VALUES ($1,'openai',$2,0,0,0,0),($1,'openai',$3,1,1,1,2)`, opsBucket, targetGroupID, legacyGroupID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO ops_metrics_daily
		(bucket_date,platform,group_id,success_count,error_count_total,error_count_sla,token_consumed)
		VALUES ($1,'openai',$2,0,0,0,0),($1,'openai',$3,1,1,1,2)`, opsBucket.Format("2006-01-02"), targetGroupID, legacyGroupID)
	require.NoError(t, err)

	script, err := os.ReadFile(cutoverScriptPath(t))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(script))
	require.NoError(t, err)

	var packageID int64
	var dailyUsage, weeklyUsage, monthlyUsage, remaining float64
	var migratedExpiry time.Time
	require.NoError(t, db.QueryRowContext(ctx, `SELECT id,daily_usage_usd,weekly_usage_usd,monthly_usage_usd,remaining_amount,expires_at
		FROM user_balance_packages WHERE legacy_subscription_id=$1`, validSubscriptionID).
		Scan(&packageID, &dailyUsage, &weeklyUsage, &monthlyUsage, &remaining, &migratedExpiry))
	require.InDelta(t, 1.2345678901, dailyUsage, 0.00000000001)
	require.InDelta(t, 2.2345678901, weeklyUsage, 0.00000000001)
	require.InDelta(t, 3.2345678901, monthlyUsage, 0.00000000001)
	require.InDelta(t, 46.7654321099, remaining, 0.00000000001)
	require.WithinDuration(t, expiresAt, migratedExpiry, time.Microsecond)

	var invalidPackages int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_balance_packages WHERE legacy_subscription_id=$1`, invalidSubscriptionID).Scan(&invalidPackages))
	require.Zero(t, invalidPackages)

	var keyGroupID, usageGroupID int64
	var usageSubscriptionID *int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT group_id FROM api_keys WHERE id=$1`, apiKeyID).Scan(&keyGroupID))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT group_id,subscription_id FROM usage_logs WHERE id=$1`, usageLogID).Scan(&usageGroupID, &usageSubscriptionID))
	require.Equal(t, targetGroupID, keyGroupID)
	require.Equal(t, targetGroupID, usageGroupID)
	require.Nil(t, usageSubscriptionID)

	for table := range map[string]struct{}{"user_subscriptions": {}, "subscription_plans": {}} {
		var count int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&count))
		require.Zero(t, count, table)
	}
	var legacyGroupCount int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM groups WHERE id=$1`, legacyGroupID).Scan(&legacyGroupCount))
	require.Zero(t, legacyGroupCount)

	var subscriptionBackups, groupBackups, usageBackups int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM legacy_subscription_backup_192 WHERE source_table='user_subscriptions'`).Scan(&subscriptionBackups))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM legacy_subscription_backup_192 WHERE source_table='groups'`).Scan(&groupBackups))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM legacy_subscription_backup_192 WHERE source_table='usage_logs'`).Scan(&usageBackups))
	require.Equal(t, 2, subscriptionBackups)
	require.Equal(t, 1, groupBackups)
	require.Equal(t, 1, usageBackups)

	_, err = db.ExecContext(ctx, string(script))
	require.ErrorContains(t, err, "cut-over has already completed")
	_, _ = db.ExecContext(ctx, `ROLLBACK`)

	remediationScript, err := os.ReadFile(remediationScriptPath(t))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(remediationScript))
	require.NoError(t, err)
	var remediatedErrorGroup int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT group_id FROM ops_error_logs WHERE id=$1`, opsErrorID).Scan(&remediatedErrorGroup))
	require.Equal(t, targetGroupID, remediatedErrorGroup)
	var oldHourly, oldDaily, rebuiltSuccess, rebuiltErrors, rebuiltTokens int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ops_metrics_hourly WHERE bucket_start=$1 AND group_id=$2`, opsBucket, legacyGroupID).Scan(&oldHourly))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ops_metrics_daily WHERE bucket_date=$1 AND group_id=$2`, opsBucket.Format("2006-01-02"), legacyGroupID).Scan(&oldDaily))
	require.Zero(t, oldHourly)
	require.Zero(t, oldDaily)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT success_count,error_count_total,token_consumed FROM ops_metrics_hourly
		WHERE bucket_start=$1 AND platform='openai' AND group_id=$2`, opsBucket, targetGroupID).Scan(&rebuiltSuccess, &rebuiltErrors, &rebuiltTokens))
	require.EqualValues(t, 1, rebuiltSuccess)
	require.EqualValues(t, 1, rebuiltErrors)
	require.EqualValues(t, 2, rebuiltTokens)

	_, err = db.ExecContext(ctx, string(remediationScript))
	require.ErrorContains(t, err, "ops remediation has already completed")
	_, _ = db.ExecContext(ctx, `ROLLBACK`)
	rollbackScript, err := os.ReadFile(remediationRollbackScriptPath(t))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(rollbackScript))
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT group_id FROM ops_error_logs WHERE id=$1`, opsErrorID).Scan(&remediatedErrorGroup))
	require.Equal(t, legacyGroupID, remediatedErrorGroup)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ops_metrics_hourly WHERE bucket_start=$1 AND group_id=$2`, opsBucket, legacyGroupID).Scan(&oldHourly))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ops_metrics_daily WHERE bucket_date=$1 AND group_id=$2`, opsBucket.Format("2006-01-02"), legacyGroupID).Scan(&oldDaily))
	require.EqualValues(t, 1, oldHourly)
	require.EqualValues(t, 1, oldDaily)

	_, _ = db.ExecContext(ctx, `DELETE FROM ops_error_logs WHERE id=$1`, opsErrorID)
	_, _ = db.ExecContext(ctx, `DELETE FROM ops_metrics_hourly WHERE bucket_start=$1`, opsBucket)
	_, _ = db.ExecContext(ctx, `DELETE FROM ops_metrics_daily WHERE bucket_date=$1`, opsBucket.Format("2006-01-02"))
	_, _ = db.ExecContext(ctx, `DELETE FROM legacy_subscription_ops_backup_193`)
	require.Positive(t, packageID)
	require.Positive(t, planID)
}

func cutoverScriptPath(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(filename), "..", "..", "scripts", "cutover-legacy-subscriptions-to-balance-packages.sql")
}

func remediationScriptPath(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(filename), "..", "..", "scripts", "remediate-legacy-subscription-ops-groups.sql")
}

func remediationRollbackScriptPath(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(filename), "..", "..", "scripts", "rollback-legacy-subscription-ops-groups.sql")
}
