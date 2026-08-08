package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

const balancePackagePlanColumns = `
	id, name, description, price, original_price, currency, balance_amount,
	validity_days, validity_unit, daily_limit_usd, weekly_limit_usd,
	monthly_limit_usd, features, product_name, for_sale, sort_order,
	created_at, updated_at`

const syncBalancePackagePlanLimitsSQL = `UPDATE user_balance_packages SET
	daily_limit_usd=CASE WHEN $1 THEN $2 ELSE daily_limit_usd END,
	weekly_limit_usd=CASE WHEN $3 THEN $4 ELSE weekly_limit_usd END,
	monthly_limit_usd=CASE WHEN $5 THEN $6 ELSE monthly_limit_usd END,
	updated_at=CURRENT_TIMESTAMP
	WHERE plan_id=$7
		AND status IN ('active','exhausted')
		AND expires_at>CURRENT_TIMESTAMP
		AND refunded_at IS NULL
		AND voided_at IS NULL
	RETURNING user_id`

type balancePackagePlanScanner interface {
	Scan(dest ...any) error
}

func scanBalancePackagePlan(row balancePackagePlanScanner) (*BalancePackagePlan, error) {
	var p BalancePackagePlan
	if err := row.Scan(
		&p.ID, &p.Name, &p.Description, &p.Price, &p.OriginalPrice, &p.Currency,
		&p.BalanceAmount, &p.ValidityDays, &p.ValidityUnit, &p.DailyLimitUSD,
		&p.WeeklyLimitUSD, &p.MonthlyLimitUSD, &p.Features, &p.ProductName,
		&p.ForSale, &p.SortOrder, &p.CreatedAt, &p.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &p, nil
}

func validateBalancePackagePlan(p *BalancePackagePlan) error {
	if p == nil || strings.TrimSpace(p.Name) == "" {
		return infraerrors.BadRequest("BALANCE_PACKAGE_NAME_REQUIRED", "package name is required")
	}
	if p.Price <= 0 {
		return infraerrors.BadRequest("BALANCE_PACKAGE_PRICE_INVALID", "price must be > 0")
	}
	if p.OriginalPrice != nil && *p.OriginalPrice < 0 {
		return infraerrors.BadRequest("BALANCE_PACKAGE_ORIGINAL_PRICE_INVALID", "original price must be >= 0")
	}
	if p.MonthlyLimitUSD == nil || *p.MonthlyLimitUSD <= 0 {
		return infraerrors.BadRequest("BALANCE_PACKAGE_MONTHLY_LIMIT_REQUIRED", "monthly limit must be > 0")
	}
	if p.ValidityDays <= 0 || strings.TrimSpace(p.ValidityUnit) == "" {
		return infraerrors.BadRequest("BALANCE_PACKAGE_VALIDITY_INVALID", "validity must be > 0")
	}
	for name, limit := range map[string]*float64{
		"daily": p.DailyLimitUSD, "weekly": p.WeeklyLimitUSD, "monthly": p.MonthlyLimitUSD,
	} {
		if limit != nil && *limit <= 0 {
			return infraerrors.BadRequest("BALANCE_PACKAGE_LIMIT_INVALID", name+" limit must be > 0 when configured")
		}
	}
	return nil
}

func balancePackagePlanFromCreate(req CreateBalancePackagePlanRequest) (*BalancePackagePlan, error) {
	currency, err := normalizePlanCurrency(req.Currency)
	if err != nil {
		return nil, err
	}
	monthlyLimit := req.MonthlyLimitUSD
	if monthlyLimit == nil && req.BalanceAmount > 0 {
		monthlyLimit = &req.BalanceAmount
	}
	p := &BalancePackagePlan{
		Name: req.Name, Description: req.Description, Price: req.Price,
		OriginalPrice: req.OriginalPrice, Currency: currency,
		ValidityDays: req.ValidityDays,
		ValidityUnit: req.ValidityUnit, DailyLimitUSD: req.DailyLimitUSD,
		WeeklyLimitUSD: req.WeeklyLimitUSD, MonthlyLimitUSD: monthlyLimit,
		Features: req.Features, ProductName: req.ProductName,
		ForSale: req.ForSale, SortOrder: req.SortOrder,
	}
	if p.MonthlyLimitUSD != nil {
		p.BalanceAmount = *p.MonthlyLimitUSD
	}
	if err := validateBalancePackagePlan(p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *PaymentConfigService) ListBalancePackagePlans(ctx context.Context, forSaleOnly bool) ([]*BalancePackagePlan, error) {
	query := `SELECT ` + balancePackagePlanColumns + ` FROM balance_package_plans`
	if forSaleOnly {
		query += ` WHERE for_sale = TRUE`
	}
	query += ` ORDER BY sort_order ASC, id ASC`
	rows, err := s.entClient.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query balance package plans: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := make([]*BalancePackagePlan, 0)
	for rows.Next() {
		p, scanErr := scanBalancePackagePlan(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (s *PaymentConfigService) GetBalancePackagePlan(ctx context.Context, id int64) (*BalancePackagePlan, error) {
	rows, err := s.entClient.QueryContext(ctx, `SELECT `+balancePackagePlanColumns+` FROM balance_package_plans WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, infraerrors.NotFound("BALANCE_PACKAGE_PLAN_NOT_FOUND", "balance package plan not found")
	}
	p, err := scanBalancePackagePlan(rows)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *PaymentConfigService) CreateBalancePackagePlan(ctx context.Context, req CreateBalancePackagePlanRequest) (*BalancePackagePlan, error) {
	p, err := balancePackagePlanFromCreate(req)
	if err != nil {
		return nil, err
	}
	rows, err := s.entClient.QueryContext(ctx, `
		INSERT INTO balance_package_plans (
			name, description, price, original_price, currency, balance_amount,
			validity_days, validity_unit, daily_limit_usd, weekly_limit_usd,
			monthly_limit_usd, features, product_name, for_sale, sort_order
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		RETURNING `+balancePackagePlanColumns,
		p.Name, p.Description, p.Price, p.OriginalPrice, p.Currency, p.BalanceAmount,
		p.ValidityDays, p.ValidityUnit, p.DailyLimitUSD, p.WeeklyLimitUSD,
		p.MonthlyLimitUSD, p.Features, p.ProductName, p.ForSale, p.SortOrder,
	)
	if err != nil {
		return nil, fmt.Errorf("create balance package plan: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, errors.New("create balance package plan returned no row")
	}
	return scanBalancePackagePlan(rows)
}

func (s *PaymentConfigService) UpdateBalancePackagePlan(ctx context.Context, id int64, req UpdateBalancePackagePlanRequest) (*BalancePackagePlan, error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()

	rows, err := client.QueryContext(txCtx, `SELECT `+balancePackagePlanColumns+`
		FROM balance_package_plans WHERE id=$1 FOR UPDATE`, id)
	if err != nil {
		return nil, fmt.Errorf("lock balance package plan: %w", err)
	}
	if !rows.Next() {
		rowErr := rows.Err()
		_ = rows.Close()
		if rowErr != nil {
			return nil, rowErr
		}
		return nil, infraerrors.NotFound("BALANCE_PACKAGE_PLAN_NOT_FOUND", "balance package plan not found")
	}
	p, err := scanBalancePackagePlan(rows)
	_ = rows.Close()
	if err != nil {
		return nil, err
	}

	dailyLimitChanged := req.DailyLimitUSD != nil
	weeklyLimitChanged := req.WeeklyLimitUSD != nil
	monthlyLimitChanged := req.MonthlyLimitUSD != nil || req.BalanceAmount != nil
	if req.Name != nil {
		p.Name = *req.Name
	}
	if req.Description != nil {
		p.Description = *req.Description
	}
	if req.Price != nil {
		p.Price = *req.Price
	}
	if req.OriginalPrice != nil {
		p.OriginalPrice = req.OriginalPrice
	}
	if req.Currency != nil {
		p.Currency, err = normalizePlanCurrency(*req.Currency)
		if err != nil {
			return nil, err
		}
	}
	if req.ValidityDays != nil {
		p.ValidityDays = *req.ValidityDays
	}
	if req.ValidityUnit != nil {
		p.ValidityUnit = *req.ValidityUnit
	}
	if req.DailyLimitUSD != nil {
		p.DailyLimitUSD = positiveLimitOrNil(*req.DailyLimitUSD)
	}
	if req.WeeklyLimitUSD != nil {
		p.WeeklyLimitUSD = positiveLimitOrNil(*req.WeeklyLimitUSD)
	}
	if req.MonthlyLimitUSD != nil {
		p.MonthlyLimitUSD = positiveLimitOrNil(*req.MonthlyLimitUSD)
	} else if req.BalanceAmount != nil {
		// Accept old clients during a rolling deployment, but treat this field as
		// the monthly limit rather than as a lifetime package balance.
		p.MonthlyLimitUSD = positiveLimitOrNil(*req.BalanceAmount)
	}
	if req.Features != nil {
		p.Features = *req.Features
	}
	if req.ProductName != nil {
		p.ProductName = *req.ProductName
	}
	if req.ForSale != nil {
		p.ForSale = *req.ForSale
	}
	if req.SortOrder != nil {
		p.SortOrder = *req.SortOrder
	}
	if p.MonthlyLimitUSD != nil {
		p.BalanceAmount = *p.MonthlyLimitUSD
	}
	if err := validateBalancePackagePlan(p); err != nil {
		return nil, err
	}
	rows, err = client.QueryContext(txCtx, `
		UPDATE balance_package_plans SET
			name=$1, description=$2, price=$3, original_price=$4, currency=$5,
			balance_amount=$6, validity_days=$7, validity_unit=$8,
			daily_limit_usd=$9, weekly_limit_usd=$10, monthly_limit_usd=$11,
			features=$12, product_name=$13, for_sale=$14, sort_order=$15, updated_at=CURRENT_TIMESTAMP
		WHERE id=$16 RETURNING `+balancePackagePlanColumns,
		p.Name, p.Description, p.Price, p.OriginalPrice, p.Currency,
		p.BalanceAmount, p.ValidityDays, p.ValidityUnit, p.DailyLimitUSD,
		p.WeeklyLimitUSD, p.MonthlyLimitUSD, p.Features, p.ProductName,
		p.ForSale, p.SortOrder, id,
	)
	if err != nil {
		return nil, fmt.Errorf("update balance package plan: %w", err)
	}
	if !rows.Next() {
		rowErr := rows.Err()
		_ = rows.Close()
		if rowErr != nil {
			return nil, rowErr
		}
		return nil, infraerrors.NotFound("BALANCE_PACKAGE_PLAN_NOT_FOUND", "balance package plan not found")
	}
	updatedPlan, err := scanBalancePackagePlan(rows)
	_ = rows.Close()
	if err != nil {
		return nil, err
	}

	affectedUsers := make(map[int64]struct{})
	if dailyLimitChanged || weeklyLimitChanged || monthlyLimitChanged {
		rows, err = client.QueryContext(txCtx, syncBalancePackagePlanLimitsSQL,
			dailyLimitChanged, p.DailyLimitUSD,
			weeklyLimitChanged, p.WeeklyLimitUSD,
			monthlyLimitChanged, p.MonthlyLimitUSD,
			id,
		)
		if err != nil {
			return nil, fmt.Errorf("sync balance package plan limits: %w", err)
		}
		for rows.Next() {
			var userID int64
			if err := rows.Scan(&userID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			affectedUsers[userID] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.balanceCacheInvalidator != nil {
		for userID := range affectedUsers {
			if err := s.balanceCacheInvalidator.InvalidateUserBalance(ctx, userID); err != nil {
				logger.LegacyPrintf("service.payment_config", "Warning: invalidate balance cache after package limit update failed for user %d: %v", userID, err)
			}
		}
	}
	return updatedPlan, nil
}

func positiveLimitOrNil(value float64) *float64 {
	if value <= 0 {
		return nil
	}
	return &value
}

func (s *PaymentConfigService) DeleteBalancePackagePlan(ctx context.Context, id int64) error {
	var pending int
	rows, err := s.entClient.QueryContext(ctx, `
		SELECT COUNT(*) FROM payment_orders
		WHERE plan_id=$1 AND order_type=$2 AND status IN ('PENDING','PAID','RECHARGING')`,
		id, payment.OrderTypeBalancePackage,
	)
	if err != nil {
		return err
	}
	if rows.Next() {
		err = rows.Scan(&pending)
	}
	_ = rows.Close()
	if err != nil {
		return err
	}
	if pending > 0 {
		return infraerrors.Conflict("PENDING_ORDERS", fmt.Sprintf("this package has %d in-progress orders", pending))
	}
	res, err := s.entClient.ExecContext(ctx, `DELETE FROM balance_package_plans WHERE id=$1`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return infraerrors.NotFound("BALANCE_PACKAGE_PLAN_NOT_FOUND", "balance package plan not found")
	}
	return nil
}

const effectiveBalancePackageAmountSQL = `LEAST(
	CASE WHEN p.daily_limit_usd IS NULL THEN 1e100::numeric
		WHEN p.daily_window_start IS NULL OR p.daily_window_start + INTERVAL '24 hours' <= NOW() THEN p.daily_limit_usd
		ELSE GREATEST(p.daily_limit_usd - p.daily_usage_usd, 0) END,
	CASE WHEN p.weekly_limit_usd IS NULL THEN 1e100::numeric
		WHEN p.weekly_window_start IS NULL OR p.weekly_window_start + INTERVAL '7 days' <= NOW() THEN p.weekly_limit_usd
		ELSE GREATEST(p.weekly_limit_usd - p.weekly_usage_usd, 0) END,
	CASE WHEN p.monthly_limit_usd IS NULL THEN 0
		WHEN p.monthly_window_start IS NULL OR p.monthly_window_start + INTERVAL '30 days' <= NOW() THEN p.monthly_limit_usd
		ELSE GREATEST(p.monthly_limit_usd - p.monthly_usage_usd, 0) END
)`

const userBalancePackageSelectSQL = `
		p.id,p.user_id,p.plan_id,p.source_order_id,p.name,p.status,p.total_amount,p.remaining_amount,
		CASE WHEN p.status='active' AND p.starts_at<=NOW() AND p.expires_at>NOW()
			THEN ` + effectiveBalancePackageAmountSQL + ` ELSE 0 END,
		p.daily_limit_usd,p.weekly_limit_usd,p.monthly_limit_usd,
		CASE WHEN p.daily_window_start IS NULL OR p.daily_window_start + INTERVAL '24 hours' <= NOW() THEN 0 ELSE p.daily_usage_usd END,
		CASE WHEN p.weekly_window_start IS NULL OR p.weekly_window_start + INTERVAL '7 days' <= NOW() THEN 0 ELSE p.weekly_usage_usd END,
		CASE WHEN p.monthly_window_start IS NULL OR p.monthly_window_start + INTERVAL '30 days' <= NOW() THEN 0 ELSE p.monthly_usage_usd END,
		p.daily_window_start,p.weekly_window_start,p.monthly_window_start,p.starts_at,p.expires_at,p.created_at,p.updated_at`

func scanUserBalancePackage(row balancePackagePlanScanner) (*UserBalancePackage, error) {
	var p UserBalancePackage
	if err := row.Scan(userBalancePackageScanDestinations(&p)...); err != nil {
		return nil, err
	}
	return &p, nil
}

func userBalancePackageScanDestinations(p *UserBalancePackage) []any {
	return []any{
		&p.ID, &p.UserID, &p.PlanID, &p.SourceOrderID, &p.Name, &p.Status,
		&p.TotalAmount, &p.RemainingAmount, &p.EffectiveAvailable, &p.DailyLimitUSD,
		&p.WeeklyLimitUSD, &p.MonthlyLimitUSD, &p.DailyUsageUSD, &p.WeeklyUsageUSD,
		&p.MonthlyUsageUSD, &p.DailyWindowStart, &p.WeeklyWindowStart, &p.MonthlyWindowStart,
		&p.StartsAt, &p.ExpiresAt, &p.CreatedAt, &p.UpdatedAt,
	}
}

func (s *PaymentConfigService) ListUserBalancePackages(ctx context.Context, userID int64) ([]*UserBalancePackage, error) {
	_, _ = s.entClient.ExecContext(ctx, `UPDATE user_balance_packages SET status='expired', updated_at=NOW() WHERE user_id=$1 AND status='active' AND expires_at <= NOW()`, userID)
	rows, err := s.entClient.QueryContext(ctx, `SELECT `+userBalancePackageSelectSQL+`
		FROM user_balance_packages p WHERE p.user_id=$1 ORDER BY p.expires_at ASC,p.id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]*UserBalancePackage, 0)
	for rows.Next() {
		p, scanErr := scanUserBalancePackage(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (s *PaymentConfigService) ListAdminBalancePackages(ctx context.Context, params AdminBalancePackageListParams) ([]*UserBalancePackage, int64, error) {
	page := params.Page
	if page <= 0 {
		page = 1
	}
	pageSize := params.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}

	status := strings.ToLower(strings.TrimSpace(params.Status))
	if status != "" && status != BalancePackageStatusActive && status != BalancePackageStatusExhausted &&
		status != BalancePackageStatusExpired && status != BalancePackageStatusRefunded && status != BalancePackageStatusVoided {
		return nil, 0, infraerrors.BadRequest("BALANCE_PACKAGE_STATUS_INVALID", "invalid balance package status")
	}
	keyword := strings.TrimSpace(params.Keyword)
	if len(keyword) > 200 {
		return nil, 0, infraerrors.BadRequest("BALANCE_PACKAGE_KEYWORD_TOO_LONG", "keyword is too long")
	}

	_, _ = s.entClient.ExecContext(ctx, `UPDATE user_balance_packages SET status='expired', updated_at=NOW()
		WHERE status='active' AND expires_at <= NOW()`)

	where := ` WHERE u.deleted_at IS NULL`
	args := make([]any, 0, 5)
	addArg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if status != "" {
		where += ` AND p.status=` + addArg(status)
	}
	if params.PlanID > 0 {
		where += ` AND p.plan_id=` + addArg(params.PlanID)
	}
	if keyword != "" {
		placeholder := addArg("%" + keyword + "%")
		where += ` AND (u.email ILIKE ` + placeholder + ` OR COALESCE(u.username,'') ILIKE ` + placeholder +
			` OR p.name ILIKE ` + placeholder + ` OR p.id::text ILIKE ` + placeholder + `)`
	}

	var total int64
	rows, err := s.entClient.QueryContext(ctx, `SELECT COUNT(*) FROM user_balance_packages p JOIN users u ON u.id=p.user_id`+where, args...)
	if err != nil {
		return nil, 0, err
	}
	if rows.Next() {
		err = rows.Scan(&total)
	} else if rows.Err() != nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		return nil, 0, err
	}

	limitPlaceholder := addArg(pageSize)
	offsetPlaceholder := addArg((page - 1) * pageSize)
	rows, err = s.entClient.QueryContext(ctx, `SELECT `+userBalancePackageSelectSQL+`,u.email,COALESCE(u.username,'')
		FROM user_balance_packages p JOIN users u ON u.id=p.user_id`+where+`
		ORDER BY CASE p.status WHEN 'active' THEN 0 WHEN 'exhausted' THEN 1 WHEN 'expired' THEN 2 WHEN 'voided' THEN 3 ELSE 4 END,
			p.expires_at ASC,p.id ASC LIMIT `+limitPlaceholder+` OFFSET `+offsetPlaceholder, args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]*UserBalancePackage, 0)
	for rows.Next() {
		var p UserBalancePackage
		destinations := append(userBalancePackageScanDestinations(&p), &p.UserEmail, &p.UserUsername)
		if err := rows.Scan(destinations...); err != nil {
			return nil, 0, err
		}
		result = append(result, &p)
	}
	return result, total, rows.Err()
}

func (s *PaymentConfigService) GetUserBalancePackage(ctx context.Context, id int64) (*UserBalancePackage, error) {
	_, _ = s.entClient.ExecContext(ctx, `UPDATE user_balance_packages SET status='expired', updated_at=NOW() WHERE id=$1 AND status='active' AND expires_at <= NOW()`, id)
	rows, err := s.entClient.QueryContext(ctx, `SELECT `+userBalancePackageSelectSQL+`
		FROM user_balance_packages p WHERE p.id=$1`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, infraerrors.NotFound("BALANCE_PACKAGE_NOT_FOUND", "balance package not found")
	}
	return scanUserBalancePackage(rows)
}

func (s *PaymentConfigService) GetBalancePackageSummary(ctx context.Context, userID int64) (*BalancePackageSummary, error) {
	rows, err := s.entClient.QueryContext(ctx, `SELECT u.balance,
		COALESCE(SUM(CASE WHEN p.status='active' AND p.starts_at<=NOW() AND p.expires_at>NOW()
			THEN `+effectiveBalancePackageAmountSQL+` ELSE 0 END),0),
		COUNT(*) FILTER (WHERE p.status='active' AND p.starts_at<=NOW() AND p.expires_at>NOW())
		FROM users u LEFT JOIN user_balance_packages p ON p.user_id=u.id
		WHERE u.id=$1 AND u.deleted_at IS NULL GROUP BY u.id,u.balance`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, ErrUserNotFound
	}
	var out BalancePackageSummary
	if err := rows.Scan(&out.PermanentBalance, &out.PackageAvailable, &out.ActivePackageCount); err != nil {
		return nil, err
	}
	out.TotalAvailable = out.PermanentBalance + out.PackageAvailable
	return &out, nil
}

// Keep imports used on older Go/driver combinations where nullable timestamp
// scans are materialized through database/sql.
var _ = sql.ErrNoRows
var _ = time.Second
