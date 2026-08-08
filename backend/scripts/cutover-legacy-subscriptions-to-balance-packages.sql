-- Manual legacy-subscription cut-over. Do not add this file to migrations.FS.
-- Run only after migration 192 is applied and a full pg_dump has completed:
--   psql -X -v ON_ERROR_STOP=1 -f backend/scripts/cutover-legacy-subscriptions-to-balance-packages.sql
--
-- The whole cut-over is transactional. Any failed assertion rolls everything
-- back, including backups made inside this transaction.

BEGIN;

SET LOCAL lock_timeout = '15s';
SET LOCAL statement_timeout = '30min';
SELECT pg_advisory_xact_lock(hashtext('sub2api:legacy-subscription-cutover-192'));

CREATE TEMP TABLE cutover_target_group_192 (
    id BIGINT PRIMARY KEY
) ON COMMIT DROP;

INSERT INTO cutover_target_group_192 (id)
SELECT id
FROM groups
WHERE name = 'GPT-Plus'
  AND subscription_type = 'standard'
  AND status = 'active'
  AND deleted_at IS NULL;

DO $$
DECLARE
    target_count INTEGER;
BEGIN
    SELECT COUNT(*) INTO target_count FROM cutover_target_group_192;
    IF target_count <> 1 THEN
        RAISE EXCEPTION 'cut-over requires exactly one active standard GPT-Plus group; found %', target_count;
    END IF;
END
$$;

CREATE TEMP TABLE cutover_legacy_groups_192 (
    id BIGINT PRIMARY KEY,
    name VARCHAR(100) NOT NULL
) ON COMMIT DROP;

INSERT INTO cutover_legacy_groups_192 (id, name)
SELECT id, name
FROM groups
WHERE subscription_type = 'subscription';

CREATE TEMP TABLE cutover_stats_192 (
    key TEXT PRIMARY KEY,
    value BIGINT NOT NULL
) ON COMMIT DROP;

INSERT INTO cutover_stats_192 (key, value) VALUES
    ('legacy_groups', (SELECT COUNT(*) FROM cutover_legacy_groups_192)),
    ('legacy_plans', (SELECT COUNT(*) FROM subscription_plans)),
    ('valid_subscriptions', (
        SELECT COUNT(*)
        FROM user_subscriptions us
        JOIN groups g ON g.id = us.group_id
        WHERE us.deleted_at IS NULL
          AND us.status = 'active'
          AND us.starts_at <= NOW()
          AND us.expires_at > NOW()
          AND g.deleted_at IS NULL
          AND g.status = 'active'
          AND g.subscription_type = 'subscription'
          AND g.monthly_limit_usd > 0
    )),
    ('invalid_subscriptions', (
        SELECT COUNT(*)
        FROM user_subscriptions
    ) - (
        SELECT COUNT(*)
        FROM user_subscriptions us
        JOIN groups g ON g.id = us.group_id
        WHERE us.deleted_at IS NULL
          AND us.status = 'active'
          AND us.starts_at <= NOW()
          AND us.expires_at > NOW()
          AND g.deleted_at IS NULL
          AND g.status = 'active'
          AND g.subscription_type = 'subscription'
          AND g.monthly_limit_usd > 0
    )),
    ('remapped_api_keys', (
        SELECT COUNT(*) FROM api_keys WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192)
    )),
    ('remapped_usage_logs', (
        SELECT COUNT(*) FROM usage_logs WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192)
    ));

CREATE TABLE IF NOT EXISTS legacy_subscription_backup_192 (
    source_table VARCHAR(64) NOT NULL,
    source_id VARCHAR(128) NOT NULL,
    row_data JSONB NOT NULL,
    backed_up_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (source_table, source_id)
);

CREATE TABLE IF NOT EXISTS legacy_subscription_cutover_runs_192 (
    run_key VARCHAR(64) PRIMARY KEY,
    target_group_id BIGINT NOT NULL,
    report JSONB NOT NULL,
    completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM legacy_subscription_cutover_runs_192
        WHERE run_key = 'legacy-subscriptions-to-balance-packages-v1'
    ) THEN
        RAISE EXCEPTION 'legacy subscription cut-over has already completed';
    END IF;
END
$$;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'user_subscriptions', id::text, to_jsonb(t) FROM user_subscriptions t
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'subscription_plans', id::text, to_jsonb(t) FROM subscription_plans t
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'groups', t.id::text, to_jsonb(t)
FROM groups t
WHERE t.id IN (SELECT id FROM cutover_legacy_groups_192)
   OR t.fallback_group_id IN (SELECT id FROM cutover_legacy_groups_192)
   OR t.fallback_group_id_on_invalid_request IN (SELECT id FROM cutover_legacy_groups_192)
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'api_keys', t.id::text, to_jsonb(t)
FROM api_keys t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'usage_logs', t.id::text, to_jsonb(t)
FROM usage_logs t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'account_groups', t.account_id::text || ':' || t.group_id::text, to_jsonb(t)
FROM account_groups t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'channel_groups', t.id::text, to_jsonb(t)
FROM channel_groups t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'user_allowed_groups', t.user_id::text || ':' || t.group_id::text, to_jsonb(t)
FROM user_allowed_groups t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'user_group_rate_multipliers', t.user_id::text || ':' || t.group_id::text, to_jsonb(t)
FROM user_group_rate_multipliers t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'composite_model_routes', t.id::text, to_jsonb(t)
FROM composite_model_routes t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'content_moderation_logs', t.id::text, to_jsonb(t)
FROM content_moderation_logs t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'prompt_audit_events', t.id::text, to_jsonb(t)
FROM prompt_audit_events t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'prompt_audit_jobs', t.id::text, to_jsonb(t)
FROM prompt_audit_jobs t JOIN cutover_legacy_groups_192 lg ON lg.id = t.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'redeem_codes', t.id::text, to_jsonb(t)
FROM redeem_codes t
WHERE t.type = 'subscription'
   OR t.group_id IN (SELECT id FROM cutover_legacy_groups_192)
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'payment_orders', t.id::text, to_jsonb(t)
FROM payment_orders t
WHERE t.order_type = 'subscription'
   OR t.subscription_group_id IN (SELECT id FROM cutover_legacy_groups_192)
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_backup_192 (source_table, source_id, row_data)
SELECT 'settings', t.key, to_jsonb(t)
FROM settings t
WHERE t.key = 'default_subscriptions'
   OR t.key LIKE 'auth_source_default_%_subscriptions'
   OR t.key IN (
       'subscription_expiry_notify_enabled',
       'purchase_subscription_enabled',
       'purchase_subscription_url',
       'SUBSCRIPTION_USD_TO_CNY_RATE'
   )
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO balance_package_plans (
    name, description, price, original_price, currency, balance_amount,
    validity_days, validity_unit, daily_limit_usd, weekly_limit_usd,
    monthly_limit_usd, features, product_name, for_sale, sort_order,
    created_at, updated_at, legacy_subscription_plan_id
)
SELECT
    sp.name, sp.description, sp.price, sp.original_price, sp.currency,
    g.monthly_limit_usd, sp.validity_days, sp.validity_unit,
    NULLIF(g.daily_limit_usd, 0), NULLIF(g.weekly_limit_usd, 0),
    NULLIF(g.monthly_limit_usd, 0), sp.features, sp.product_name,
    sp.for_sale, sp.sort_order, sp.created_at, sp.updated_at, sp.id
FROM subscription_plans sp
JOIN groups g ON g.id = sp.group_id
JOIN cutover_legacy_groups_192 lg ON lg.id = g.id
WHERE g.monthly_limit_usd > 0
ON CONFLICT (legacy_subscription_plan_id) DO NOTHING;

INSERT INTO user_balance_packages (
    user_id, plan_id, legacy_subscription_id, legacy_group_id, name, status,
    total_amount, remaining_amount,
    daily_limit_usd, weekly_limit_usd, monthly_limit_usd,
    daily_usage_usd, weekly_usage_usd, monthly_usage_usd,
    daily_window_start, weekly_window_start, monthly_window_start,
    starts_at, expires_at, created_at, updated_at
)
SELECT
    us.user_id, bp.id, us.id, us.group_id, COALESCE(bp.name, g.name),
    CASE WHEN GREATEST(g.monthly_limit_usd - us.monthly_usage_usd, 0) = 0
         THEN 'exhausted' ELSE 'active' END,
    g.monthly_limit_usd,
    GREATEST(g.monthly_limit_usd - us.monthly_usage_usd, 0),
    NULLIF(g.daily_limit_usd, 0), NULLIF(g.weekly_limit_usd, 0),
    NULLIF(g.monthly_limit_usd, 0),
    us.daily_usage_usd, us.weekly_usage_usd, us.monthly_usage_usd,
    us.daily_window_start, us.weekly_window_start, us.monthly_window_start,
    us.starts_at, us.expires_at, us.created_at, us.updated_at
FROM user_subscriptions us
JOIN groups g ON g.id = us.group_id
LEFT JOIN LATERAL (
    SELECT sp.id
    FROM subscription_plans sp
    WHERE sp.group_id = us.group_id
    ORDER BY sp.for_sale DESC, sp.sort_order ASC, sp.id ASC
    LIMIT 1
) legacy_plan ON TRUE
LEFT JOIN balance_package_plans bp
    ON bp.legacy_subscription_plan_id = legacy_plan.id
WHERE us.deleted_at IS NULL
  AND us.status = 'active'
  AND us.starts_at <= NOW()
  AND us.expires_at > NOW()
  AND g.deleted_at IS NULL
  AND g.status = 'active'
  AND g.subscription_type = 'subscription'
  AND g.monthly_limit_usd > 0
ON CONFLICT (legacy_subscription_id) DO NOTHING;

INSERT INTO balance_package_ledger (
    user_id, package_id, request_id, api_key_id, entry_type,
    source_type, source_id, amount, balance_after, metadata
)
SELECT
    p.user_id, p.id, 'legacy_subscription:' || p.legacy_subscription_id::text,
    0, 'grant', 'package', p.id, p.total_amount, p.remaining_amount,
    jsonb_build_object(
        'reason', 'legacy_subscription_cutover',
        'legacy_subscription_id', p.legacy_subscription_id,
        'legacy_group_id', p.legacy_group_id,
        'carried_daily_usage_usd', p.daily_usage_usd,
        'carried_weekly_usage_usd', p.weekly_usage_usd,
        'carried_monthly_usage_usd', p.monthly_usage_usd
    )
FROM user_balance_packages p
WHERE p.legacy_subscription_id IS NOT NULL
ON CONFLICT DO NOTHING;

DO $$
DECLARE
    expected_count BIGINT;
    migrated_count BIGINT;
BEGIN
    SELECT value INTO expected_count FROM cutover_stats_192 WHERE key = 'valid_subscriptions';
    SELECT COUNT(*) INTO migrated_count
    FROM user_balance_packages p
    WHERE p.legacy_subscription_id IN (SELECT id FROM user_subscriptions);
    IF migrated_count <> expected_count THEN
        RAISE EXCEPTION 'expected % migrated subscriptions, found %', expected_count, migrated_count;
    END IF;
END
$$;

UPDATE api_keys
SET group_id = (SELECT id FROM cutover_target_group_192), updated_at = NOW()
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE usage_logs
SET group_id = (SELECT id FROM cutover_target_group_192)
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE content_moderation_logs
SET group_id = (SELECT id FROM cutover_target_group_192)
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE prompt_audit_events
SET group_id = (SELECT id FROM cutover_target_group_192)
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE prompt_audit_jobs
SET group_id = (SELECT id FROM cutover_target_group_192)
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE redeem_codes
SET group_id = (SELECT id FROM cutover_target_group_192)
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE payment_orders po
SET plan_id = bp.id,
    subscription_group_id = (SELECT id FROM cutover_target_group_192),
    updated_at = NOW()
FROM balance_package_plans bp
WHERE po.plan_id = bp.legacy_subscription_plan_id
  AND po.order_type = 'subscription';

UPDATE payment_orders
SET subscription_group_id = (SELECT id FROM cutover_target_group_192),
    updated_at = NOW()
WHERE subscription_group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE groups
SET fallback_group_id = (SELECT id FROM cutover_target_group_192), updated_at = NOW()
WHERE id NOT IN (SELECT id FROM cutover_legacy_groups_192)
  AND fallback_group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE groups
SET fallback_group_id_on_invalid_request = (SELECT id FROM cutover_target_group_192), updated_at = NOW()
WHERE id NOT IN (SELECT id FROM cutover_legacy_groups_192)
  AND fallback_group_id_on_invalid_request IN (SELECT id FROM cutover_legacy_groups_192);

INSERT INTO account_groups (account_id, group_id, priority, created_at)
SELECT account_id, (SELECT id FROM cutover_target_group_192), MIN(priority), MIN(created_at)
FROM account_groups
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192)
GROUP BY account_id
ON CONFLICT (account_id, group_id) DO NOTHING;

INSERT INTO user_allowed_groups (user_id, group_id, created_at)
SELECT user_id, (SELECT id FROM cutover_target_group_192), MIN(created_at)
FROM user_allowed_groups
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192)
GROUP BY user_id
ON CONFLICT (user_id, group_id) DO NOTHING;

INSERT INTO user_group_rate_multipliers (
    user_id, group_id, rate_multiplier, created_at, updated_at
)
SELECT DISTINCT ON (user_id)
    user_id, (SELECT id FROM cutover_target_group_192), rate_multiplier,
    created_at, updated_at
FROM user_group_rate_multipliers
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192)
ORDER BY user_id, updated_at DESC, group_id ASC
ON CONFLICT (user_id, group_id) DO NOTHING;

DO $$
DECLARE
    target_group BIGINT;
    target_channel BIGINT;
BEGIN
    SELECT id INTO target_group FROM cutover_target_group_192;
    SELECT channel_id INTO target_channel FROM channel_groups WHERE group_id = target_group;
    IF target_channel IS NULL THEN
        SELECT MIN(channel_id) INTO target_channel
        FROM channel_groups
        WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192);
        IF target_channel IS NOT NULL THEN
            INSERT INTO channel_groups (channel_id, group_id)
            VALUES (target_channel, target_group)
            ON CONFLICT (group_id) DO NOTHING;
        END IF;
    END IF;
    IF EXISTS (
        SELECT 1 FROM channel_groups
        WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192)
          AND channel_id IS DISTINCT FROM target_channel
    ) THEN
        RAISE EXCEPTION 'legacy subscription groups contain a channel different from GPT-Plus';
    END IF;
END
$$;

WITH ranked AS (
    SELECT id,
           ROW_NUMBER() OVER (
               PARTITION BY endpoint, match_type, public_model
               ORDER BY CASE WHEN group_id = (SELECT id FROM cutover_target_group_192) THEN 0 ELSE 1 END,
                        id
           ) AS row_number
    FROM composite_model_routes
    WHERE deleted_at IS NULL
      AND (group_id = (SELECT id FROM cutover_target_group_192)
           OR group_id IN (SELECT id FROM cutover_legacy_groups_192))
)
DELETE FROM composite_model_routes
WHERE id IN (SELECT id FROM ranked WHERE row_number > 1);

UPDATE composite_model_routes
SET group_id = (SELECT id FROM cutover_target_group_192), updated_at = NOW()
WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192);

UPDATE payment_orders
SET status = CASE WHEN status = 'PENDING' THEN 'CANCELLED' ELSE 'FAILED' END,
    failed_at = CASE WHEN status = 'PENDING' THEN failed_at ELSE COALESCE(failed_at, NOW()) END,
    failed_reason = CASE WHEN status = 'PENDING' THEN failed_reason
                         ELSE 'legacy subscriptions retired; balance packages only' END,
    updated_at = NOW()
WHERE order_type = 'subscription'
  AND status IN ('PENDING', 'PAID', 'RECHARGING');

INSERT INTO settings (key, value)
SELECT 'BALANCE_PACKAGE_USD_TO_CNY_RATE', value
FROM settings
WHERE key = 'SUBSCRIPTION_USD_TO_CNY_RATE'
ON CONFLICT (key) DO NOTHING;

UPDATE settings
SET value = '[]', updated_at = NOW()
WHERE key = 'default_subscriptions'
   OR key LIKE 'auth_source_default_%_subscriptions';

UPDATE settings
SET value = 'false', updated_at = NOW()
WHERE key IN ('subscription_expiry_notify_enabled', 'purchase_subscription_enabled');

UPDATE settings
SET value = '', updated_at = NOW()
WHERE key = 'purchase_subscription_url';

DELETE FROM settings WHERE key = 'SUBSCRIPTION_USD_TO_CNY_RATE';
DELETE FROM redeem_codes WHERE type = 'subscription';
DELETE FROM user_subscriptions;
DELETE FROM subscription_plans;

DELETE FROM groups
WHERE id IN (SELECT id FROM cutover_legacy_groups_192);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM groups WHERE subscription_type = 'subscription') THEN
        RAISE EXCEPTION 'subscription groups remain after cut-over';
    END IF;
    IF EXISTS (SELECT 1 FROM user_subscriptions) THEN
        RAISE EXCEPTION 'legacy user subscriptions remain after cut-over';
    END IF;
    IF EXISTS (SELECT 1 FROM subscription_plans) THEN
        RAISE EXCEPTION 'legacy subscription plans remain after cut-over';
    END IF;
    IF EXISTS (SELECT 1 FROM api_keys WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192))
       OR EXISTS (SELECT 1 FROM usage_logs WHERE group_id IN (SELECT id FROM cutover_legacy_groups_192))
       OR EXISTS (SELECT 1 FROM payment_orders WHERE subscription_group_id IN (SELECT id FROM cutover_legacy_groups_192)) THEN
        RAISE EXCEPTION 'records still reference a deleted subscription group';
    END IF;
END
$$;

INSERT INTO legacy_subscription_cutover_runs_192 (run_key, target_group_id, report)
SELECT
    'legacy-subscriptions-to-balance-packages-v1',
    (SELECT id FROM cutover_target_group_192),
    COALESCE(jsonb_object_agg(key, value), '{}'::jsonb)
FROM cutover_stats_192
ON CONFLICT (run_key) DO NOTHING;

COMMIT;
