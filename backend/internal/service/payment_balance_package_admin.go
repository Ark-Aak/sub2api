package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	adminBalancePackageReasonMaxLength = 1000
)

type lockedAdminBalancePackage struct {
	id        int64
	userID    int64
	status    string
	startsAt  time.Time
	expiresAt time.Time
}

func (s *PaymentService) AdminListUserBalancePackages(ctx context.Context, userID int64) ([]*UserBalancePackage, error) {
	if userID <= 0 {
		return nil, infraerrors.BadRequest("USER_ID_INVALID", "user id is required")
	}
	var exists bool
	rows, err := s.entClient.QueryContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND deleted_at IS NULL)`, userID)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		err = rows.Scan(&exists)
	}
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrUserNotFound
	}
	return s.configService.ListUserBalancePackages(ctx, userID)
}

func (s *PaymentService) AdminListBalancePackages(ctx context.Context, params AdminBalancePackageListParams) ([]*UserBalancePackage, int64, error) {
	return s.configService.ListAdminBalancePackages(ctx, params)
}

func (s *PaymentService) AdminGrantBalancePackage(ctx context.Context, adminID int64, req AdminGrantBalancePackageRequest) (*UserBalancePackage, error) {
	if adminID <= 0 || req.UserID <= 0 || req.PlanID <= 0 {
		return nil, infraerrors.BadRequest("BALANCE_PACKAGE_GRANT_INVALID", "admin, user and plan are required")
	}
	reason, err := validateAdminBalancePackageReason(req.Reason)
	if err != nil {
		return nil, err
	}
	plan, err := s.configService.GetBalancePackagePlan(ctx, req.PlanID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	startsAt := now
	if req.StartsAt != nil {
		startsAt = req.StartsAt.UTC()
	}
	validityDays := psComputeValidityDays(plan.ValidityDays, plan.ValidityUnit)
	if validityDays <= 0 {
		return nil, infraerrors.BadRequest("BALANCE_PACKAGE_VALIDITY_INVALID", "package validity is invalid")
	}
	expiresAt := startsAt.Add(time.Duration(validityDays) * 24 * time.Hour)
	if req.ExpiresAt != nil {
		expiresAt = req.ExpiresAt.UTC()
	}
	if !expiresAt.After(startsAt) || !expiresAt.After(now) {
		return nil, infraerrors.BadRequest("BALANCE_PACKAGE_EXPIRY_INVALID", "expiry must be after the start time and current time")
	}

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	var userExists bool
	rows, err := client.QueryContext(txCtx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND deleted_at IS NULL FOR SHARE)`, req.UserID)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		err = rows.Scan(&userExists)
	}
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	if !userExists {
		return nil, ErrUserNotFound
	}

	rows, err = client.QueryContext(txCtx, `INSERT INTO user_balance_packages
		(user_id,plan_id,name,status,total_amount,remaining_amount,daily_limit_usd,weekly_limit_usd,monthly_limit_usd,starts_at,expires_at)
		VALUES ($1,$2,$3,'active',$4,$4,$5,$6,$7,$8,$9) RETURNING id`,
		req.UserID, plan.ID, plan.Name, plan.BalanceAmount, plan.DailyLimitUSD,
		plan.WeeklyLimitUSD, plan.MonthlyLimitUSD, startsAt, expiresAt)
	if err != nil {
		return nil, err
	}
	var packageID int64
	if rows.Next() {
		err = rows.Scan(&packageID)
	} else if err = rows.Err(); err == nil {
		err = fmt.Errorf("grant balance package returned no row")
	}
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	if err := recordBalancePackageAdminAction(txCtx, client, packageID, req.UserID, adminID, "grant", plan.BalanceAmount, plan.BalanceAmount, reason, map[string]any{
		"plan_id": plan.ID,
	}); err != nil {
		return nil, err
	}
	if err := touchBalancePackageUser(txCtx, client, req.UserID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.invalidateBalancePackageCache(ctx, req.UserID)
	return s.configService.GetUserBalancePackage(ctx, packageID)
}

func (s *PaymentService) AdminResetBalancePackageUsage(ctx context.Context, adminID, packageID int64, req AdminResetBalancePackageUsageRequest) (*UserBalancePackage, error) {
	if !req.Daily && !req.Weekly && !req.Monthly {
		return nil, infraerrors.BadRequest("BALANCE_PACKAGE_RESET_REQUIRED", "select at least one usage window")
	}
	reason, err := validateAdminBalancePackageReason(req.Reason)
	if err != nil {
		return nil, err
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	pkg, err := lockAdminBalancePackage(txCtx, client, packageID)
	if err != nil {
		return nil, err
	}
	if pkg.status == BalancePackageStatusRefunded {
		return nil, infraerrors.Conflict("BALANCE_PACKAGE_REFUNDED", "refunded packages cannot be changed")
	}
	var dailyBefore, weeklyBefore, monthlyBefore float64
	rows, err := client.QueryContext(txCtx, `SELECT daily_usage_usd,weekly_usage_usd,monthly_usage_usd FROM user_balance_packages WHERE id=$1`, packageID)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		err = rows.Scan(&dailyBefore, &weeklyBefore, &monthlyBefore)
	}
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	status := balancePackageStatusAfterAdminChange(pkg.status, pkg.expiresAt, now)
	_, err = client.ExecContext(txCtx, `UPDATE user_balance_packages SET
		daily_usage_usd=CASE WHEN $1 THEN 0 ELSE daily_usage_usd END,
		weekly_usage_usd=CASE WHEN $2 THEN 0 ELSE weekly_usage_usd END,
		monthly_usage_usd=CASE WHEN $3 THEN 0 ELSE monthly_usage_usd END,
		daily_window_start=CASE WHEN $1 THEN $4 ELSE daily_window_start END,
		weekly_window_start=CASE WHEN $2 THEN $4 ELSE weekly_window_start END,
		monthly_window_start=CASE WHEN $3 THEN $4 ELSE monthly_window_start END,
		status=$5,updated_at=NOW() WHERE id=$6`,
		req.Daily, req.Weekly, req.Monthly, now, status, packageID)
	if err != nil {
		return nil, err
	}
	availableAfter, err := loadAdminBalancePackageAvailable(txCtx, client, packageID)
	if err != nil {
		return nil, err
	}
	if err := recordBalancePackageAdminAction(txCtx, client, packageID, pkg.userID, adminID, "reset_usage", 0, availableAfter, reason, map[string]any{
		"daily": req.Daily, "weekly": req.Weekly, "monthly": req.Monthly,
		"daily_before": dailyBefore, "weekly_before": weeklyBefore, "monthly_before": monthlyBefore,
	}); err != nil {
		return nil, err
	}
	return s.commitBalancePackageAdminMutation(ctx, txCtx, tx, client, pkg.userID, packageID)
}

func (s *PaymentService) AdminUpdateBalancePackageExpiry(ctx context.Context, adminID, packageID int64, req AdminUpdateBalancePackageExpiryRequest) (*UserBalancePackage, error) {
	reason, err := validateAdminBalancePackageReason(req.Reason)
	if err != nil {
		return nil, err
	}
	if req.ExpiresAt.IsZero() {
		return nil, infraerrors.BadRequest("BALANCE_PACKAGE_EXPIRY_REQUIRED", "expiry is required")
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	pkg, err := lockAdminBalancePackage(txCtx, client, packageID)
	if err != nil {
		return nil, err
	}
	if pkg.status == BalancePackageStatusRefunded {
		return nil, infraerrors.Conflict("BALANCE_PACKAGE_REFUNDED", "refunded packages cannot be changed")
	}
	expiresAt := req.ExpiresAt.UTC()
	if !expiresAt.After(pkg.startsAt) {
		return nil, infraerrors.BadRequest("BALANCE_PACKAGE_EXPIRY_INVALID", "expiry must be after the package start time")
	}
	status := balancePackageStatusAfterAdminChange(pkg.status, expiresAt, time.Now().UTC())
	if _, err := client.ExecContext(txCtx, `UPDATE user_balance_packages SET expires_at=$1,status=$2,updated_at=NOW() WHERE id=$3`, expiresAt, status, packageID); err != nil {
		return nil, err
	}
	availableAfter, err := loadAdminBalancePackageAvailable(txCtx, client, packageID)
	if err != nil {
		return nil, err
	}
	if err := recordBalancePackageAdminAction(txCtx, client, packageID, pkg.userID, adminID, "update_expiry", 0, availableAfter, reason, map[string]any{
		"expires_at_before": pkg.expiresAt, "expires_at_after": expiresAt,
	}); err != nil {
		return nil, err
	}
	return s.commitBalancePackageAdminMutation(ctx, txCtx, tx, client, pkg.userID, packageID)
}

func (s *PaymentService) AdminVoidBalancePackage(ctx context.Context, adminID, packageID int64, req AdminBalancePackageReasonRequest) (*UserBalancePackage, error) {
	reason, err := validateAdminBalancePackageReason(req.Reason)
	if err != nil {
		return nil, err
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	pkg, err := lockAdminBalancePackage(txCtx, client, packageID)
	if err != nil {
		return nil, err
	}
	if pkg.status == BalancePackageStatusRefunded {
		return nil, infraerrors.Conflict("BALANCE_PACKAGE_REFUNDED", "refunded packages cannot be voided")
	}
	if pkg.status == BalancePackageStatusVoided {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return s.configService.GetUserBalancePackage(ctx, packageID)
	}
	if err := ensureNoActiveBalancePackageHolds(txCtx, client, packageID); err != nil {
		return nil, err
	}
	if _, err := client.ExecContext(txCtx, `UPDATE user_balance_packages SET status='voided',voided_at=NOW(),voided_by=$1,void_reason=$2,updated_at=NOW() WHERE id=$3`, adminID, reason, packageID); err != nil {
		return nil, err
	}
	if err := recordBalancePackageAdminAction(txCtx, client, packageID, pkg.userID, adminID, "void", 0, 0, reason, map[string]any{
		"status_before": pkg.status, "status_after": BalancePackageStatusVoided,
	}); err != nil {
		return nil, err
	}
	return s.commitBalancePackageAdminMutation(ctx, txCtx, tx, client, pkg.userID, packageID)
}

func (s *PaymentService) AdminRestoreBalancePackage(ctx context.Context, adminID, packageID int64, req AdminBalancePackageReasonRequest) (*UserBalancePackage, error) {
	reason, err := validateAdminBalancePackageReason(req.Reason)
	if err != nil {
		return nil, err
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	pkg, err := lockAdminBalancePackage(txCtx, client, packageID)
	if err != nil {
		return nil, err
	}
	if pkg.status != BalancePackageStatusVoided {
		return nil, infraerrors.Conflict("BALANCE_PACKAGE_NOT_VOIDED", "only voided packages can be restored")
	}
	status := balancePackageStatusAfterAdminChange("", pkg.expiresAt, time.Now().UTC())
	if _, err := client.ExecContext(txCtx, `UPDATE user_balance_packages SET status=$1,voided_at=NULL,voided_by=NULL,void_reason='',updated_at=NOW() WHERE id=$2`, status, packageID); err != nil {
		return nil, err
	}
	availableAfter, err := loadAdminBalancePackageAvailable(txCtx, client, packageID)
	if err != nil {
		return nil, err
	}
	if err := recordBalancePackageAdminAction(txCtx, client, packageID, pkg.userID, adminID, "restore", 0, availableAfter, reason, map[string]any{
		"status_before": BalancePackageStatusVoided, "status_after": status,
	}); err != nil {
		return nil, err
	}
	return s.commitBalancePackageAdminMutation(ctx, txCtx, tx, client, pkg.userID, packageID)
}

func validateAdminBalancePackageReason(value string) (string, error) {
	reason := strings.TrimSpace(value)
	if reason == "" {
		return "", infraerrors.BadRequest("BALANCE_PACKAGE_REASON_REQUIRED", "reason is required")
	}
	if len(reason) > adminBalancePackageReasonMaxLength {
		return "", infraerrors.BadRequest("BALANCE_PACKAGE_REASON_TOO_LONG", "reason is too long")
	}
	return reason, nil
}

func lockAdminBalancePackage(ctx context.Context, client *dbent.Client, packageID int64) (*lockedAdminBalancePackage, error) {
	if packageID <= 0 {
		return nil, infraerrors.BadRequest("BALANCE_PACKAGE_ID_INVALID", "balance package id is required")
	}
	rows, err := client.QueryContext(ctx, `SELECT id,user_id,status,starts_at,expires_at
		FROM user_balance_packages WHERE id=$1 FOR UPDATE`, packageID)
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
	var pkg lockedAdminBalancePackage
	if err := rows.Scan(&pkg.id, &pkg.userID, &pkg.status, &pkg.startsAt, &pkg.expiresAt); err != nil {
		return nil, err
	}
	return &pkg, nil
}

func balancePackageStatusAfterAdminChange(current string, expiresAt, now time.Time) string {
	if current == BalancePackageStatusRefunded || current == BalancePackageStatusVoided {
		return current
	}
	if !expiresAt.After(now) {
		return BalancePackageStatusExpired
	}
	return BalancePackageStatusActive
}

func loadAdminBalancePackageAvailable(ctx context.Context, client *dbent.Client, packageID int64) (float64, error) {
	rows, err := client.QueryContext(ctx, `SELECT CASE
		WHEN p.status='active' AND p.starts_at<=NOW() AND p.expires_at>NOW()
		THEN `+effectiveBalancePackageAmountSQL+` ELSE 0 END
		FROM user_balance_packages p WHERE p.id=$1`, packageID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, infraerrors.NotFound("BALANCE_PACKAGE_NOT_FOUND", "balance package not found")
	}
	var available float64
	if err := rows.Scan(&available); err != nil {
		return 0, err
	}
	return available, nil
}

func ensureNoActiveBalancePackageHolds(ctx context.Context, client *dbent.Client, packageID int64) error {
	var heldCount int
	rows, err := client.QueryContext(ctx, `SELECT COUNT(*) FROM balance_package_holds WHERE package_id=$1 AND status='held'`, packageID)
	if err != nil {
		return err
	}
	if rows.Next() {
		err = rows.Scan(&heldCount)
	}
	_ = rows.Close()
	if err != nil {
		return err
	}
	if heldCount > 0 {
		return infraerrors.Conflict("BALANCE_PACKAGE_HELD", "package has unsettled batch image holds")
	}
	return nil
}

func recordBalancePackageAdminAction(ctx context.Context, client *dbent.Client, packageID, userID, adminID int64, action string, amount, balanceAfter float64, reason string, extra map[string]any) error {
	metadata := map[string]any{
		"action":   action,
		"admin_id": adminID,
		"reason":   reason,
	}
	for key, value := range extra {
		metadata[key] = value
	}
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	requestID := fmt.Sprintf("admin:%s:%d:%d", action, packageID, time.Now().UnixNano())
	_, err = client.ExecContext(ctx, `INSERT INTO balance_package_ledger
		(user_id,package_id,request_id,api_key_id,entry_type,source_type,source_id,amount,balance_after,metadata)
		VALUES ($1,$2,$3,0,'admin_adjustment','package',$2,$4,$5,$6::jsonb)`,
		userID, packageID, requestID, amount, balanceAfter, string(metadataJSON))
	return err
}

func touchBalancePackageUser(ctx context.Context, client *dbent.Client, userID int64) error {
	result, err := client.ExecContext(ctx, `UPDATE users SET updated_at=NOW() WHERE id=$1 AND deleted_at IS NULL`, userID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrUserNotFound
	}
	return nil
}

func (s *PaymentService) commitBalancePackageAdminMutation(ctx, txCtx context.Context, tx *dbent.Tx, client *dbent.Client, userID, packageID int64) (*UserBalancePackage, error) {
	if err := touchBalancePackageUser(txCtx, client, userID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.invalidateBalancePackageCache(ctx, userID)
	return s.configService.GetUserBalancePackage(ctx, packageID)
}
