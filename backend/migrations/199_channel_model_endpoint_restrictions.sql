-- Add an endpoint allowlist to each channel model pricing entry. An empty
-- array preserves the historical behavior and allows the model on every API
-- surface; non-empty arrays are enforced by gateway scheduling.

ALTER TABLE channel_model_pricing
    ADD COLUMN IF NOT EXISTS allowed_endpoints JSONB NOT NULL DEFAULT '[]'::jsonb;

UPDATE channel_model_pricing
SET allowed_endpoints = '[]'::jsonb
WHERE allowed_endpoints IS NULL OR jsonb_typeof(allowed_endpoints) <> 'array';

ALTER TABLE channel_model_pricing
    ALTER COLUMN allowed_endpoints SET DEFAULT '[]'::jsonb,
    ALTER COLUMN allowed_endpoints SET NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'channel_model_pricing_allowed_endpoints_array'
          AND conrelid = 'channel_model_pricing'::regclass
    ) THEN
        ALTER TABLE channel_model_pricing
            ADD CONSTRAINT channel_model_pricing_allowed_endpoints_array
            CHECK (jsonb_typeof(allowed_endpoints) = 'array');
    END IF;
END $$;

COMMENT ON COLUMN channel_model_pricing.allowed_endpoints IS
    'Client-facing API endpoint allowlist for this model pricing entry; [] allows every endpoint';
