package repository

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNormalizeBalancePackageWindowsUsesFixedDurations(t *testing.T) {
	start := time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC)
	newPackage := func() *lockedBalancePackage {
		return &lockedBalancePackage{
			dailyLimit: sql.NullFloat64{Float64: 2, Valid: true}, weeklyLimit: sql.NullFloat64{Float64: 5, Valid: true}, monthlyLimit: sql.NullFloat64{Float64: 8, Valid: true},
			dailyUsage: 1, weeklyUsage: 2, monthlyUsage: 3,
			dailyWindowStart: sql.NullTime{Time: start, Valid: true}, weeklyWindowStart: sql.NullTime{Time: start, Valid: true}, monthlyWindowStart: sql.NullTime{Time: start, Valid: true},
		}
	}

	beforeDailyReset := normalizeBalancePackageWindows(newPackage(), start.Add(24*time.Hour-time.Nanosecond))
	require.InDelta(t, 1, beforeDailyReset.dailyUsage, 0.000001)
	require.InDelta(t, 2, beforeDailyReset.weeklyUsage, 0.000001)
	require.InDelta(t, 3, beforeDailyReset.monthlyUsage, 0.000001)

	atDailyReset := normalizeBalancePackageWindows(newPackage(), start.Add(24*time.Hour))
	require.Zero(t, atDailyReset.dailyUsage)
	require.Equal(t, start.Add(24*time.Hour), *atDailyReset.dailyStart)
	require.InDelta(t, 2, atDailyReset.weeklyUsage, 0.000001)
	require.InDelta(t, 3, atDailyReset.monthlyUsage, 0.000001)

	atWeeklyReset := normalizeBalancePackageWindows(newPackage(), start.Add(7*24*time.Hour))
	require.Zero(t, atWeeklyReset.dailyUsage)
	require.Zero(t, atWeeklyReset.weeklyUsage)
	require.Equal(t, start.Add(7*24*time.Hour), *atWeeklyReset.weeklyStart)
	require.InDelta(t, 3, atWeeklyReset.monthlyUsage, 0.000001)

	atMonthlyReset := normalizeBalancePackageWindows(newPackage(), start.Add(30*24*time.Hour))
	require.Zero(t, atMonthlyReset.dailyUsage)
	require.Zero(t, atMonthlyReset.weeklyUsage)
	require.Zero(t, atMonthlyReset.monthlyUsage)
	require.Equal(t, start.Add(30*24*time.Hour), *atMonthlyReset.monthlyStart)
}

func TestBalancePackageAvailableNowUsesOnlyRollingLimits(t *testing.T) {
	p := &lockedBalancePackage{
		dailyLimit: sql.NullFloat64{Float64: 2, Valid: true}, weeklyLimit: sql.NullFloat64{Float64: 10, Valid: true}, monthlyLimit: sql.NullFloat64{Float64: 30, Valid: true},
	}
	w := normalizedPackageWindows{dailyUsage: 0.5, weeklyUsage: 4, monthlyUsage: 7}
	require.InDelta(t, 1.5, balancePackageAvailableNow(p, w), 0.000001)

	p.dailyLimit.Valid = false
	require.InDelta(t, 6, balancePackageAvailableNow(p, w), 0.000001)

	p.weeklyLimit.Valid = false
	require.InDelta(t, 23, balancePackageAvailableNow(p, w), 0.000001)

	p.monthlyLimit.Valid = false
	require.Zero(t, balancePackageAvailableNow(p, w), "a malformed package with no rolling limit must never grant infinite credit")
}
