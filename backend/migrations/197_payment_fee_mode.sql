-- Snapshot the fee formula used when each order was created. Existing orders
-- retain the legacy multiplier behavior when this column is introduced.
ALTER TABLE payment_orders
    ADD COLUMN IF NOT EXISTS fee_mode VARCHAR(16) NOT NULL DEFAULT 'multiplier';

UPDATE payment_orders
SET fee_mode = 'multiplier'
WHERE fee_mode IS NULL OR fee_mode NOT IN ('multiplier', 'divisor');

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'payment_orders_fee_mode_check'
    ) THEN
        ALTER TABLE payment_orders
            ADD CONSTRAINT payment_orders_fee_mode_check
            CHECK (fee_mode IN ('multiplier', 'divisor'));
    END IF;
END $$;
