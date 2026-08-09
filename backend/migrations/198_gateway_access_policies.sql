-- Additive gateway policy controls. Defaults preserve all existing API keys and
-- groups: keys follow request Fast mode, do not auto-fallback, and existing
-- groups retain the protocols accepted before this migration.

ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS fast_mode_policy VARCHAR(32) NOT NULL DEFAULT 'follow_request',
    ADD COLUMN IF NOT EXISTS model_mapping JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS fallback_to_default_group_when_unavailable BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE api_keys
SET fast_mode_policy = 'follow_request'
WHERE fast_mode_policy IS NULL
   OR fast_mode_policy NOT IN ('follow_request', 'force_on', 'force_off');

UPDATE api_keys SET model_mapping = '{}'::jsonb WHERE model_mapping IS NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'api_keys_fast_mode_policy_check'
          AND conrelid = 'api_keys'::regclass
    ) THEN
        ALTER TABLE api_keys
            ADD CONSTRAINT api_keys_fast_mode_policy_check
            CHECK (fast_mode_policy IN ('follow_request', 'force_on', 'force_off'));
    END IF;
END $$;

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS api_key_limit INTEGER NOT NULL DEFAULT 0;

UPDATE users SET api_key_limit = 0 WHERE api_key_limit IS NULL OR api_key_limit < 0;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'users_api_key_limit_non_negative'
          AND conrelid = 'users'::regclass
    ) THEN
        ALTER TABLE users
            ADD CONSTRAINT users_api_key_limit_non_negative CHECK (api_key_limit >= 0);
    END IF;
END $$;

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS is_default BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS session_isolation_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS unavailable_fallback_group_id BIGINT,
    ADD COLUMN IF NOT EXISTS allowed_client_protocols JSONB;

-- Backfill the protocols that each platform accepted before protocol gates
-- existed. NovelAI remains image-only. Composite routes keep all text
-- protocols and are checked again after the concrete route is resolved.
UPDATE groups
SET allowed_client_protocols = CASE platform
    WHEN 'anthropic' THEN '["anthropic_messages","openai_responses","openai_chat_completions"]'::jsonb
    WHEN 'openai' THEN CASE
        WHEN allow_messages_dispatch THEN '["anthropic_messages","openai_responses","openai_chat_completions"]'::jsonb
        ELSE '["openai_responses","openai_chat_completions"]'::jsonb
    END
    WHEN 'gemini' THEN '["anthropic_messages","openai_responses","openai_chat_completions","gemini_generate_content"]'::jsonb
    WHEN 'antigravity' THEN '["anthropic_messages","openai_responses","openai_chat_completions","gemini_generate_content"]'::jsonb
    WHEN 'grok' THEN '["anthropic_messages","openai_responses","openai_chat_completions"]'::jsonb
    WHEN 'composite' THEN '["anthropic_messages","openai_responses","openai_chat_completions","gemini_generate_content"]'::jsonb
    ELSE '[]'::jsonb
END
WHERE allowed_client_protocols IS NULL;

ALTER TABLE groups
    ALTER COLUMN allowed_client_protocols SET DEFAULT '[]'::jsonb,
    ALTER COLUMN allowed_client_protocols SET NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'groups_unavailable_fallback_group_id_fkey'
          AND conrelid = 'groups'::regclass
    ) THEN
        ALTER TABLE groups
            ADD CONSTRAINT groups_unavailable_fallback_group_id_fkey
            FOREIGN KEY (unavailable_fallback_group_id) REFERENCES groups(id) ON DELETE SET NULL;
    END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS groups_platform_default_active_unique
    ON groups(platform)
    WHERE deleted_at IS NULL AND is_default = TRUE AND status = 'active';

CREATE INDEX IF NOT EXISTS idx_groups_session_isolation_enabled
    ON groups(session_isolation_enabled);

CREATE INDEX IF NOT EXISTS idx_groups_unavailable_fallback_group_id
    ON groups(unavailable_fallback_group_id)
    WHERE deleted_at IS NULL AND unavailable_fallback_group_id IS NOT NULL;

ALTER TABLE channel_model_pricing
    ADD COLUMN IF NOT EXISTS fast_mode_multiplier NUMERIC(20,8);

COMMENT ON COLUMN api_keys.model_mapping IS 'Per-key client model alias to internal model mapping';
COMMENT ON COLUMN api_keys.fallback_to_default_group_when_unavailable IS 'Fallback to an explicit/default group when the bound group is inactive or monitored unavailable';
COMMENT ON COLUMN groups.unavailable_fallback_group_id IS 'Preferred fallback group before the same-platform default group';
COMMENT ON COLUMN channel_model_pricing.fast_mode_multiplier IS 'OpenAI Fast billing multiplier; NULL uses the model default Fast price';
