-- Restores the exact ops rows captured by remediation 193.
-- Run only while the application is stopped.

BEGIN;

SET LOCAL lock_timeout = '15s';
SET LOCAL statement_timeout = '30min';
SELECT pg_advisory_xact_lock(hashtext('sub2api:legacy-subscription-ops-remediation-193'));

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM legacy_subscription_ops_remediation_runs_193
        WHERE run_key = 'legacy-subscription-ops-groups-v1'
    ) THEN
        RAISE EXCEPTION 'legacy subscription ops remediation has not completed';
    END IF;
END
$$;

CREATE TEMP TABLE rollback_target_group_193 (id BIGINT PRIMARY KEY) ON COMMIT DROP;
INSERT INTO rollback_target_group_193 (id)
SELECT target_group_id
FROM legacy_subscription_ops_remediation_runs_193
WHERE run_key = 'legacy-subscription-ops-groups-v1';

CREATE TEMP TABLE rollback_legacy_groups_193 (id BIGINT PRIMARY KEY) ON COMMIT DROP;
INSERT INTO rollback_legacy_groups_193 (id)
SELECT source_id::BIGINT FROM legacy_subscription_backup_192 WHERE source_table = 'groups';

CREATE TEMP TABLE rollback_hours_193 ON COMMIT DROP AS
SELECT DISTINCT
    (row_data->>'bucket_start')::TIMESTAMPTZ AS bucket_start,
    row_data->>'platform' AS platform
FROM legacy_subscription_ops_backup_193
WHERE source_table = 'ops_metrics_hourly'
  AND (row_data->>'group_id')::BIGINT IN (SELECT id FROM rollback_legacy_groups_193);

CREATE TEMP TABLE rollback_days_193 ON COMMIT DROP AS
SELECT DISTINCT
    (row_data->>'bucket_date')::DATE AS bucket_date,
    row_data->>'platform' AS platform
FROM legacy_subscription_ops_backup_193
WHERE source_table = 'ops_metrics_daily'
  AND (row_data->>'group_id')::BIGINT IN (SELECT id FROM rollback_legacy_groups_193);

UPDATE ops_error_logs e
SET group_id = (b.row_data->>'group_id')::BIGINT
FROM legacy_subscription_ops_backup_193 b
WHERE b.source_table = 'ops_error_logs'
  AND b.source_id = e.id::TEXT;

DELETE FROM ops_metrics_hourly h
USING rollback_hours_193 a
WHERE h.bucket_start = a.bucket_start
  AND h.platform IS NOT DISTINCT FROM a.platform
  AND (h.group_id = (SELECT id FROM rollback_target_group_193)
       OR h.group_id IN (SELECT id FROM rollback_legacy_groups_193));

INSERT INTO ops_metrics_hourly
SELECT (jsonb_populate_record(NULL::ops_metrics_hourly, b.row_data)).*
FROM legacy_subscription_ops_backup_193 b
WHERE b.source_table = 'ops_metrics_hourly';

DELETE FROM ops_metrics_daily d
USING rollback_days_193 a
WHERE d.bucket_date = a.bucket_date
  AND d.platform IS NOT DISTINCT FROM a.platform
  AND (d.group_id = (SELECT id FROM rollback_target_group_193)
       OR d.group_id IN (SELECT id FROM rollback_legacy_groups_193));

INSERT INTO ops_metrics_daily
SELECT (jsonb_populate_record(NULL::ops_metrics_daily, b.row_data)).*
FROM legacy_subscription_ops_backup_193 b
WHERE b.source_table = 'ops_metrics_daily';

DELETE FROM legacy_subscription_ops_remediation_runs_193
WHERE run_key = 'legacy-subscription-ops-groups-v1';

DO $$
BEGIN
    IF (SELECT COUNT(*) FROM ops_error_logs WHERE group_id IN (SELECT id FROM rollback_legacy_groups_193))
       <> (SELECT COUNT(*) FROM legacy_subscription_ops_backup_193 WHERE source_table = 'ops_error_logs') THEN
        RAISE EXCEPTION 'rollback did not restore all legacy ops error rows';
    END IF;
END
$$;

COMMIT;
