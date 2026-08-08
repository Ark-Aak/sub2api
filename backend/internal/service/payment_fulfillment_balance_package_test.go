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

func TestRecordBalancePackageGrantCastsJSONMetadataIDs(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	mock.ExpectExec(`(?s)INSERT INTO balance_package_ledger.*jsonb_build_object\('order_id',\$5::bigint,'plan_id',\$6::bigint\)`).
		WithArgs(int64(58), int64(901), "payment_order:81", 12.5, int64(81), int64(7)).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err = recordBalancePackageGrant(context.Background(), client, 58, 901, "payment_order:81", 12.5, 81, 7)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
