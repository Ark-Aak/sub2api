ALTER TABLE api_keys
    ADD COLUMN purpose VARCHAR(32) NOT NULL DEFAULT 'user';

ALTER TABLE api_keys
    ADD CONSTRAINT api_keys_purpose_check
    CHECK (purpose IN ('user', 'online_image'));

CREATE UNIQUE INDEX api_keys_online_image_identity_unique
    ON api_keys (user_id, group_id)
    WHERE purpose = 'online_image' AND deleted_at IS NULL;

ALTER TABLE usage_logs
    ADD COLUMN usage_source VARCHAR(32) NOT NULL DEFAULT 'api';

ALTER TABLE usage_logs
    ADD CONSTRAINT usage_logs_usage_source_check
    CHECK (usage_source IN ('api', 'online_image'));

CREATE INDEX usage_logs_usage_source_created_at_idx
    ON usage_logs (usage_source, created_at DESC);
