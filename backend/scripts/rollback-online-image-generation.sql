BEGIN;

DROP INDEX IF EXISTS usage_logs_usage_source_created_at_idx;
ALTER TABLE usage_logs DROP CONSTRAINT IF EXISTS usage_logs_usage_source_check;
ALTER TABLE usage_logs DROP COLUMN IF EXISTS usage_source;

DROP INDEX IF EXISTS api_keys_online_image_identity_unique;
ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_purpose_check;
ALTER TABLE api_keys DROP COLUMN IF EXISTS purpose;

COMMIT;
