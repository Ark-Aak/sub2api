-- Native balance packages for standard billing groups.
-- All statements are idempotent so interrupted setup can safely retry.

-- Legacy subscription data is deliberately not changed here. The operator
-- cut-over is a separate, manually executed script under backend/scripts.

CREATE TABLE IF NOT EXISTS balance_package_plans (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    price DECIMAL(20,2) NOT NULL,
    original_price DECIMAL(20,2),
    currency VARCHAR(3) NOT NULL DEFAULT '',
    balance_amount DECIMAL(20,8) NOT NULL,
    validity_days INTEGER NOT NULL DEFAULT 30,
    validity_unit VARCHAR(10) NOT NULL DEFAULT 'days',
    daily_limit_usd DECIMAL(20,8),
    weekly_limit_usd DECIMAL(20,8),
    monthly_limit_usd DECIMAL(20,8),
    features TEXT NOT NULL DEFAULT '',
    product_name VARCHAR(100) NOT NULL DEFAULT '',
    for_sale BOOLEAN NOT NULL DEFAULT TRUE,
    sort_order INTEGER NOT NULL DEFAULT 0,
    legacy_subscription_plan_id BIGINT UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT balance_package_plans_price_positive CHECK (price > 0),
    CONSTRAINT balance_package_plans_amount_positive CHECK (balance_amount > 0),
    CONSTRAINT balance_package_plans_validity_positive CHECK (validity_days > 0),
    CONSTRAINT balance_package_plans_original_price_nonnegative CHECK (original_price IS NULL OR original_price >= 0),
    CONSTRAINT balance_package_plans_daily_limit_positive CHECK (daily_limit_usd IS NULL OR daily_limit_usd > 0),
    CONSTRAINT balance_package_plans_weekly_limit_positive CHECK (weekly_limit_usd IS NULL OR weekly_limit_usd > 0),
    CONSTRAINT balance_package_plans_monthly_limit_positive CHECK (monthly_limit_usd IS NULL OR monthly_limit_usd > 0)
);

CREATE INDEX IF NOT EXISTS idx_balance_package_plans_for_sale_sort
    ON balance_package_plans (for_sale, sort_order, id);

-- Immutable product data captured when an order is created. Fulfillment must
-- read this row instead of the mutable plan so later edits cannot change an
-- already-created order.
CREATE TABLE IF NOT EXISTS balance_package_order_snapshots (
    order_id BIGINT PRIMARY KEY REFERENCES payment_orders(id) ON DELETE CASCADE,
    plan_id BIGINT NOT NULL,
    plan_name VARCHAR(100) NOT NULL,
    balance_amount DECIMAL(20,8) NOT NULL,
    validity_days INTEGER NOT NULL,
    validity_unit VARCHAR(10) NOT NULL,
    daily_limit_usd DECIMAL(20,8),
    weekly_limit_usd DECIMAL(20,8),
    monthly_limit_usd DECIMAL(20,8),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_balance_package_order_snapshots_plan_id
    ON balance_package_order_snapshots (plan_id);

CREATE TABLE IF NOT EXISTS user_balance_packages (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plan_id BIGINT REFERENCES balance_package_plans(id) ON DELETE SET NULL,
    source_order_id BIGINT UNIQUE REFERENCES payment_orders(id) ON DELETE SET NULL,
    legacy_subscription_id BIGINT UNIQUE,
    legacy_group_id BIGINT,
    name VARCHAR(100) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'active',
    total_amount DECIMAL(20,10) NOT NULL,
    remaining_amount DECIMAL(20,10) NOT NULL,
    daily_limit_usd DECIMAL(20,8),
    weekly_limit_usd DECIMAL(20,8),
    monthly_limit_usd DECIMAL(20,8),
    daily_usage_usd DECIMAL(20,10) NOT NULL DEFAULT 0,
    weekly_usage_usd DECIMAL(20,10) NOT NULL DEFAULT 0,
    monthly_usage_usd DECIMAL(20,10) NOT NULL DEFAULT 0,
    daily_window_start TIMESTAMPTZ,
    weekly_window_start TIMESTAMPTZ,
    monthly_window_start TIMESTAMPTZ,
    starts_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    refunded_at TIMESTAMPTZ,
    voided_at TIMESTAMPTZ,
    voided_by BIGINT REFERENCES users(id) ON DELETE SET NULL,
    void_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT user_balance_packages_status_valid CHECK (status IN ('active', 'exhausted', 'expired', 'refunded', 'voided')),
    CONSTRAINT user_balance_packages_total_positive CHECK (total_amount > 0),
    CONSTRAINT user_balance_packages_remaining_nonnegative CHECK (remaining_amount >= 0),
    CONSTRAINT user_balance_packages_remaining_bounded CHECK (remaining_amount <= total_amount),
    CONSTRAINT user_balance_packages_daily_limit_positive CHECK (daily_limit_usd IS NULL OR daily_limit_usd > 0),
    CONSTRAINT user_balance_packages_weekly_limit_positive CHECK (weekly_limit_usd IS NULL OR weekly_limit_usd > 0),
    CONSTRAINT user_balance_packages_monthly_limit_positive CHECK (monthly_limit_usd IS NULL OR monthly_limit_usd > 0)
);

CREATE INDEX IF NOT EXISTS idx_user_balance_packages_spend_order
    ON user_balance_packages (user_id, expires_at, id)
    WHERE status = 'active' AND remaining_amount > 0;

CREATE INDEX IF NOT EXISTS idx_user_balance_packages_source_order
    ON user_balance_packages (source_order_id)
    WHERE source_order_id IS NOT NULL;

-- One request can be split across multiple packages and permanent balance.
-- source_id is the package id, or zero for permanent balance.
CREATE TABLE IF NOT EXISTS balance_package_ledger (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    package_id BIGINT REFERENCES user_balance_packages(id) ON DELETE SET NULL,
    request_id VARCHAR(255) NOT NULL DEFAULT '',
    api_key_id BIGINT NOT NULL DEFAULT 0,
    entry_type VARCHAR(24) NOT NULL,
    source_type VARCHAR(20) NOT NULL,
    source_id BIGINT NOT NULL DEFAULT 0,
    amount DECIMAL(20,10) NOT NULL,
    balance_after DECIMAL(20,10),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT balance_package_ledger_entry_type_valid CHECK (entry_type IN ('grant', 'usage', 'hold', 'capture', 'release', 'refund', 'admin_adjustment')),
    CONSTRAINT balance_package_ledger_source_type_valid CHECK (source_type IN ('package', 'permanent'))
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_balance_package_ledger_request_source
    ON balance_package_ledger (request_id, api_key_id, entry_type, source_type, source_id)
    WHERE request_id <> '';

CREATE INDEX IF NOT EXISTS idx_balance_package_ledger_user_created
    ON balance_package_ledger (user_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_balance_package_ledger_package_created
    ON balance_package_ledger (package_id, created_at DESC, id DESC)
    WHERE package_id IS NOT NULL;

-- Source allocations for batch-image holds. Package quota is consumed at
-- reserve time and any unused portion is restored to the same source on
-- capture/release. Window snapshots prevent a late release from subtracting
-- usage from a newly-reset period.
CREATE TABLE IF NOT EXISTS balance_package_holds (
    id BIGSERIAL PRIMARY KEY,
    batch_id VARCHAR(255) NOT NULL,
    api_key_id BIGINT NOT NULL,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    package_id BIGINT REFERENCES user_balance_packages(id) ON DELETE SET NULL,
    source_type VARCHAR(20) NOT NULL,
    source_id BIGINT NOT NULL DEFAULT 0,
    hold_amount DECIMAL(20,10) NOT NULL,
    captured_amount DECIMAL(20,10) NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'held',
    daily_window_start TIMESTAMPTZ,
    weekly_window_start TIMESTAMPTZ,
    monthly_window_start TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT balance_package_holds_source_type_valid CHECK (source_type IN ('package', 'permanent')),
    CONSTRAINT balance_package_holds_status_valid CHECK (status IN ('held', 'captured', 'released')),
    CONSTRAINT balance_package_holds_amount_positive CHECK (hold_amount > 0),
    CONSTRAINT balance_package_holds_captured_nonnegative CHECK (captured_amount >= 0)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_balance_package_holds_batch_source
    ON balance_package_holds (batch_id, api_key_id, source_type, source_id);

CREATE INDEX IF NOT EXISTS idx_balance_package_holds_user_status
    ON balance_package_holds (user_id, status, created_at);
