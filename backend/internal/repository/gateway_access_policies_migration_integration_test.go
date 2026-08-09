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

func TestGatewayAccessPoliciesMigration_RoundTrip(t *testing.T) {
	tx := testTx(t)
	ctx := context.Background()

	migrationSQL, err := os.ReadFile(filepath.Join("..", "..", "migrations", "198_gateway_access_policies.sql"))
	require.NoError(t, err)
	rollbackSQL, err := os.ReadFile(filepath.Join("..", "..", "scripts", "rollback_198_gateway_access_policies.sql"))
	require.NoError(t, err)

	_, err = tx.ExecContext(ctx, `
CREATE SCHEMA gateway_access_policies_roundtrip;
SET LOCAL search_path TO gateway_access_policies_roundtrip;

CREATE TABLE api_keys (id BIGSERIAL PRIMARY KEY);
CREATE TABLE users (id BIGSERIAL PRIMARY KEY);
CREATE TABLE groups (
	id BIGSERIAL PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	platform VARCHAR(32) NOT NULL,
	status VARCHAR(32) NOT NULL DEFAULT 'active',
	deleted_at TIMESTAMPTZ,
	allow_messages_dispatch BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE TABLE channel_model_pricing (id BIGSERIAL PRIMARY KEY);

INSERT INTO groups (name, platform, allow_messages_dispatch) VALUES
	('anthropic', 'anthropic', FALSE),
	('openai', 'openai', FALSE),
	('openai-dispatch', 'openai', TRUE),
	('gemini', 'gemini', FALSE),
	('antigravity', 'antigravity', FALSE),
	('grok', 'grok', FALSE),
	('composite', 'composite', FALSE),
	('novelai', 'novelai', FALSE),
	('custom-preserve', 'other', FALSE);
`)
	require.NoError(t, err)

	_, err = tx.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `
UPDATE groups
SET allowed_client_protocols = '["custom"]'::jsonb
WHERE name = 'custom-preserve'
`)
	require.NoError(t, err)

	// A second apply must leave administrator-selected protocols intact.
	_, err = tx.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err)
	assertGatewayAccessPoliciesMigrationState(t, tx, true)

	_, err = tx.ExecContext(ctx, string(rollbackSQL))
	require.NoError(t, err)

	var migrationColumns int
	require.NoError(t, tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM information_schema.columns
WHERE table_schema = current_schema()
  AND (table_name, column_name) IN (
	('api_keys', 'fast_mode_policy'),
	('api_keys', 'model_mapping'),
	('api_keys', 'fallback_to_default_group_when_unavailable'),
	('users', 'api_key_limit'),
	('groups', 'is_default'),
	('groups', 'session_isolation_enabled'),
	('groups', 'unavailable_fallback_group_id'),
	('groups', 'allowed_client_protocols'),
	('channel_model_pricing', 'fast_mode_multiplier')
  )
`).Scan(&migrationColumns))
	require.Zero(t, migrationColumns)

	var groupCount int
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM groups`).Scan(&groupCount))
	require.Equal(t, 9, groupCount, "rollback must preserve pre-existing rows")

	_, err = tx.ExecContext(ctx, string(migrationSQL))
	require.NoError(t, err)
	assertGatewayAccessPoliciesMigrationState(t, tx, false)
}

func assertGatewayAccessPoliciesMigrationState(t *testing.T, tx *sql.Tx, expectCustom bool) {
	t.Helper()
	ctx := context.Background()

	var migrationColumns int
	require.NoError(t, tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM information_schema.columns
WHERE table_schema = current_schema()
  AND (table_name, column_name) IN (
	('api_keys', 'fast_mode_policy'),
	('api_keys', 'model_mapping'),
	('api_keys', 'fallback_to_default_group_when_unavailable'),
	('users', 'api_key_limit'),
	('groups', 'is_default'),
	('groups', 'session_isolation_enabled'),
	('groups', 'unavailable_fallback_group_id'),
	('groups', 'allowed_client_protocols'),
	('channel_model_pricing', 'fast_mode_multiplier')
  )
`).Scan(&migrationColumns))
	require.Equal(t, 9, migrationColumns)

	var constraintCount int
	require.NoError(t, tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM pg_constraint constraint_def
JOIN pg_class table_def ON table_def.oid = constraint_def.conrelid
JOIN pg_namespace namespace_def ON namespace_def.oid = table_def.relnamespace
WHERE namespace_def.nspname = current_schema()
  AND constraint_def.conname IN (
	'api_keys_fast_mode_policy_check',
	'users_api_key_limit_non_negative',
	'groups_unavailable_fallback_group_id_fkey'
  )
`).Scan(&constraintCount))
	require.Equal(t, 3, constraintCount)

	var indexCount int
	require.NoError(t, tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM pg_indexes
WHERE schemaname = current_schema()
  AND indexname IN (
	'groups_platform_default_active_unique',
	'idx_groups_session_isolation_enabled',
	'idx_groups_unavailable_fallback_group_id'
  )
`).Scan(&indexCount))
	require.Equal(t, 3, indexCount)

	protocols := map[string]string{
		"anthropic":       `["anthropic_messages", "openai_responses", "openai_chat_completions"]`,
		"openai":          `["openai_responses", "openai_chat_completions"]`,
		"openai-dispatch": `["anthropic_messages", "openai_responses", "openai_chat_completions"]`,
		"gemini":          `["anthropic_messages", "openai_responses", "openai_chat_completions", "gemini_generate_content"]`,
		"novelai":         `[]`,
	}
	if expectCustom {
		protocols["custom-preserve"] = `["custom"]`
	} else {
		protocols["custom-preserve"] = `[]`
	}
	for name, expected := range protocols {
		var equal bool
		require.NoError(t, tx.QueryRowContext(ctx, `
SELECT allowed_client_protocols = $1::jsonb
FROM groups
WHERE name = $2
`, expected, name).Scan(&equal))
		require.Truef(t, equal, "unexpected protocol backfill for %s", name)
	}
}
