-- Rollback helper for the additive order snapshot column. The application can
-- also roll back to the previous image without dropping this column.
BEGIN;

ALTER TABLE payment_orders
    DROP CONSTRAINT IF EXISTS payment_orders_fee_mode_check;
ALTER TABLE payment_orders
    DROP COLUMN IF EXISTS fee_mode;

DELETE FROM settings
WHERE key = 'RECHARGE_FEE_MODE';

DELETE FROM schema_migrations
WHERE filename = '197_payment_fee_mode.sql';

COMMIT;
