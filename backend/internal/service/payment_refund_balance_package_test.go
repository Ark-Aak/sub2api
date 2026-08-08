package service

import (
	"context"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

func TestPrepareBalancePackageRefundRevokesEntitlementWithoutBalanceDeduction(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	svc := &PaymentService{entClient: client}
	order := &dbent.PaymentOrder{ID: 71, UserID: 9, Amount: 20}
	plan := &RefundPlan{OrderID: order.ID, Order: order, RefundAmount: order.Amount}

	mock.ExpectQuery(`SELECT id,status FROM user_balance_packages WHERE source_order_id=\$1`).
		WithArgs(order.ID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(17), BalancePackageStatusActive))

	early := svc.prepareBalancePackageRefundDeduction(context.Background(), order, plan, false)
	require.Nil(t, early)
	require.EqualValues(t, 17, plan.BalancePackageID)
	require.Equal(t, BalancePackageStatusActive, plan.BalancePackagePreviousStatus)
	require.Zero(t, plan.BalancePackageAmountToDeduct)
	require.Zero(t, plan.BalanceToDeduct)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyBalancePackageRefundRevokesEntitlementWithoutUpdatingUserBalance(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	svc := &PaymentService{entClient: client}
	order := &dbent.PaymentOrder{ID: 71, UserID: 9, Amount: 20}
	plan := &RefundPlan{OrderID: order.ID, Order: order, RefundAmount: order.Amount, BalancePackageID: 17}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT status FROM user_balance_packages WHERE id=\$1 FOR UPDATE`).
		WithArgs(int64(17)).
		WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(BalancePackageStatusActive))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM balance_package_holds WHERE package_id=\$1 AND status='held'`).
		WithArgs(int64(17)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(`UPDATE user_balance_packages\s+SET status='refunded',refunded_at=NOW\(\),updated_at=NOW\(\) WHERE id=\$1`).
		WithArgs(int64(17)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)INSERT INTO balance_package_ledger.*entitlement_revoked`).
		WithArgs(int64(9), int64(17), sqlmock.AnyArg(), int64(71), BalancePackageStatusActive).
		WillReturnResult(sqlmock.NewResult(1, 1))
	// This updates only updated_at to invalidate auth caches. A balance column in
	// this statement would make the expectation fail.
	mock.ExpectExec(`UPDATE users SET updated_at=NOW\(\) WHERE id=\$1 AND deleted_at IS NULL`).
		WithArgs(int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, svc.applyBalancePackageRefundDeduction(context.Background(), plan))
	require.Equal(t, BalancePackageStatusActive, plan.BalancePackagePreviousStatus)
	require.Zero(t, plan.BalancePackageAmountToDeduct)
	require.Zero(t, plan.BalanceToDeduct)
	require.NoError(t, mock.ExpectationsWereMet())
}
