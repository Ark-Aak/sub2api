-- Roll back migration 196 before starting an application image that still uses
-- lifetime balance-package totals. Run in a transaction while the app is stopped.

BEGIN;

UPDATE user_balance_packages p
SET status = b.previous_status,
    updated_at = CURRENT_TIMESTAMP
FROM balance_package_window_limit_migration_backup b
WHERE p.id = b.package_id
  AND p.status = 'active'
  AND p.refunded_at IS NULL
  AND p.voided_at IS NULL;

ALTER TABLE balance_package_plans
    ALTER COLUMN monthly_limit_usd DROP NOT NULL;
ALTER TABLE balance_package_order_snapshots
    ALTER COLUMN monthly_limit_usd DROP NOT NULL;
ALTER TABLE user_balance_packages
    ALTER COLUMN monthly_limit_usd DROP NOT NULL;

DROP INDEX IF EXISTS idx_user_balance_packages_spend_order;
CREATE INDEX idx_user_balance_packages_spend_order
    ON user_balance_packages (user_id, expires_at, id)
    WHERE status = 'active' AND remaining_amount > 0;

DELETE FROM schema_migrations
WHERE filename = '196_balance_packages_window_limits.sql';

COMMIT;
