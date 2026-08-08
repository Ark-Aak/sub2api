package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
)

// A window-based subscription has no refundable remaining balance. Preparing a
// refund therefore records the entitlement to revoke and never charges the
// user's permanent balance for usage that already occurred.
func (s *PaymentService) prepareBalancePackageRefundDeduction(ctx context.Context, o *dbent.PaymentOrder, p *RefundPlan, force bool) *RefundResult {
	p.DeductionType = payment.DeductionTypeBalancePackage
	rows, err := s.entClient.QueryContext(ctx, `SELECT id,status FROM user_balance_packages WHERE source_order_id=$1`, o.ID)
	if err != nil {
		if force {
			return nil
		}
		return &RefundResult{Success: false, Warning: "cannot load user subscription, use force", RequireForce: true}
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if force {
			return nil
		}
		return &RefundResult{Success: false, Warning: "subscription no longer exists, use force", RequireForce: true}
	}
	if err := rows.Scan(&p.BalancePackageID, &p.BalancePackagePreviousStatus); err != nil {
		if force {
			p.BalancePackageID = 0
			return nil
		}
		return &RefundResult{Success: false, Warning: "cannot load user subscription, use force", RequireForce: true}
	}
	p.BalancePackageAmountToDeduct = 0
	p.BalanceToDeduct = 0
	return nil
}

func (s *PaymentService) applyBalancePackageRefundDeduction(ctx context.Context, p *RefundPlan) error {
	if p == nil || p.Order == nil {
		return errors.New("invalid subscription refund plan")
	}
	if p.BalancePackageID <= 0 {
		return nil
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()

	rows, err := client.QueryContext(txCtx, `SELECT status FROM user_balance_packages WHERE id=$1 FOR UPDATE`, p.BalancePackageID)
	if err != nil {
		return err
	}
	var previousStatus string
	if rows.Next() {
		err = rows.Scan(&previousStatus)
	} else if err = rows.Err(); err == nil {
		err = errors.New("subscription not found")
	}
	_ = rows.Close()
	if err != nil {
		return err
	}
	if previousStatus == BalancePackageStatusRefunded {
		return tx.Commit()
	}
	if err := ensureNoActiveBalancePackageHolds(txCtx, client, p.BalancePackageID); err != nil {
		return err
	}
	p.BalancePackagePreviousStatus = previousStatus
	if _, err := client.ExecContext(txCtx, `UPDATE user_balance_packages
		SET status='refunded',refunded_at=NOW(),updated_at=NOW() WHERE id=$1`, p.BalancePackageID); err != nil {
		return err
	}
	requestID := fmt.Sprintf("refund:%d:%d", p.OrderID, time.Now().UnixNano())
	if _, err := client.ExecContext(txCtx, `INSERT INTO balance_package_ledger
		(user_id,package_id,request_id,api_key_id,entry_type,source_type,source_id,amount,balance_after,metadata)
		VALUES($1,$2,$3,0,'refund','package',$2,0,0,
			jsonb_build_object('order_id',$4::bigint,'entitlement_revoked',true,'status_before',$5::text))`,
		p.Order.UserID, p.BalancePackageID, requestID, p.OrderID, previousStatus); err != nil {
		return err
	}
	if err := touchBalancePackageUser(txCtx, client, p.Order.UserID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateBalancePackageCache(ctx, p.Order.UserID)
	return nil
}

func (s *PaymentService) rollbackBalancePackageRefundDeduction(ctx context.Context, p *RefundPlan) error {
	if p == nil || p.Order == nil {
		return errors.New("invalid subscription refund rollback")
	}
	if p.BalancePackageID <= 0 {
		return nil
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()

	rows, err := client.QueryContext(txCtx, `SELECT status,expires_at FROM user_balance_packages WHERE id=$1 FOR UPDATE`, p.BalancePackageID)
	if err != nil {
		return err
	}
	var currentStatus string
	var expiresAt time.Time
	if rows.Next() {
		err = rows.Scan(&currentStatus, &expiresAt)
	} else if err = rows.Err(); err == nil {
		err = errors.New("subscription not found")
	}
	_ = rows.Close()
	if err != nil {
		return err
	}
	if currentStatus != BalancePackageStatusRefunded {
		return tx.Commit()
	}
	restoredStatus := p.BalancePackagePreviousStatus
	if restoredStatus == "" || restoredStatus == BalancePackageStatusRefunded || restoredStatus == BalancePackageStatusExhausted {
		restoredStatus = BalancePackageStatusActive
	}
	if !expiresAt.After(time.Now()) {
		restoredStatus = BalancePackageStatusExpired
	}
	if _, err := client.ExecContext(txCtx, `UPDATE user_balance_packages
		SET status=$1,refunded_at=NULL,updated_at=NOW() WHERE id=$2`, restoredStatus, p.BalancePackageID); err != nil {
		return err
	}
	requestID := fmt.Sprintf("refund_rollback:%d:%d", p.OrderID, time.Now().UnixNano())
	availableAfter, err := loadAdminBalancePackageAvailable(txCtx, client, p.BalancePackageID)
	if err != nil {
		return err
	}
	if _, err := client.ExecContext(txCtx, `INSERT INTO balance_package_ledger
		(user_id,package_id,request_id,api_key_id,entry_type,source_type,source_id,amount,balance_after,metadata)
		VALUES($1,$2,$3,0,'release','package',$2,0,$4,
			jsonb_build_object('order_id',$5::bigint,'reason','refund_rollback','entitlement_restored',true))`,
		p.Order.UserID, p.BalancePackageID, requestID, availableAfter, p.OrderID); err != nil {
		return err
	}
	if err := touchBalancePackageUser(txCtx, client, p.Order.UserID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateBalancePackageCache(ctx, p.Order.UserID)
	return nil
}

func (s *PaymentService) invalidateBalancePackageCache(ctx context.Context, userID int64) {
	if s != nil && s.redeemService != nil && s.redeemService.billingCacheService != nil {
		_ = s.redeemService.billingCacheService.InvalidateUserBalance(ctx, userID)
	}
}
