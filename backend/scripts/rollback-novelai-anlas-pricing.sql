-- Run only after rolling the application back to code that reads migration 193.
-- The five legacy NovelAI price columns are intentionally preserved by migration 195.
ALTER TABLE groups DROP COLUMN IF EXISTS novelai_base_fee;
ALTER TABLE groups DROP COLUMN IF EXISTS novelai_price_per_anlas;

-- Allow migration 195 to run again if this release is deployed later.
DELETE FROM schema_migrations
WHERE filename = '195_novelai_anlas_pricing.sql';
