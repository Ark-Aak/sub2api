//go:build integration

package repository

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChannelModelEndpointRestrictionsMigration_RoundTrip(t *testing.T) {
	tx := testTx(t)
	ctx := context.Background()

	migrationSQL, err := os.ReadFile(filepath.Join("..", "..", "migrations", "199_channel_model_endpoint_restrictions.sql"))
	require.NoError(t, err)
	rollbackSQL, err := os.ReadFile(filepath.Join("..", "..", "scripts", "rollback_199_channel_model_endpoint_restrictions.sql"))
	require.NoError(t, err)

	_, err = tx.ExecContext(ctx, `
CREATE SCHEMA channel_model_endpoint_roundtrip;
SET LOCAL search_path TO channel_model_endpoint_roundtrip;
CREATE TABLE channel_model_pricing (id BIGSERIAL PRIMARY KEY);
`)
	require.NoError(t, err)

	_, err = tx.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err, "migration must be idempotent")
	assertChannelModelEndpointMigrationState(t, tx)

	_, err = tx.ExecContext(ctx, `INSERT INTO channel_model_pricing DEFAULT VALUES`)
	require.NoError(t, err)
	var defaultIsEmptyArray bool
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT allowed_endpoints = '[]'::jsonb FROM channel_model_pricing LIMIT 1`).Scan(&defaultIsEmptyArray))
	require.True(t, defaultIsEmptyArray)

	_, err = tx.ExecContext(ctx, `SAVEPOINT reject_non_array`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `UPDATE channel_model_pricing SET allowed_endpoints = 'null'::jsonb`)
	require.Error(t, err, "database constraint must reject non-array JSON")
	_, rollbackErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT reject_non_array`)
	require.NoError(t, rollbackErr)
	_, err = tx.ExecContext(ctx, `RELEASE SAVEPOINT reject_non_array`)
	require.NoError(t, err)

	_, err = tx.ExecContext(ctx, string(rollbackSQL))
	require.NoError(t, err)
	var columnCount int
	require.NoError(t, tx.QueryRowContext(ctx, `
SELECT COUNT(*) FROM information_schema.columns
WHERE table_schema = current_schema()
  AND table_name = 'channel_model_pricing'
  AND column_name = 'allowed_endpoints'
`).Scan(&columnCount))
	require.Zero(t, columnCount)

	_, err = tx.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err)
	assertChannelModelEndpointMigrationState(t, tx)
}

func assertChannelModelEndpointMigrationState(t *testing.T, tx interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) {
	t.Helper()
	ctx := context.Background()
	var columnCount int
	require.NoError(t, tx.QueryRowContext(ctx, `
SELECT COUNT(*) FROM information_schema.columns
WHERE table_schema = current_schema()
  AND table_name = 'channel_model_pricing'
  AND column_name = 'allowed_endpoints'
  AND data_type = 'jsonb'
  AND is_nullable = 'NO'
`).Scan(&columnCount))
	require.Equal(t, 1, columnCount)

	var constraintCount int
	require.NoError(t, tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM pg_constraint constraint_def
JOIN pg_class table_def ON table_def.oid = constraint_def.conrelid
JOIN pg_namespace namespace_def ON namespace_def.oid = table_def.relnamespace
WHERE namespace_def.nspname = current_schema()
  AND table_def.relname = 'channel_model_pricing'
  AND constraint_def.conname = 'channel_model_pricing_allowed_endpoints_array'
`).Scan(&constraintCount))
	require.Equal(t, 1, constraintCount)
}
