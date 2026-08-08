package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const balancePackageEpsilon = 0.00000001

type lockedBalancePackage struct {
	id                 int64
	dailyLimit         sql.NullFloat64
	weeklyLimit        sql.NullFloat64
	monthlyLimit       sql.NullFloat64
	dailyUsage         float64
	weeklyUsage        float64
	monthlyUsage       float64
	dailyWindowStart   sql.NullTime
	weeklyWindowStart  sql.NullTime
	monthlyWindowStart sql.NullTime
}

type normalizedPackageWindows struct {
	dailyUsage, weeklyUsage, monthlyUsage float64
	dailyStart, weeklyStart, monthlyStart *time.Time
}

func deductUsageBillingSpendable(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand, result *service.UsageBillingApplyResult) error {
	if cmd == nil || cmd.BalanceCost <= 0 {
		return nil
	}
	now, err := balancePackageTransactionNow(ctx, tx)
	if err != nil {
		return err
	}
	packages, err := lockSpendableBalancePackages(ctx, tx, cmd.UserID, now)
	if err != nil {
		return err
	}

	remainingCost := cmd.BalanceCost
	for i := range packages {
		if remainingCost <= balancePackageEpsilon {
			break
		}
		p := &packages[i]
		windows := normalizeBalancePackageWindows(p, now)
		available := balancePackageAvailableNow(p, windows)
		if available <= balancePackageEpsilon {
			continue
		}
		allocated := math.Min(remainingCost, available)
		if err := applyBalancePackageUsageAllocation(ctx, tx, cmd, p, windows, allocated); err != nil {
			return err
		}
		result.PackageCost += allocated
		remainingCost -= allocated
	}

	var permanentBalance float64
	if remainingCost > balancePackageEpsilon {
		var sufficient bool
		permanentBalance, sufficient, err = deductUsageBillingBalance(ctx, tx, cmd.UserID, remainingCost)
		if err != nil {
			return err
		}
		result.PermanentBalanceCost = remainingCost
		result.BalanceOverdrafted = !sufficient
		if err := insertBalancePackageLedger(ctx, tx, cmd.UserID, nil, cmd.RequestID, cmd.APIKeyID, "usage", "permanent", 0, remainingCost, permanentBalance, nil); err != nil {
			return err
		}
	} else {
		if err := tx.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1 AND deleted_at IS NULL`, cmd.UserID).Scan(&permanentBalance); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return service.ErrUserNotFound
			}
			return err
		}
	}

	packageAvailable, err := availableBalancePackageAmountTx(ctx, tx, cmd.UserID, now)
	if err != nil {
		return err
	}
	totalBalance := permanentBalance + packageAvailable
	result.NewPermanentBalance = float64Ptr(permanentBalance)
	result.NewBalance = float64Ptr(totalBalance)
	return nil
}

func balancePackageTransactionNow(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT NOW()`).Scan(&now); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

func lockSpendableBalancePackages(ctx context.Context, tx *sql.Tx, userID int64, now time.Time) ([]lockedBalancePackage, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, daily_limit_usd, weekly_limit_usd, monthly_limit_usd,
			daily_usage_usd, weekly_usage_usd, monthly_usage_usd,
			daily_window_start, weekly_window_start, monthly_window_start
		FROM user_balance_packages
		WHERE user_id=$1 AND status='active' AND starts_at <= $2 AND expires_at > $2
		ORDER BY expires_at ASC, id ASC
		FOR UPDATE
	`, userID, now)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]lockedBalancePackage, 0)
	for rows.Next() {
		var p lockedBalancePackage
		if err := rows.Scan(&p.id, &p.dailyLimit, &p.weeklyLimit, &p.monthlyLimit,
			&p.dailyUsage, &p.weeklyUsage, &p.monthlyUsage,
			&p.dailyWindowStart, &p.weeklyWindowStart, &p.monthlyWindowStart); err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func normalizeBalancePackageWindows(p *lockedBalancePackage, now time.Time) normalizedPackageWindows {
	w := normalizedPackageWindows{dailyUsage: p.dailyUsage, weeklyUsage: p.weeklyUsage, monthlyUsage: p.monthlyUsage}
	w.dailyStart = normalizedBalancePackageWindow(p.dailyLimit, p.dailyWindowStart, 24*time.Hour, &w.dailyUsage, now)
	w.weeklyStart = normalizedBalancePackageWindow(p.weeklyLimit, p.weeklyWindowStart, 7*24*time.Hour, &w.weeklyUsage, now)
	w.monthlyStart = normalizedBalancePackageWindow(p.monthlyLimit, p.monthlyWindowStart, 30*24*time.Hour, &w.monthlyUsage, now)
	return w
}

func normalizedBalancePackageWindow(limit sql.NullFloat64, start sql.NullTime, duration time.Duration, usage *float64, now time.Time) *time.Time {
	if !limit.Valid {
		if start.Valid {
			v := start.Time
			return &v
		}
		return nil
	}
	if !start.Valid || !start.Time.Add(duration).After(now) {
		*usage = 0
		v := now
		return &v
	}
	v := start.Time
	return &v
}

func balancePackageAvailableNow(p *lockedBalancePackage, w normalizedPackageWindows) float64 {
	available := math.Inf(1)
	hasLimit := false
	if p.dailyLimit.Valid {
		hasLimit = true
	}
	available = minPackageWindowAvailable(available, p.dailyLimit, w.dailyUsage)
	if p.weeklyLimit.Valid {
		hasLimit = true
	}
	available = minPackageWindowAvailable(available, p.weeklyLimit, w.weeklyUsage)
	if p.monthlyLimit.Valid {
		hasLimit = true
	}
	available = minPackageWindowAvailable(available, p.monthlyLimit, w.monthlyUsage)
	if !hasLimit {
		return 0
	}
	return math.Max(0, available)
}

func minPackageWindowAvailable(current float64, limit sql.NullFloat64, usage float64) float64 {
	if !limit.Valid {
		return current
	}
	return math.Min(current, math.Max(0, limit.Float64-usage))
}

func applyBalancePackageUsageAllocation(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand, p *lockedBalancePackage, w normalizedPackageWindows, amount float64) error {
	dailyUsage, weeklyUsage, monthlyUsage := p.dailyUsage, p.weeklyUsage, p.monthlyUsage
	if p.dailyLimit.Valid {
		dailyUsage = w.dailyUsage + amount
	}
	if p.weeklyLimit.Valid {
		weeklyUsage = w.weeklyUsage + amount
	}
	if p.monthlyLimit.Valid {
		monthlyUsage = w.monthlyUsage + amount
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE user_balance_packages SET
			daily_usage_usd=$1, weekly_usage_usd=$2, monthly_usage_usd=$3,
			daily_window_start=$4, weekly_window_start=$5, monthly_window_start=$6,
			updated_at=NOW()
		WHERE id=$7
	`, dailyUsage, weeklyUsage, monthlyUsage,
		w.dailyStart, w.weeklyStart, w.monthlyStart, p.id)
	if err != nil {
		return err
	}
	if affected, err := res.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return fmt.Errorf("balance package %d disappeared during billing", p.id)
	}
	p.dailyUsage, p.weeklyUsage, p.monthlyUsage = dailyUsage, weeklyUsage, monthlyUsage
	w.dailyUsage, w.weeklyUsage, w.monthlyUsage = dailyUsage, weeklyUsage, monthlyUsage
	availableAfter := balancePackageAvailableNow(p, w)
	packageID := p.id
	if err := insertBalancePackageLedger(ctx, tx, cmd.UserID, &packageID, cmd.RequestID, cmd.APIKeyID, "usage", "package", p.id, amount, availableAfter, nil); err != nil {
		return err
	}
	return nil
}

func insertBalancePackageLedger(ctx context.Context, tx *sql.Tx, userID int64, packageID *int64, requestID string, apiKeyID int64, entryType, sourceType string, sourceID int64, amount, balanceAfter float64, metadata any) error {
	if metadata == nil {
		metadata = "{}"
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO balance_package_ledger
			(user_id,package_id,request_id,api_key_id,entry_type,source_type,source_id,amount,balance_after,metadata)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`, userID, packageID, requestID, apiKeyID, entryType, sourceType, sourceID, amount, balanceAfter, metadata)
	return err
}

func availableBalancePackageAmountTx(ctx context.Context, tx *sql.Tx, userID int64, now time.Time) (float64, error) {
	var amount float64
	err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(LEAST(
			CASE WHEN p.daily_limit_usd IS NULL THEN 1e100::numeric
				WHEN p.daily_window_start IS NULL OR p.daily_window_start + INTERVAL '24 hours' <= $2 THEN p.daily_limit_usd
				ELSE GREATEST(p.daily_limit_usd-p.daily_usage_usd,0) END,
			CASE WHEN p.weekly_limit_usd IS NULL THEN 1e100::numeric
				WHEN p.weekly_window_start IS NULL OR p.weekly_window_start + INTERVAL '7 days' <= $2 THEN p.weekly_limit_usd
				ELSE GREATEST(p.weekly_limit_usd-p.weekly_usage_usd,0) END,
			CASE WHEN p.monthly_limit_usd IS NULL THEN 0
				WHEN p.monthly_window_start IS NULL OR p.monthly_window_start + INTERVAL '30 days' <= $2 THEN p.monthly_limit_usd
				ELSE GREATEST(p.monthly_limit_usd-p.monthly_usage_usd,0) END
		)),0)
		FROM user_balance_packages p
		WHERE p.user_id=$1 AND p.status='active' AND p.starts_at <= $2 AND p.expires_at > $2
	`, userID, now).Scan(&amount)
	return amount, err
}

func float64Ptr(value float64) *float64 { return &value }

func reserveBalancePackageAwareBatchImageBalance(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	if cmd == nil || cmd.HoldAmount <= 0 {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	now, err := balancePackageTransactionNow(ctx, tx)
	if err != nil {
		return nil, err
	}
	packages, err := lockSpendableBalancePackages(ctx, tx, cmd.UserID, now)
	if err != nil {
		return nil, err
	}
	remaining := cmd.HoldAmount
	packageHeld := 0.0
	for i := range packages {
		if remaining <= balancePackageEpsilon {
			break
		}
		p := &packages[i]
		windows := normalizeBalancePackageWindows(p, now)
		available := balancePackageAvailableNow(p, windows)
		if available <= balancePackageEpsilon {
			continue
		}
		amount := math.Min(remaining, available)
		if err := reserveBalancePackageSource(ctx, tx, cmd, p, windows, amount); err != nil {
			return nil, err
		}
		packageHeld += amount
		remaining -= amount
	}

	var permanentBalance, permanentFrozen float64
	if remaining > balancePackageEpsilon {
		err = tx.QueryRowContext(ctx, `
			UPDATE users SET balance=balance-$1, frozen_balance=COALESCE(frozen_balance,0)+$1, updated_at=NOW()
			WHERE id=$2 AND deleted_at IS NULL AND balance >= $1
			RETURNING balance,frozen_balance
		`, remaining, cmd.UserID).Scan(&permanentBalance, &permanentFrozen)
		if errors.Is(err, sql.ErrNoRows) {
			if exists, existsErr := userExistsForBilling(ctx, tx, cmd.UserID); existsErr != nil {
				return nil, existsErr
			} else if !exists {
				return nil, service.ErrUserNotFound
			}
			return nil, service.ErrBatchImageInsufficientBalance
		}
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO balance_package_holds
				(batch_id,api_key_id,user_id,source_type,source_id,hold_amount)
			VALUES ($1,$2,$3,'permanent',0,$4)
		`, cmd.BatchID, cmd.APIKeyID, cmd.UserID, remaining); err != nil {
			return nil, err
		}
		if err := insertBalancePackageLedger(ctx, tx, cmd.UserID, nil, cmd.RequestID, cmd.APIKeyID, "hold", "permanent", 0, remaining, permanentBalance, nil); err != nil {
			return nil, err
		}
	} else {
		if err := tx.QueryRowContext(ctx, `SELECT balance,COALESCE(frozen_balance,0) FROM users WHERE id=$1 AND deleted_at IS NULL`, cmd.UserID).Scan(&permanentBalance, &permanentFrozen); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrUserNotFound
			}
			return nil, err
		}
	}
	packageAvailable, err := availableBalancePackageAmountTx(ctx, tx, cmd.UserID, now)
	if err != nil {
		return nil, err
	}
	totalAvailable := permanentBalance + packageAvailable
	totalFrozen := permanentFrozen + packageHeld
	return &service.BatchImageBalanceHoldResult{NewBalance: float64Ptr(totalAvailable), FrozenBalance: float64Ptr(totalFrozen)}, nil
}

func reserveBalancePackageSource(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand, p *lockedBalancePackage, w normalizedPackageWindows, amount float64) error {
	dailyUsage, weeklyUsage, monthlyUsage := p.dailyUsage, p.weeklyUsage, p.monthlyUsage
	if p.dailyLimit.Valid {
		dailyUsage = w.dailyUsage + amount
	}
	if p.weeklyLimit.Valid {
		weeklyUsage = w.weeklyUsage + amount
	}
	if p.monthlyLimit.Valid {
		monthlyUsage = w.monthlyUsage + amount
	}
	res, err := tx.ExecContext(ctx, `UPDATE user_balance_packages SET
		daily_usage_usd=$1,weekly_usage_usd=$2,monthly_usage_usd=$3,
		daily_window_start=$4,weekly_window_start=$5,monthly_window_start=$6,updated_at=NOW()
		WHERE id=$7`, dailyUsage, weeklyUsage, monthlyUsage, w.dailyStart, w.weeklyStart, w.monthlyStart, p.id)
	if err != nil {
		return err
	}
	if affected, err := res.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return fmt.Errorf("balance package %d disappeared while reserving", p.id)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO balance_package_holds
		(batch_id,api_key_id,user_id,package_id,source_type,source_id,hold_amount,daily_window_start,weekly_window_start,monthly_window_start)
		VALUES ($1,$2,$3,$4,'package',$4,$5,$6,$7,$8)`,
		cmd.BatchID, cmd.APIKeyID, cmd.UserID, p.id, amount, w.dailyStart, w.weeklyStart, w.monthlyStart); err != nil {
		return err
	}
	p.dailyUsage, p.weeklyUsage, p.monthlyUsage = dailyUsage, weeklyUsage, monthlyUsage
	w.dailyUsage, w.weeklyUsage, w.monthlyUsage = dailyUsage, weeklyUsage, monthlyUsage
	availableAfter := balancePackageAvailableNow(p, w)
	packageID := p.id
	if err := insertBalancePackageLedger(ctx, tx, cmd.UserID, &packageID, cmd.RequestID, cmd.APIKeyID, "hold", "package", p.id, amount, availableAfter, nil); err != nil {
		return err
	}
	return nil
}

type lockedBalancePackageHold struct {
	id, sourceID                          int64
	packageID                             sql.NullInt64
	sourceType                            string
	holdAmount                            float64
	dailyStart, weeklyStart, monthlyStart sql.NullTime
}

func balancePackageHoldExists(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (bool, error) {
	if cmd == nil {
		return false, nil
	}
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM balance_package_holds WHERE batch_id=$1 AND api_key_id=$2 LIMIT 1`, cmd.BatchID, cmd.APIKeyID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func settleBalancePackageAwareBatchImageBalance(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand, actualAmount float64, finalStatus string) (*service.BatchImageBalanceHoldResult, error) {
	if actualAmount-cmd.HoldAmount > balancePackageEpsilon {
		return nil, service.ErrBatchImageSettlementCostExceedsHold
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,package_id,source_type,source_id,hold_amount,daily_window_start,weekly_window_start,monthly_window_start
		FROM balance_package_holds WHERE batch_id=$1 AND api_key_id=$2 AND status='held' ORDER BY id ASC FOR UPDATE`, cmd.BatchID, cmd.APIKeyID)
	if err != nil {
		return nil, err
	}
	holds := make([]lockedBalancePackageHold, 0)
	for rows.Next() {
		var h lockedBalancePackageHold
		if err := rows.Scan(&h.id, &h.packageID, &h.sourceType, &h.sourceID, &h.holdAmount, &h.dailyStart, &h.weeklyStart, &h.monthlyStart); err != nil {
			_ = rows.Close()
			return nil, err
		}
		holds = append(holds, h)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(holds) == 0 {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	totalHold := 0.0
	for _, h := range holds {
		totalHold += h.holdAmount
	}
	if math.Abs(totalHold-cmd.HoldAmount) > balancePackageEpsilon {
		return nil, fmt.Errorf("batch image hold allocation mismatch")
	}
	now, err := balancePackageTransactionNow(ctx, tx)
	if err != nil {
		return nil, err
	}

	remainingActual := actualAmount
	for _, h := range holds {
		captured := math.Min(remainingActual, h.holdAmount)
		released := h.holdAmount - captured
		if h.sourceType == "package" {
			if err := settleBalancePackageHoldSource(ctx, tx, cmd, h, captured, released, now); err != nil {
				return nil, err
			}
		} else {
			var sourceBalance float64
			if err := tx.QueryRowContext(ctx, `UPDATE users SET balance=balance+$1,frozen_balance=COALESCE(frozen_balance,0)-$2,updated_at=NOW()
					WHERE id=$3 AND deleted_at IS NULL AND COALESCE(frozen_balance,0)>=$2
					RETURNING balance`, released, h.holdAmount, cmd.UserID).Scan(&sourceBalance); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, errors.New("batch image frozen balance is insufficient")
				}
				return nil, err
			}
			if captured > balancePackageEpsilon {
				if err := insertBalancePackageLedger(ctx, tx, cmd.UserID, nil, cmd.RequestID, cmd.APIKeyID, "capture", "permanent", 0, captured, sourceBalance, nil); err != nil {
					return nil, err
				}
			}
			if released > balancePackageEpsilon {
				if err := insertBalancePackageLedger(ctx, tx, cmd.UserID, nil, cmd.RequestID, cmd.APIKeyID, "release", "permanent", 0, released, sourceBalance, nil); err != nil {
					return nil, err
				}
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE balance_package_holds SET captured_amount=$1,status=$2,updated_at=NOW() WHERE id=$3 AND status='held'`, captured, finalStatus, h.id)
		if err != nil {
			return nil, err
		}
		if affected, err := res.RowsAffected(); err != nil {
			return nil, err
		} else if affected != 1 {
			return nil, fmt.Errorf("batch image hold %d changed during settlement", h.id)
		}
		remainingActual -= captured
	}
	if remainingActual > balancePackageEpsilon {
		return nil, service.ErrBatchImageSettlementCostExceedsHold
	}
	var permanentBalance, permanentFrozen float64
	if err := tx.QueryRowContext(ctx, `SELECT balance,COALESCE(frozen_balance,0) FROM users WHERE id=$1 AND deleted_at IS NULL`, cmd.UserID).Scan(&permanentBalance, &permanentFrozen); err != nil {
		return nil, err
	}
	packageAvailable, err := availableBalancePackageAmountTx(ctx, tx, cmd.UserID, now)
	if err != nil {
		return nil, err
	}
	return &service.BatchImageBalanceHoldResult{NewBalance: float64Ptr(permanentBalance + packageAvailable), FrozenBalance: float64Ptr(permanentFrozen)}, nil
}

func settleBalancePackageHoldSource(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand, h lockedBalancePackageHold, captured, released float64, now time.Time) error {
	if !h.packageID.Valid {
		return errors.New("package hold is missing package id")
	}
	var dailyLimit, weeklyLimit, monthlyLimit sql.NullFloat64
	var dailyUsage, weeklyUsage, monthlyUsage float64
	var dailyStart, weeklyStart, monthlyStart sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT daily_limit_usd,weekly_limit_usd,monthly_limit_usd,daily_usage_usd,weekly_usage_usd,monthly_usage_usd,daily_window_start,weekly_window_start,monthly_window_start
		FROM user_balance_packages WHERE id=$1 FOR UPDATE`, h.packageID.Int64).Scan(&dailyLimit, &weeklyLimit, &monthlyLimit, &dailyUsage, &weeklyUsage, &monthlyUsage, &dailyStart, &weeklyStart, &monthlyStart)
	if err != nil {
		return err
	}
	if released > balancePackageEpsilon {
		if dailyLimit.Valid && sameNullableTime(dailyStart, h.dailyStart) {
			dailyUsage = math.Max(0, dailyUsage-released)
		}
		if weeklyLimit.Valid && sameNullableTime(weeklyStart, h.weeklyStart) {
			weeklyUsage = math.Max(0, weeklyUsage-released)
		}
		if monthlyLimit.Valid && sameNullableTime(monthlyStart, h.monthlyStart) {
			monthlyUsage = math.Max(0, monthlyUsage-released)
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE user_balance_packages SET daily_usage_usd=$1,weekly_usage_usd=$2,monthly_usage_usd=$3,updated_at=NOW() WHERE id=$4`, dailyUsage, weeklyUsage, monthlyUsage, h.packageID.Int64)
	if err != nil {
		return err
	}
	if affected, err := res.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return fmt.Errorf("balance package %d disappeared during settlement", h.packageID.Int64)
	}
	p := &lockedBalancePackage{
		id: h.packageID.Int64, dailyLimit: dailyLimit, weeklyLimit: weeklyLimit, monthlyLimit: monthlyLimit,
		dailyUsage: dailyUsage, weeklyUsage: weeklyUsage, monthlyUsage: monthlyUsage,
		dailyWindowStart: dailyStart, weeklyWindowStart: weeklyStart, monthlyWindowStart: monthlyStart,
	}
	availableAfter := balancePackageAvailableNow(p, normalizeBalancePackageWindows(p, now))
	packageID := h.packageID.Int64
	if captured > balancePackageEpsilon {
		if err := insertBalancePackageLedger(ctx, tx, cmd.UserID, &packageID, cmd.RequestID, cmd.APIKeyID, "capture", "package", packageID, captured, availableAfter, nil); err != nil {
			return err
		}
	}
	if released > balancePackageEpsilon {
		if err := insertBalancePackageLedger(ctx, tx, cmd.UserID, &packageID, cmd.RequestID, cmd.APIKeyID, "release", "package", packageID, released, availableAfter, nil); err != nil {
			return err
		}
	}
	return nil
}

func sameNullableTime(a, b sql.NullTime) bool {
	if a.Valid != b.Valid {
		return false
	}
	return !a.Valid || a.Time.Equal(b.Time)
}
