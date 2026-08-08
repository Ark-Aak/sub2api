//go:build balance_smoke

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func smokeDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("SUB2API_SMOKE_DSN")
	if dsn == "" {
		t.Skip("SUB2API_SMOKE_DSN is not set")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, db.PingContext(ctx))
	require.NoError(t, ApplyMigrations(ctx, db))
	return db
}

func smokeID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

func smokeUser(t *testing.T, db *sql.DB, balance float64) int64 {
	t.Helper()
	var id int64
	err := db.QueryRow(`INSERT INTO users (email,password_hash,balance) VALUES ($1,'smoke',$2) RETURNING id`,
		fmt.Sprintf("balance-package-smoke-%d@example.com", time.Now().UnixNano()), balance).Scan(&id)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM users WHERE id=$1`, id) })
	return id
}

func smokePackage(t *testing.T, db *sql.DB, userID int64, legacyRemaining, daily, weekly, monthly float64, expires time.Time) int64 {
	t.Helper()
	var id int64
	err := db.QueryRow(`INSERT INTO user_balance_packages
		(user_id,name,status,total_amount,remaining_amount,daily_limit_usd,weekly_limit_usd,monthly_limit_usd,starts_at,expires_at)
		VALUES ($1,'smoke package','active',$2,$3,NULLIF($4,0),NULLIF($5,0),$2,NOW(),$6) RETURNING id`,
		userID, monthly, legacyRemaining, daily, weekly, expires).Scan(&id)
	require.NoError(t, err)
	return id
}

func smokeBalance(t *testing.T, db *sql.DB, userID int64) float64 {
	t.Helper()
	var balance float64
	require.NoError(t, db.QueryRow(`SELECT balance FROM users WHERE id=$1`, userID).Scan(&balance))
	return balance
}

func smokePaymentService(t *testing.T, db *sql.DB) *service.PaymentService {
	t.Helper()
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	configService := service.NewPaymentConfigService(client, nil, nil)
	return service.NewPaymentService(client, nil, nil, nil, configService, nil, nil, nil)
}

func TestBalancePackageAdminSmoke_GrantResetExpiryVoidAndRestore(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	adminID := smokeUser(t, db, 0)
	userID := smokeUser(t, db, 0)
	paymentService := smokePaymentService(t, db)

	var planID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO balance_package_plans
		(name,price,currency,balance_amount,validity_days,validity_unit,daily_limit_usd,monthly_limit_usd)
		VALUES ('admin smoke',10,'USD',50,30,'days',17,50) RETURNING id`).Scan(&planID))

	pkg, err := paymentService.AdminGrantBalancePackage(ctx, adminID, service.AdminGrantBalancePackageRequest{
		UserID: userID, PlanID: planID, Reason: "admin smoke grant",
	})
	require.NoError(t, err)
	require.InDelta(t, 50, pkg.RemainingAmount, 0.000000001)

	_, err = db.ExecContext(ctx, `UPDATE user_balance_packages
		SET daily_usage_usd=1.25,weekly_usage_usd=2.25,monthly_usage_usd=3.25,
		    daily_window_start=NOW(),weekly_window_start=NOW(),monthly_window_start=NOW()
		WHERE id=$1`, pkg.ID)
	require.NoError(t, err)
	pkg, err = paymentService.AdminResetBalancePackageUsage(ctx, adminID, pkg.ID, service.AdminResetBalancePackageUsageRequest{
		Daily: true, Monthly: true, Reason: "reset selected windows",
	})
	require.NoError(t, err)
	require.Zero(t, pkg.DailyUsageUSD)
	require.InDelta(t, 2.25, pkg.WeeklyUsageUSD, 0.000000001)
	require.Zero(t, pkg.MonthlyUsageUSD)

	newExpiry := time.Now().UTC().Add(45 * 24 * time.Hour).Truncate(time.Microsecond)
	pkg, err = paymentService.AdminUpdateBalancePackageExpiry(ctx, adminID, pkg.ID, service.AdminUpdateBalancePackageExpiryRequest{
		ExpiresAt: newExpiry, Reason: "support extension",
	})
	require.NoError(t, err)
	require.WithinDuration(t, newExpiry, pkg.ExpiresAt, time.Microsecond)

	_, err = db.ExecContext(ctx, `INSERT INTO balance_package_holds
		(batch_id,api_key_id,user_id,package_id,source_type,source_id,hold_amount)
		VALUES ('admin-smoke-hold',1,$1,$2,'package',$2,1)`, userID, pkg.ID)
	require.NoError(t, err)
	_, err = paymentService.AdminVoidBalancePackage(ctx, adminID, pkg.ID, service.AdminBalancePackageReasonRequest{Reason: "must wait for hold"})
	require.Error(t, err)
	_, err = db.ExecContext(ctx, `DELETE FROM balance_package_holds WHERE package_id=$1`, pkg.ID)
	require.NoError(t, err)

	pkg, err = paymentService.AdminVoidBalancePackage(ctx, adminID, pkg.ID, service.AdminBalancePackageReasonRequest{Reason: "void for support"})
	require.NoError(t, err)
	require.Equal(t, service.BalancePackageStatusVoided, pkg.Status)
	pkg, err = paymentService.AdminRestoreBalancePackage(ctx, adminID, pkg.ID, service.AdminBalancePackageReasonRequest{Reason: "restore for support"})
	require.NoError(t, err)
	require.Equal(t, service.BalancePackageStatusActive, pkg.Status)

	packages, err := paymentService.AdminListUserBalancePackages(ctx, userID)
	require.NoError(t, err)
	require.Len(t, packages, 1)

	secondPackage, err := paymentService.AdminGrantBalancePackage(ctx, adminID, service.AdminGrantBalancePackageRequest{
		UserID: userID, PlanID: planID, Reason: "second concurrent package",
	})
	require.NoError(t, err)
	require.NotEqual(t, pkg.ID, secondPackage.ID)
	pageOne, total, err := paymentService.AdminListBalancePackages(ctx, service.AdminBalancePackageListParams{
		Page: 1, PageSize: 1, Keyword: "balance-package-smoke", Status: service.BalancePackageStatusActive, PlanID: planID,
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, pageOne, 1)
	require.NotEmpty(t, pageOne[0].UserEmail)
	pageTwo, total, err := paymentService.AdminListBalancePackages(ctx, service.AdminBalancePackageListParams{
		Page: 2, PageSize: 1, Keyword: "balance-package-smoke", Status: service.BalancePackageStatusActive, PlanID: planID,
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, pageTwo, 1)
	require.NotEqual(t, pageOne[0].ID, pageTwo[0].ID)

	var auditEntries int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM balance_package_ledger
		WHERE package_id=$1 AND entry_type='admin_adjustment'`, pkg.ID).Scan(&auditEntries))
	require.Equal(t, 5, auditEntries)
}

func TestBalancePackagePlanSmoke_UpdateLimitsPropagatesWithoutResettingUsage(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	userID := smokeUser(t, db, 0)

	var planID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO balance_package_plans
		(name,price,currency,balance_amount,validity_days,validity_unit,daily_limit_usd,weekly_limit_usd,monthly_limit_usd)
		VALUES ('limit propagation smoke',10,'USD',100,30,'days',5,20,50) RETURNING id`).Scan(&planID))
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM balance_package_plans WHERE id=$1`, planID) })

	windowStart := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	insertPackage := func(status string, remaining float64, expiresAt time.Time) int64 {
		t.Helper()
		var packageID int64
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_balance_packages
			(user_id,plan_id,name,status,total_amount,remaining_amount,
			 daily_limit_usd,weekly_limit_usd,monthly_limit_usd,
			 daily_usage_usd,weekly_usage_usd,monthly_usage_usd,
			 daily_window_start,weekly_window_start,monthly_window_start,starts_at,expires_at)
			VALUES ($1,$2,'limit propagation package',$3,100,$4,5,20,50,1.25,2.5,3.75,$5,$5,$5,NOW(),$6)
			RETURNING id`, userID, planID, status, remaining, windowStart, expiresAt).Scan(&packageID))
		return packageID
	}

	activeID := insertPackage(service.BalancePackageStatusActive, 80, time.Now().Add(24*time.Hour))
	exhaustedID := insertPackage(service.BalancePackageStatusExhausted, 0, time.Now().Add(24*time.Hour))
	expiredID := insertPackage(service.BalancePackageStatusExpired, 80, time.Now().Add(24*time.Hour))
	voidedID := insertPackage(service.BalancePackageStatusVoided, 80, time.Now().Add(24*time.Hour))
	pastID := insertPackage(service.BalancePackageStatusActive, 80, time.Now().Add(-time.Hour))

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	configService := service.NewPaymentConfigService(client, nil, nil)
	daily := 12.0
	weekly := 0.0
	monthly := 40.0
	plan, err := configService.UpdateBalancePackagePlan(ctx, planID, service.UpdateBalancePackagePlanRequest{
		DailyLimitUSD: &daily, WeeklyLimitUSD: &weekly, MonthlyLimitUSD: &monthly,
	})
	require.NoError(t, err)
	require.InDelta(t, 12, *plan.DailyLimitUSD, 0.000001)
	require.Nil(t, plan.WeeklyLimitUSD)
	require.InDelta(t, 40, *plan.MonthlyLimitUSD, 0.000001)

	assertPackage := func(packageID int64, wantDaily float64, wantWeekly *float64, wantMonthly float64) {
		t.Helper()
		var dailyLimit, monthlyLimit, dailyUsage, weeklyUsage, monthlyUsage float64
		var weeklyLimit *float64
		var dailyStart, weeklyStart, monthlyStart time.Time
		require.NoError(t, db.QueryRowContext(ctx, `SELECT daily_limit_usd,weekly_limit_usd,monthly_limit_usd,
			daily_usage_usd,weekly_usage_usd,monthly_usage_usd,
			daily_window_start,weekly_window_start,monthly_window_start
			FROM user_balance_packages WHERE id=$1`, packageID).Scan(
			&dailyLimit, &weeklyLimit, &monthlyLimit,
			&dailyUsage, &weeklyUsage, &monthlyUsage,
			&dailyStart, &weeklyStart, &monthlyStart,
		))
		require.InDelta(t, wantDaily, dailyLimit, 0.000001)
		if wantWeekly == nil {
			require.Nil(t, weeklyLimit)
		} else {
			require.NotNil(t, weeklyLimit)
			require.InDelta(t, *wantWeekly, *weeklyLimit, 0.000001)
		}
		require.InDelta(t, wantMonthly, monthlyLimit, 0.000001)
		require.InDelta(t, 1.25, dailyUsage, 0.000001)
		require.InDelta(t, 2.5, weeklyUsage, 0.000001)
		require.InDelta(t, 3.75, monthlyUsage, 0.000001)
		require.WithinDuration(t, windowStart, dailyStart, time.Microsecond)
		require.WithinDuration(t, windowStart, weeklyStart, time.Microsecond)
		require.WithinDuration(t, windowStart, monthlyStart, time.Microsecond)
	}

	oldWeekly := 20.0
	assertPackage(activeID, 12, nil, 40)
	assertPackage(exhaustedID, 12, nil, 40)
	assertPackage(expiredID, 5, &oldWeekly, 50)
	assertPackage(voidedID, 5, &oldWeekly, 50)
	assertPackage(pastID, 5, &oldWeekly, 50)
}

func TestBalancePackageSmoke_SplitsByExpiryAndIsIdempotent(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	userID := smokeUser(t, db, 10)
	first := smokePackage(t, db, userID, 0, 0, 0, 2, time.Now().Add(24*time.Hour))
	second := smokePackage(t, db, userID, 0, 0, 0, 3, time.Now().Add(48*time.Hour))
	repo := NewUsageBillingRepository(nil, db)
	requestID := smokeID("smoke-split")
	cmd := &service.UsageBillingCommand{RequestID: requestID, APIKeyID: 77, UserID: userID, BalanceCost: 6}

	result, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.InDelta(t, 5.0, result.PackageCost, 0.000001)
	require.InDelta(t, 1.0, result.PermanentBalanceCost, 0.000001)
	require.InDelta(t, 9.0, *result.NewPermanentBalance, 0.000001)
	require.InDelta(t, 9.0, *result.NewBalance, 0.000001)

	var firstRemaining, secondRemaining float64
	require.NoError(t, db.QueryRow(`SELECT remaining_amount FROM user_balance_packages WHERE id=$1`, first).Scan(&firstRemaining))
	require.NoError(t, db.QueryRow(`SELECT remaining_amount FROM user_balance_packages WHERE id=$1`, second).Scan(&secondRemaining))
	require.InDelta(t, 0, firstRemaining, 0.000001, "legacy remaining value must not be changed")
	require.InDelta(t, 0, secondRemaining, 0.000001, "legacy remaining value must not be changed")
	require.InDelta(t, 9, smokeBalance(t, db, userID), 0.000001)

	retry, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, retry.Applied)
	var ledgerCount int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM balance_package_ledger WHERE request_id=$1`, requestID).Scan(&ledgerCount))
	require.Equal(t, 3, ledgerCount, "two package allocations plus permanent allocation")
}

func TestBalancePackageSmoke_ResetsDailyWeeklyMonthlyWindows(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	userID := smokeUser(t, db, 100)
	packageID := smokePackage(t, db, userID, 0, 2, 5, 8, time.Now().Add(24*time.Hour))
	_, err := db.Exec(`UPDATE user_balance_packages SET
		daily_usage_usd=1,weekly_usage_usd=4,monthly_usage_usd=7,
		daily_window_start=NOW()-INTERVAL '25 hours',weekly_window_start=NOW()-INTERVAL '8 days',monthly_window_start=NOW()-INTERVAL '31 days'
		WHERE id=$1`, packageID)
	require.NoError(t, err)
	repo := NewUsageBillingRepository(nil, db)
	result, err := repo.Apply(ctx, &service.UsageBillingCommand{RequestID: smokeID("smoke-window-reset"), APIKeyID: 78, UserID: userID, BalanceCost: 2})
	require.NoError(t, err)
	require.InDelta(t, 2, result.PackageCost, 0.000001)
	require.InDelta(t, 0, result.PermanentBalanceCost, 0.000001)
	var daily, weekly, monthly float64
	require.NoError(t, db.QueryRow(`SELECT daily_usage_usd,weekly_usage_usd,monthly_usage_usd FROM user_balance_packages WHERE id=$1`, packageID).Scan(&daily, &weekly, &monthly))
	require.InDelta(t, 2, daily, 0.000001)
	require.InDelta(t, 2, weekly, 0.000001)
	require.InDelta(t, 2, monthly, 0.000001)

	// The daily window is now exhausted, so the next dollar falls through to
	// permanent balance while the package remains otherwise spendable.
	result, err = repo.Apply(ctx, &service.UsageBillingCommand{RequestID: smokeID("smoke-window-limit"), APIKeyID: 78, UserID: userID, BalanceCost: 1})
	require.NoError(t, err)
	require.InDelta(t, 0, result.PackageCost, 0.000001)
	require.InDelta(t, 1, result.PermanentBalanceCost, 0.000001)
}

func TestBalancePackageSmoke_ConcurrentBillingCannotOverspendPackage(t *testing.T) {
	db := smokeDB(t)
	db.SetMaxOpenConns(20)
	userID := smokeUser(t, db, 0)
	packageID := smokePackage(t, db, userID, 0, 0, 0, 10, time.Now().Add(24*time.Hour))
	repo := NewUsageBillingRepository(nil, db)

	const requests = 20
	requestPrefix := smokeID("smoke-concurrent")
	var wg sync.WaitGroup
	errs := make(chan error, requests)
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := repo.Apply(context.Background(), &service.UsageBillingCommand{
				RequestID: fmt.Sprintf("%s-%d", requestPrefix, i), APIKeyID: 79, UserID: userID, BalanceCost: 1,
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var remaining, monthlyUsage float64
	require.NoError(t, db.QueryRow(`SELECT remaining_amount,monthly_usage_usd FROM user_balance_packages WHERE id=$1`, packageID).Scan(&remaining, &monthlyUsage))
	require.InDelta(t, 0, remaining, 0.000001, "legacy remaining value must not be changed")
	require.InDelta(t, 10, monthlyUsage, 0.000001, "concurrent billing must not exceed the rolling monthly limit")
	require.InDelta(t, -10, smokeBalance(t, db, userID), 0.000001)
}

func TestBalancePackageSmoke_BatchImageReserveCaptureRelease(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	userID := smokeUser(t, db, 10)
	packageID := smokePackage(t, db, userID, 0, 0, 0, 3, time.Now().Add(24*time.Hour))
	repo := NewUsageBillingRepository(nil, db)
	batchID := smokeID("smoke-batch")

	reserve := &service.BatchImageBalanceHoldCommand{RequestID: service.BatchImageHoldRequestID(batchID), APIKeyID: 80, UserID: userID, BatchID: batchID, HoldAmount: 5}
	result, err := repo.ReserveBatchImageBalance(ctx, reserve)
	require.NoError(t, err)
	require.InDelta(t, 5, *result.FrozenBalance, 0.000001)

	capture := &service.BatchImageBalanceHoldCommand{RequestID: service.BatchImageCaptureRequestID(batchID), APIKeyID: 80, UserID: userID, BatchID: batchID, HoldAmount: 5, ActualAmount: 4}
	result, err = repo.CaptureBatchImageBalance(ctx, capture)
	require.NoError(t, err)
	require.InDelta(t, 9, *result.NewBalance, 0.000001)
	require.InDelta(t, 0, *result.FrozenBalance, 0.000001)
	retry, err := repo.CaptureBatchImageBalance(ctx, capture)
	require.NoError(t, err)
	require.False(t, retry.Applied)

	var packageRemaining float64
	require.NoError(t, db.QueryRow(`SELECT remaining_amount FROM user_balance_packages WHERE id=$1`, packageID).Scan(&packageRemaining))
	require.InDelta(t, 0, packageRemaining, 0.000001)

	// A package-backed hold released before capture restores both amount and
	// the configured rolling-window counters to the same source. Historical
	// counters for windows without a limit must remain untouched.
	releasePackage := smokePackage(t, db, userID, 0, 4, 0, 4, time.Now().Add(24*time.Hour))
	windowStart := time.Now().UTC().Add(-time.Hour)
	_, err = db.Exec(`UPDATE user_balance_packages SET
		daily_limit_usd=NULL,weekly_limit_usd=NULL,
		daily_usage_usd=7,weekly_usage_usd=9,
		daily_window_start=$1,weekly_window_start=$1
		WHERE id=$2`, windowStart, releasePackage)
	require.NoError(t, err)
	releaseBatchID := smokeID("smoke-release")
	reserve2 := &service.BatchImageBalanceHoldCommand{RequestID: service.BatchImageHoldRequestID(releaseBatchID), APIKeyID: 80, UserID: userID, BatchID: releaseBatchID, HoldAmount: 2}
	_, err = repo.ReserveBatchImageBalance(ctx, reserve2)
	require.NoError(t, err)
	release := &service.BatchImageBalanceHoldCommand{RequestID: service.BatchImageReleaseRequestID(releaseBatchID), APIKeyID: 80, UserID: userID, BatchID: releaseBatchID, HoldAmount: 2}
	_, err = repo.ReleaseBatchImageBalance(ctx, release)
	require.NoError(t, err)
	var restored, dailyUsage, weeklyUsage, monthlyUsage float64
	require.NoError(t, db.QueryRow(`SELECT remaining_amount,daily_usage_usd,weekly_usage_usd,monthly_usage_usd FROM user_balance_packages WHERE id=$1`, releasePackage).Scan(&restored, &dailyUsage, &weeklyUsage, &monthlyUsage))
	require.InDelta(t, 0, restored, 0.000001, "legacy remaining value must not be changed")
	require.InDelta(t, 7, dailyUsage, 0.000001, "unlimited daily history must not be released")
	require.InDelta(t, 9, weeklyUsage, 0.000001, "unlimited weekly history must not be released")
	require.InDelta(t, 0, monthlyUsage, 0.000001, "the monthly hold must be released")
}

func TestBalancePackageSmoke_FirstChargeStartsAllRollingWindows(t *testing.T) {
	db := smokeDB(t)
	ctx := context.Background()
	userID := smokeUser(t, db, 0)
	packageID := smokePackage(t, db, userID, 0, 2, 5, 8, time.Now().Add(60*24*time.Hour))
	repo := NewUsageBillingRepository(nil, db)

	before := time.Now().UTC()
	_, err := repo.Apply(ctx, &service.UsageBillingCommand{
		RequestID: smokeID("smoke-first-window"), APIKeyID: 81, UserID: userID, BalanceCost: 1,
	})
	require.NoError(t, err)
	after := time.Now().UTC()

	var dailyStart, weeklyStart, monthlyStart time.Time
	var legacyRemaining float64
	require.NoError(t, db.QueryRow(`SELECT daily_window_start,weekly_window_start,monthly_window_start,remaining_amount
		FROM user_balance_packages WHERE id=$1`, packageID).Scan(&dailyStart, &weeklyStart, &monthlyStart, &legacyRemaining))
	for _, start := range []time.Time{dailyStart, weeklyStart, monthlyStart} {
		require.False(t, start.Before(before))
		require.False(t, start.After(after))
	}
	require.Equal(t, dailyStart, weeklyStart)
	require.Equal(t, dailyStart, monthlyStart)
	require.Zero(t, legacyRemaining)
}
