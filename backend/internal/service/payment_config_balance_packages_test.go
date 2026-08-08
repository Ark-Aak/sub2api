package service

import (
	"context"
	"database/sql/driver"
	"regexp"
	"sort"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

type balancePackageInvalidatorStub struct {
	userIDs []int64
}

func (s *balancePackageInvalidatorStub) InvalidateUserBalance(_ context.Context, userID int64) error {
	s.userIDs = append(s.userIDs, userID)
	return nil
}

func TestUpdateBalancePackagePlanPropagatesLimitsToCurrentPackages(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	invalidator := &balancePackageInvalidatorStub{}
	svc := NewPaymentConfigService(client, nil, nil)
	svc.SetBalancePackageCacheInvalidator(invalidator)

	now := time.Now().UTC()
	oldPlan := balancePackagePlanTestRow(now, 5.0, 20.0, 50.0)
	updatedPlan := balancePackagePlanTestRow(now.Add(time.Second), 12.0, nil, 40.0)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT\s+id, name,.*FROM balance_package_plans WHERE id=\$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(oldPlan)
	mock.ExpectQuery(`(?s)UPDATE balance_package_plans SET.*WHERE id=\$16 RETURNING`).
		WithArgs(balancePackagePlanUpdateArgs(12.0, nil, 40.0)...).
		WillReturnRows(updatedPlan)
	mock.ExpectQuery(`(?s)UPDATE user_balance_packages SET.*daily_limit_usd=CASE WHEN \$1 THEN \$2 ELSE daily_limit_usd END.*weekly_limit_usd=CASE WHEN \$3 THEN \$4 ELSE weekly_limit_usd END.*monthly_limit_usd=CASE WHEN \$5 THEN \$6 ELSE monthly_limit_usd END.*status IN \('active','exhausted'\).*expires_at>CURRENT_TIMESTAMP.*refunded_at IS NULL.*voided_at IS NULL.*RETURNING user_id`).
		WithArgs(true, 12.0, true, nil, true, 40.0, int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(101)).AddRow(int64(102)).AddRow(int64(101)))
	mock.ExpectCommit()

	zero := 0.0
	daily := 12.0
	monthly := 40.0
	plan, err := svc.UpdateBalancePackagePlan(context.Background(), 7, UpdateBalancePackagePlanRequest{
		DailyLimitUSD:   &daily,
		WeeklyLimitUSD:  &zero,
		MonthlyLimitUSD: &monthly,
	})
	require.NoError(t, err)
	require.NotNil(t, plan.DailyLimitUSD)
	require.InDelta(t, 12.0, *plan.DailyLimitUSD, 0.000001)
	require.Nil(t, plan.WeeklyLimitUSD, "zero clears the plan and issued-package weekly limit")
	require.NotNil(t, plan.MonthlyLimitUSD)
	require.InDelta(t, 40.0, *plan.MonthlyLimitUSD, 0.000001)

	sort.Slice(invalidator.userIDs, func(i, j int) bool { return invalidator.userIDs[i] < invalidator.userIDs[j] })
	require.Equal(t, []int64{101, 102}, invalidator.userIDs, "each affected user's spendable balance cache is invalidated once")
	require.NoError(t, mock.ExpectationsWereMet())
}

func balancePackagePlanTestRow(updatedAt time.Time, daily, weekly, monthly any) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "name", "description", "price", "original_price", "currency", "balance_amount",
		"validity_days", "validity_unit", "daily_limit_usd", "weekly_limit_usd", "monthly_limit_usd",
		"features", "product_name", "for_sale", "sort_order", "created_at", "updated_at",
	}).AddRow(
		int64(7), "Existing", "description", 10.0, nil, "USD", monthly,
		30, "days", daily, weekly, monthly, "features", "product", true, 1,
		updatedAt.Add(-time.Hour), updatedAt,
	)
}

func balancePackagePlanUpdateArgs(daily, weekly, monthly any) []driver.Value {
	return []driver.Value{
		"Existing", "description", 10.0, nil, "USD", monthly,
		30, "days", daily, weekly, monthly, "features", "product", true, 1, int64(7),
	}
}

func TestUpdateBalancePackagePlanLimitSyncDoesNotTouchUsageColumns(t *testing.T) {
	require.NotContains(t, syncBalancePackagePlanLimitsSQL, "daily_usage_usd")
	require.NotContains(t, syncBalancePackagePlanLimitsSQL, "weekly_usage_usd")
	require.NotContains(t, syncBalancePackagePlanLimitsSQL, "monthly_usage_usd")
	require.NotContains(t, syncBalancePackagePlanLimitsSQL, "window_start")
	require.True(t, regexp.MustCompile(`daily_limit_usd=CASE`).MatchString(syncBalancePackagePlanLimitsSQL))
}
