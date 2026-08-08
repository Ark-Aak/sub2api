-- Replace NovelAI's legacy five-tier per-image prices with Anlas-based pricing.
-- Keep the legacy columns intact so the production cutover remains reversible.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'groups'
          AND column_name = 'novelai_price_per_anlas'
    ) THEN
        ALTER TABLE groups
            ADD COLUMN novelai_price_per_anlas DECIMAL(20,8) NOT NULL DEFAULT 0.003;

        -- 832x1216 at 23 steps costs 17 Anlas. Preserve the legacy standard-tier
        -- price for that common request while switching to the new formula.
        UPDATE groups
        SET novelai_price_per_anlas = ROUND(novelai_price_standard / 17.0, 8)
        WHERE novelai_price_standard IS NOT NULL;
    END IF;
END
$$;

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS novelai_base_fee DECIMAL(20,8) NOT NULL DEFAULT 0;
