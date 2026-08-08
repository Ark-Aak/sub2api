-- NovelAI has five request-price tiers determined by pixel count and step count.
-- NULL keeps the built-in default for that tier; zero explicitly makes it free.
ALTER TABLE groups ADD COLUMN IF NOT EXISTS novelai_price_standard DECIMAL(20,8);
ALTER TABLE groups ADD COLUMN IF NOT EXISTS novelai_price_enhanced DECIMAL(20,8);
ALTER TABLE groups ADD COLUMN IF NOT EXISTS novelai_price_high_steps DECIMAL(20,8);
ALTER TABLE groups ADD COLUMN IF NOT EXISTS novelai_price_large DECIMAL(20,8);
ALTER TABLE groups ADD COLUMN IF NOT EXISTS novelai_price_large_enhanced DECIMAL(20,8);
