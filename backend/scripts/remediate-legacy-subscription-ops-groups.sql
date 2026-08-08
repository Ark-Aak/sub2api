-- Repairs group references missed by the legacy subscription cut-over.
-- Run only while the application is stopped and after a full pg_dump.
-- The transaction backs up every changed row before rebuilding aggregates.

BEGIN;

SET LOCAL lock_timeout = '15s';
SET LOCAL statement_timeout = '30min';
SELECT pg_advisory_xact_lock(hashtext('sub2api:legacy-subscription-ops-remediation-193'));

CREATE TEMP TABLE remediation_target_group_193 (id BIGINT PRIMARY KEY) ON COMMIT DROP;
INSERT INTO remediation_target_group_193 (id)
SELECT target_group_id
FROM legacy_subscription_cutover_runs_192
WHERE run_key = 'legacy-subscriptions-to-balance-packages-v1';

CREATE TEMP TABLE remediation_legacy_groups_193 (id BIGINT PRIMARY KEY) ON COMMIT DROP;
INSERT INTO remediation_legacy_groups_193 (id)
SELECT source_id::BIGINT
FROM legacy_subscription_backup_192
WHERE source_table = 'groups';

DO $$
BEGIN
    IF (SELECT COUNT(*) FROM remediation_target_group_193) <> 1 THEN
        RAISE EXCEPTION 'missing legacy subscription cut-over target group';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM groups g
        JOIN remediation_target_group_193 t ON t.id = g.id
        WHERE g.name = 'GPT-Plus' AND g.subscription_type = 'standard'
          AND g.status = 'active' AND g.deleted_at IS NULL
    ) THEN
        RAISE EXCEPTION 'the active standard GPT-Plus target group is missing';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM remediation_legacy_groups_193) THEN
        RAISE EXCEPTION 'legacy group backup is empty';
    END IF;
END
$$;

CREATE TABLE IF NOT EXISTS legacy_subscription_ops_backup_193 (
    source_table VARCHAR(64) NOT NULL,
    source_id VARCHAR(128) NOT NULL,
    row_data JSONB NOT NULL,
    backed_up_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (source_table, source_id)
);

CREATE TABLE IF NOT EXISTS legacy_subscription_ops_remediation_runs_193 (
    run_key VARCHAR(64) PRIMARY KEY,
    target_group_id BIGINT NOT NULL,
    report JSONB NOT NULL,
    completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM legacy_subscription_ops_remediation_runs_193
        WHERE run_key = 'legacy-subscription-ops-groups-v1'
    ) THEN
        RAISE EXCEPTION 'legacy subscription ops remediation has already completed';
    END IF;
END
$$;

CREATE TEMP TABLE remediation_hours_193 ON COMMIT DROP AS
SELECT DISTINCT h.bucket_start, h.platform
FROM ops_metrics_hourly h
JOIN remediation_legacy_groups_193 lg ON lg.id = h.group_id;

CREATE UNIQUE INDEX remediation_hours_193_unique
    ON remediation_hours_193 (bucket_start, COALESCE(platform, ''));

CREATE TEMP TABLE remediation_days_193 ON COMMIT DROP AS
SELECT DISTINCT d.bucket_date, d.platform
FROM ops_metrics_daily d
JOIN remediation_legacy_groups_193 lg ON lg.id = d.group_id;

CREATE UNIQUE INDEX remediation_days_193_unique
    ON remediation_days_193 (bucket_date, COALESCE(platform, ''));

INSERT INTO legacy_subscription_ops_backup_193 (source_table, source_id, row_data)
SELECT 'ops_error_logs', e.id::TEXT, to_jsonb(e)
FROM ops_error_logs e
JOIN remediation_legacy_groups_193 lg ON lg.id = e.group_id
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_ops_backup_193 (source_table, source_id, row_data)
SELECT 'ops_metrics_hourly', h.id::TEXT, to_jsonb(h)
FROM ops_metrics_hourly h
JOIN remediation_hours_193 a
  ON a.bucket_start = h.bucket_start AND a.platform IS NOT DISTINCT FROM h.platform
WHERE h.group_id = (SELECT id FROM remediation_target_group_193)
   OR h.group_id IN (SELECT id FROM remediation_legacy_groups_193)
ON CONFLICT (source_table, source_id) DO NOTHING;

INSERT INTO legacy_subscription_ops_backup_193 (source_table, source_id, row_data)
SELECT 'ops_metrics_daily', d.id::TEXT, to_jsonb(d)
FROM ops_metrics_daily d
JOIN remediation_days_193 a
  ON a.bucket_date = d.bucket_date AND a.platform IS NOT DISTINCT FROM d.platform
WHERE d.group_id = (SELECT id FROM remediation_target_group_193)
   OR d.group_id IN (SELECT id FROM remediation_legacy_groups_193)
ON CONFLICT (source_table, source_id) DO NOTHING;

CREATE TEMP TABLE remediation_hourly_rebuilt_193 ON COMMIT DROP AS
WITH usage_agg AS (
    SELECT
        date_trunc('hour', ul.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket_start,
        g.platform,
        COUNT(*) AS success_count,
        COUNT(*) FILTER (WHERE ul.first_token_ms IS NOT NULL) AS ttft_sample_count,
        COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0) AS token_consumed,
        percentile_cont(0.50) WITHIN GROUP (ORDER BY ul.duration_ms) FILTER (WHERE ul.duration_ms IS NOT NULL) AS duration_p50_ms,
        percentile_cont(0.90) WITHIN GROUP (ORDER BY ul.duration_ms) FILTER (WHERE ul.duration_ms IS NOT NULL) AS duration_p90_ms,
        percentile_cont(0.95) WITHIN GROUP (ORDER BY ul.duration_ms) FILTER (WHERE ul.duration_ms IS NOT NULL) AS duration_p95_ms,
        percentile_cont(0.99) WITHIN GROUP (ORDER BY ul.duration_ms) FILTER (WHERE ul.duration_ms IS NOT NULL) AS duration_p99_ms,
        AVG(ul.duration_ms) FILTER (WHERE ul.duration_ms IS NOT NULL) AS duration_avg_ms,
        MAX(ul.duration_ms) AS duration_max_ms,
        percentile_cont(0.50) WITHIN GROUP (ORDER BY ul.first_token_ms) FILTER (WHERE ul.first_token_ms IS NOT NULL) AS ttft_p50_ms,
        percentile_cont(0.90) WITHIN GROUP (ORDER BY ul.first_token_ms) FILTER (WHERE ul.first_token_ms IS NOT NULL) AS ttft_p90_ms,
        percentile_cont(0.95) WITHIN GROUP (ORDER BY ul.first_token_ms) FILTER (WHERE ul.first_token_ms IS NOT NULL) AS ttft_p95_ms,
        percentile_cont(0.99) WITHIN GROUP (ORDER BY ul.first_token_ms) FILTER (WHERE ul.first_token_ms IS NOT NULL) AS ttft_p99_ms,
        AVG(ul.first_token_ms) FILTER (WHERE ul.first_token_ms IS NOT NULL) AS ttft_avg_ms,
        MAX(ul.first_token_ms) AS ttft_max_ms
    FROM usage_logs ul
    JOIN groups g ON g.id = ul.group_id
    JOIN remediation_hours_193 a
      ON a.bucket_start = date_trunc('hour', ul.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
     AND a.platform IS NOT DISTINCT FROM g.platform
    WHERE ul.group_id = (SELECT id FROM remediation_target_group_193)
    GROUP BY 1, 2
),
error_agg AS (
    SELECT
        date_trunc('hour', e.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket_start,
        COALESCE(e.platform, 'unknown') AS platform,
        COUNT(*) FILTER (WHERE COALESCE(e.status_code, 0) >= 400) AS error_count_total,
        COUNT(*) FILTER (WHERE COALESCE(e.status_code, 0) >= 400 AND e.is_business_limited) AS business_limited_count,
        COUNT(*) FILTER (WHERE COALESCE(e.status_code, 0) >= 400 AND NOT e.is_business_limited) AS error_count_sla,
        COUNT(*) FILTER (WHERE e.error_owner = 'provider' AND NOT e.is_business_limited AND COALESCE(e.upstream_status_code, e.status_code, 0) NOT IN (429, 529)) AS upstream_error_count_excl_429_529,
        COUNT(*) FILTER (WHERE e.error_owner = 'provider' AND NOT e.is_business_limited AND COALESCE(e.upstream_status_code, e.status_code, 0) = 429) AS upstream_429_count,
        COUNT(*) FILTER (WHERE e.error_owner = 'provider' AND NOT e.is_business_limited AND COALESCE(e.upstream_status_code, e.status_code, 0) = 529) AS upstream_529_count
    FROM ops_error_logs e
    JOIN remediation_hours_193 a
      ON a.bucket_start = date_trunc('hour', e.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
     AND a.platform IS NOT DISTINCT FROM COALESCE(e.platform, 'unknown')
    WHERE (e.group_id = (SELECT id FROM remediation_target_group_193)
        OR e.group_id IN (SELECT id FROM remediation_legacy_groups_193))
      AND e.is_count_tokens = FALSE
    GROUP BY 1, 2
),
combined AS (
    SELECT
        COALESCE(u.bucket_start, e.bucket_start) AS bucket_start,
        COALESCE(u.platform, e.platform) AS platform,
        COALESCE(u.success_count, 0) AS success_count,
        COALESCE(u.ttft_sample_count, 0) AS ttft_sample_count,
        COALESCE(e.error_count_total, 0) AS error_count_total,
        COALESCE(e.business_limited_count, 0) AS business_limited_count,
        COALESCE(e.error_count_sla, 0) AS error_count_sla,
        COALESCE(e.upstream_error_count_excl_429_529, 0) AS upstream_error_count_excl_429_529,
        COALESCE(e.upstream_429_count, 0) AS upstream_429_count,
        COALESCE(e.upstream_529_count, 0) AS upstream_529_count,
        COALESCE(u.token_consumed, 0) AS token_consumed,
        u.duration_p50_ms, u.duration_p90_ms, u.duration_p95_ms, u.duration_p99_ms,
        u.duration_avg_ms, u.duration_max_ms,
        u.ttft_p50_ms, u.ttft_p90_ms, u.ttft_p95_ms, u.ttft_p99_ms,
        u.ttft_avg_ms, u.ttft_max_ms
    FROM usage_agg u
    FULL OUTER JOIN error_agg e
      ON e.bucket_start = u.bucket_start AND e.platform IS NOT DISTINCT FROM u.platform
)
SELECT
    bucket_start, platform, (SELECT id FROM remediation_target_group_193) AS group_id,
    success_count, error_count_total, business_limited_count, error_count_sla,
    upstream_error_count_excl_429_529, upstream_429_count, upstream_529_count,
    token_consumed,
    duration_p50_ms::INT, duration_p90_ms::INT, duration_p95_ms::INT, duration_p99_ms::INT,
    ttft_p50_ms::INT, ttft_p90_ms::INT, ttft_p95_ms::INT, ttft_p99_ms::INT,
    NOW() AS computed_at, duration_avg_ms, duration_max_ms::INT,
    ttft_avg_ms, ttft_max_ms::INT, ttft_sample_count
FROM combined;

DO $$
BEGIN
    IF EXISTS (
        WITH expected AS (
            SELECT h.bucket_start, h.platform,
                   SUM(h.success_count) AS success_count,
                   SUM(h.error_count_total) AS error_count_total,
                   SUM(h.business_limited_count) AS business_limited_count,
                   SUM(h.error_count_sla) AS error_count_sla,
                   SUM(h.upstream_error_count_excl_429_529) AS upstream_error_count_excl_429_529,
                   SUM(h.upstream_429_count) AS upstream_429_count,
                   SUM(h.upstream_529_count) AS upstream_529_count,
                   SUM(h.token_consumed) AS token_consumed
            FROM ops_metrics_hourly h
            JOIN remediation_hours_193 a
              ON a.bucket_start = h.bucket_start AND a.platform IS NOT DISTINCT FROM h.platform
            WHERE h.group_id = (SELECT id FROM remediation_target_group_193)
               OR h.group_id IN (SELECT id FROM remediation_legacy_groups_193)
            GROUP BY h.bucket_start, h.platform
        )
        SELECT 1
        FROM expected e
        FULL OUTER JOIN remediation_hourly_rebuilt_193 r
          ON r.bucket_start = e.bucket_start AND r.platform IS NOT DISTINCT FROM e.platform
        WHERE COALESCE(e.success_count, 0) <> COALESCE(r.success_count, 0)
           OR COALESCE(e.error_count_total, 0) <> COALESCE(r.error_count_total, 0)
           OR COALESCE(e.business_limited_count, 0) <> COALESCE(r.business_limited_count, 0)
           OR COALESCE(e.error_count_sla, 0) <> COALESCE(r.error_count_sla, 0)
           OR COALESCE(e.upstream_error_count_excl_429_529, 0) <> COALESCE(r.upstream_error_count_excl_429_529, 0)
           OR COALESCE(e.upstream_429_count, 0) <> COALESCE(r.upstream_429_count, 0)
           OR COALESCE(e.upstream_529_count, 0) <> COALESCE(r.upstream_529_count, 0)
           OR COALESCE(e.token_consumed, 0) <> COALESCE(r.token_consumed, 0)
    ) THEN
        RAISE EXCEPTION 'source logs do not reproduce the affected hourly aggregates';
    END IF;
END
$$;

UPDATE ops_error_logs
SET group_id = (SELECT id FROM remediation_target_group_193)
WHERE group_id IN (SELECT id FROM remediation_legacy_groups_193);

DELETE FROM ops_metrics_hourly h
USING remediation_hours_193 a
WHERE h.bucket_start = a.bucket_start
  AND h.platform IS NOT DISTINCT FROM a.platform
  AND (h.group_id = (SELECT id FROM remediation_target_group_193)
       OR h.group_id IN (SELECT id FROM remediation_legacy_groups_193));

INSERT INTO ops_metrics_hourly (
    bucket_start, platform, group_id, success_count, error_count_total,
    business_limited_count, error_count_sla, upstream_error_count_excl_429_529,
    upstream_429_count, upstream_529_count, token_consumed,
    duration_p50_ms, duration_p90_ms, duration_p95_ms, duration_p99_ms,
    ttft_p50_ms, ttft_p90_ms, ttft_p95_ms, ttft_p99_ms, computed_at,
    duration_avg_ms, duration_max_ms, ttft_avg_ms, ttft_max_ms, ttft_sample_count
)
SELECT * FROM remediation_hourly_rebuilt_193;

CREATE TEMP TABLE remediation_daily_rebuilt_193 ON COMMIT DROP AS
SELECT
    (h.bucket_start AT TIME ZONE 'UTC')::DATE AS bucket_date,
    h.platform,
    h.group_id,
    COALESCE(SUM(h.success_count), 0) AS success_count,
    COALESCE(SUM(h.error_count_total), 0) AS error_count_total,
    COALESCE(SUM(h.business_limited_count), 0) AS business_limited_count,
    COALESCE(SUM(h.error_count_sla), 0) AS error_count_sla,
    COALESCE(SUM(h.upstream_error_count_excl_429_529), 0) AS upstream_error_count_excl_429_529,
    COALESCE(SUM(h.upstream_429_count), 0) AS upstream_429_count,
    COALESCE(SUM(h.upstream_529_count), 0) AS upstream_529_count,
    COALESCE(SUM(h.token_consumed), 0) AS token_consumed,
    ROUND(SUM(h.duration_p50_ms::DOUBLE PRECISION * h.success_count) FILTER (WHERE h.duration_p50_ms IS NOT NULL)
      / NULLIF(SUM(h.success_count) FILTER (WHERE h.duration_p50_ms IS NOT NULL), 0))::INT AS duration_p50_ms,
    ROUND(SUM(h.duration_p90_ms::DOUBLE PRECISION * h.success_count) FILTER (WHERE h.duration_p90_ms IS NOT NULL)
      / NULLIF(SUM(h.success_count) FILTER (WHERE h.duration_p90_ms IS NOT NULL), 0))::INT AS duration_p90_ms,
    MAX(h.duration_p95_ms) AS duration_p95_ms,
    MAX(h.duration_p99_ms) AS duration_p99_ms,
    ROUND(SUM(h.ttft_p50_ms::DOUBLE PRECISION * h.ttft_sample_count) FILTER (WHERE h.ttft_p50_ms IS NOT NULL)
      / NULLIF(SUM(h.ttft_sample_count) FILTER (WHERE h.ttft_p50_ms IS NOT NULL), 0))::INT AS ttft_p50_ms,
    ROUND(SUM(h.ttft_p90_ms::DOUBLE PRECISION * h.ttft_sample_count) FILTER (WHERE h.ttft_p90_ms IS NOT NULL)
      / NULLIF(SUM(h.ttft_sample_count) FILTER (WHERE h.ttft_p90_ms IS NOT NULL), 0))::INT AS ttft_p90_ms,
    MAX(h.ttft_p95_ms) AS ttft_p95_ms,
    MAX(h.ttft_p99_ms) AS ttft_p99_ms,
    NOW() AS computed_at,
    SUM(h.duration_avg_ms * h.success_count) FILTER (WHERE h.duration_avg_ms IS NOT NULL)
      / NULLIF(SUM(h.success_count) FILTER (WHERE h.duration_avg_ms IS NOT NULL), 0) AS duration_avg_ms,
    MAX(h.duration_max_ms) AS duration_max_ms,
    SUM(h.ttft_avg_ms * h.ttft_sample_count) FILTER (WHERE h.ttft_avg_ms IS NOT NULL)
      / NULLIF(SUM(h.ttft_sample_count) FILTER (WHERE h.ttft_avg_ms IS NOT NULL), 0) AS ttft_avg_ms,
    MAX(h.ttft_max_ms) AS ttft_max_ms,
    COALESCE(SUM(h.ttft_sample_count), 0) AS ttft_sample_count
FROM ops_metrics_hourly h
JOIN remediation_days_193 a
  ON a.bucket_date = (h.bucket_start AT TIME ZONE 'UTC')::DATE
 AND a.platform IS NOT DISTINCT FROM h.platform
WHERE h.group_id = (SELECT id FROM remediation_target_group_193)
GROUP BY 1, 2, 3;

DELETE FROM ops_metrics_daily d
USING remediation_days_193 a
WHERE d.bucket_date = a.bucket_date
  AND d.platform IS NOT DISTINCT FROM a.platform
  AND (d.group_id = (SELECT id FROM remediation_target_group_193)
       OR d.group_id IN (SELECT id FROM remediation_legacy_groups_193));

INSERT INTO ops_metrics_daily (
    bucket_date, platform, group_id, success_count, error_count_total,
    business_limited_count, error_count_sla, upstream_error_count_excl_429_529,
    upstream_429_count, upstream_529_count, token_consumed,
    duration_p50_ms, duration_p90_ms, duration_p95_ms, duration_p99_ms,
    ttft_p50_ms, ttft_p90_ms, ttft_p95_ms, ttft_p99_ms, computed_at,
    duration_avg_ms, duration_max_ms, ttft_avg_ms, ttft_max_ms, ttft_sample_count
)
SELECT * FROM remediation_daily_rebuilt_193;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM ops_error_logs WHERE group_id IN (SELECT id FROM remediation_legacy_groups_193))
       OR EXISTS (SELECT 1 FROM ops_metrics_hourly WHERE group_id IN (SELECT id FROM remediation_legacy_groups_193))
       OR EXISTS (SELECT 1 FROM ops_metrics_daily WHERE group_id IN (SELECT id FROM remediation_legacy_groups_193)) THEN
        RAISE EXCEPTION 'legacy group references remain in ops tables';
    END IF;
END
$$;

INSERT INTO legacy_subscription_ops_remediation_runs_193 (run_key, target_group_id, report)
VALUES (
    'legacy-subscription-ops-groups-v1',
    (SELECT id FROM remediation_target_group_193),
    jsonb_build_object(
        'remapped_error_logs', (SELECT COUNT(*) FROM legacy_subscription_ops_backup_193 WHERE source_table = 'ops_error_logs'),
        'backed_up_hourly_rows', (SELECT COUNT(*) FROM legacy_subscription_ops_backup_193 WHERE source_table = 'ops_metrics_hourly'),
        'rebuilt_hourly_rows', (SELECT COUNT(*) FROM remediation_hourly_rebuilt_193),
        'backed_up_daily_rows', (SELECT COUNT(*) FROM legacy_subscription_ops_backup_193 WHERE source_table = 'ops_metrics_daily'),
        'rebuilt_daily_rows', (SELECT COUNT(*) FROM remediation_daily_rebuilt_193)
    )
);

COMMIT;
