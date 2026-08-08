-- Convert balance packages from lifetime balances to rolling-window subscriptions.
-- Lifetime total/remaining columns remain untouched so rolling back the application
-- restores the exact pre-migration spend state.

UPDATE balance_package_plans
SET monthly_limit_usd = balance_amount,
    updated_at = CURRENT_TIMESTAMP
WHERE monthly_limit_usd IS NULL;

UPDATE balance_package_order_snapshots
SET monthly_limit_usd = balance_amount
WHERE monthly_limit_usd IS NULL;

UPDATE user_balance_packages
SET monthly_limit_usd = total_amount,
    updated_at = CURRENT_TIMESTAMP
WHERE monthly_limit_usd IS NULL;

ALTER TABLE balance_package_plans
    ALTER COLUMN monthly_limit_usd SET NOT NULL;

ALTER TABLE balance_package_order_snapshots
    ALTER COLUMN monthly_limit_usd SET NOT NULL;

ALTER TABLE user_balance_packages
    ALTER COLUMN monthly_limit_usd SET NOT NULL;

-- Record exactly which legacy exhausted rows were revived. The rollback script
-- uses this table instead of guessing from current usage or remaining balance.
CREATE TABLE IF NOT EXISTS balance_package_window_limit_migration_backup (
    package_id BIGINT PRIMARY KEY REFERENCES user_balance_packages(id) ON DELETE CASCADE,
    previous_status VARCHAR(20) NOT NULL,
    backed_up_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT INTO balance_package_window_limit_migration_backup (package_id, previous_status)
SELECT id, status
FROM user_balance_packages
WHERE status = 'exhausted'
  AND starts_at <= CURRENT_TIMESTAMP
  AND expires_at > CURRENT_TIMESTAMP
  AND refunded_at IS NULL
  AND voided_at IS NULL
ON CONFLICT (package_id) DO NOTHING;

UPDATE user_balance_packages p
SET status = 'active',
    updated_at = CURRENT_TIMESTAMP
FROM balance_package_window_limit_migration_backup b
WHERE p.id = b.package_id
  AND p.status = 'exhausted'
  AND p.expires_at > CURRENT_TIMESTAMP
  AND p.refunded_at IS NULL
  AND p.voided_at IS NULL;

DROP INDEX IF EXISTS idx_user_balance_packages_spend_order;
CREATE INDEX idx_user_balance_packages_spend_order
    ON user_balance_packages (user_id, expires_at, id)
    WHERE status = 'active';

COMMENT ON COLUMN balance_package_plans.balance_amount IS
    'Deprecated compatibility alias for monthly_limit_usd; not a lifetime spend cap';
COMMENT ON COLUMN user_balance_packages.total_amount IS
    'Legacy compatibility value; not used by window-based subscription billing';
COMMENT ON COLUMN user_balance_packages.remaining_amount IS
    'Legacy compatibility value retained for rollback; not used by subscription billing';
COMMENT ON COLUMN balance_package_ledger.balance_after IS
    'For package entries, available quota in the package current rolling windows after the entry';
