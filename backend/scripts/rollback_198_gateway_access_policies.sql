-- Manual rollback for migration 198. Run only after stopping application nodes
-- that use these columns. This script intentionally removes feature data.

DROP INDEX IF EXISTS idx_groups_unavailable_fallback_group_id;
DROP INDEX IF EXISTS idx_groups_session_isolation_enabled;
DROP INDEX IF EXISTS groups_platform_default_active_unique;

ALTER TABLE channel_model_pricing DROP COLUMN IF EXISTS fast_mode_multiplier;

ALTER TABLE groups DROP CONSTRAINT IF EXISTS groups_unavailable_fallback_group_id_fkey;
ALTER TABLE groups
    DROP COLUMN IF EXISTS allowed_client_protocols,
    DROP COLUMN IF EXISTS unavailable_fallback_group_id,
    DROP COLUMN IF EXISTS session_isolation_enabled,
    DROP COLUMN IF EXISTS is_default;

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_api_key_limit_non_negative;
ALTER TABLE users DROP COLUMN IF EXISTS api_key_limit;

ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_fast_mode_policy_check;
ALTER TABLE api_keys
    DROP COLUMN IF EXISTS fallback_to_default_group_when_unavailable,
    DROP COLUMN IF EXISTS model_mapping,
    DROP COLUMN IF EXISTS fast_mode_policy;
