package service

import (
	"context"
	"time"
)

const (
	BalancePackageStatusActive    = "active"
	BalancePackageStatusExhausted = "exhausted"
	BalancePackageStatusExpired   = "expired"
	BalancePackageStatusRefunded  = "refunded"
	BalancePackageStatusVoided    = "voided"
)

// BalancePackagePlan is a purchasable USD-denominated package for standard
// billing groups. MonthlyLimitUSD is required; day/week limits are optional.
// All limits use rolling 24-hour, 7-day and 30-day windows.
type BalancePackagePlan struct {
	ID            int64    `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Price         float64  `json:"price"`
	OriginalPrice *float64 `json:"original_price,omitempty"`
	Currency      string   `json:"currency,omitempty"`
	// BalanceAmount is a compatibility alias for MonthlyLimitUSD.
	BalanceAmount   float64   `json:"balance_amount"`
	ValidityDays    int       `json:"validity_days"`
	ValidityUnit    string    `json:"validity_unit"`
	DailyLimitUSD   *float64  `json:"daily_limit_usd,omitempty"`
	WeeklyLimitUSD  *float64  `json:"weekly_limit_usd,omitempty"`
	MonthlyLimitUSD *float64  `json:"monthly_limit_usd,omitempty"`
	Features        string    `json:"features"`
	ProductName     string    `json:"product_name"`
	ForSale         bool      `json:"for_sale"`
	SortOrder       int       `json:"sort_order"`
	CreatedAt       time.Time `json:"created_at,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

type CreateBalancePackagePlanRequest struct {
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Price           float64  `json:"price"`
	OriginalPrice   *float64 `json:"original_price"`
	Currency        string   `json:"currency"`
	BalanceAmount   float64  `json:"balance_amount"`
	ValidityDays    int      `json:"validity_days"`
	ValidityUnit    string   `json:"validity_unit"`
	DailyLimitUSD   *float64 `json:"daily_limit_usd"`
	WeeklyLimitUSD  *float64 `json:"weekly_limit_usd"`
	MonthlyLimitUSD *float64 `json:"monthly_limit_usd"`
	Features        string   `json:"features"`
	ProductName     string   `json:"product_name"`
	ForSale         bool     `json:"for_sale"`
	SortOrder       int      `json:"sort_order"`
}

type UpdateBalancePackagePlanRequest struct {
	Name            *string  `json:"name"`
	Description     *string  `json:"description"`
	Price           *float64 `json:"price"`
	OriginalPrice   *float64 `json:"original_price"`
	Currency        *string  `json:"currency"`
	BalanceAmount   *float64 `json:"balance_amount"`
	ValidityDays    *int     `json:"validity_days"`
	ValidityUnit    *string  `json:"validity_unit"`
	DailyLimitUSD   *float64 `json:"daily_limit_usd"`
	WeeklyLimitUSD  *float64 `json:"weekly_limit_usd"`
	MonthlyLimitUSD *float64 `json:"monthly_limit_usd"`
	Features        *string  `json:"features"`
	ProductName     *string  `json:"product_name"`
	ForSale         *bool    `json:"for_sale"`
	SortOrder       *int     `json:"sort_order"`
}

// UserBalancePackage is the user-facing package state. EffectiveAvailable is
// the amount usable now after applying its rolling-window limits. TotalAmount
// and RemainingAmount remain API compatibility fields and are not spend caps.
type UserBalancePackage struct {
	ID                 int64      `json:"id"`
	UserID             int64      `json:"user_id"`
	UserEmail          string     `json:"user_email,omitempty"`
	UserUsername       string     `json:"user_username,omitempty"`
	PlanID             *int64     `json:"plan_id,omitempty"`
	SourceOrderID      *int64     `json:"source_order_id,omitempty"`
	Name               string     `json:"name"`
	Status             string     `json:"status"`
	TotalAmount        float64    `json:"total_amount"`
	RemainingAmount    float64    `json:"remaining_amount"`
	EffectiveAvailable float64    `json:"effective_available"`
	DailyLimitUSD      *float64   `json:"daily_limit_usd,omitempty"`
	WeeklyLimitUSD     *float64   `json:"weekly_limit_usd,omitempty"`
	MonthlyLimitUSD    *float64   `json:"monthly_limit_usd,omitempty"`
	DailyUsageUSD      float64    `json:"daily_usage_usd"`
	WeeklyUsageUSD     float64    `json:"weekly_usage_usd"`
	MonthlyUsageUSD    float64    `json:"monthly_usage_usd"`
	DailyWindowStart   *time.Time `json:"daily_window_start,omitempty"`
	WeeklyWindowStart  *time.Time `json:"weekly_window_start,omitempty"`
	MonthlyWindowStart *time.Time `json:"monthly_window_start,omitempty"`
	StartsAt           time.Time  `json:"starts_at"`
	ExpiresAt          time.Time  `json:"expires_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type AdminBalancePackageListParams struct {
	Page     int
	PageSize int
	Keyword  string
	Status   string
	PlanID   int64
}

type BalancePackageSummary struct {
	PackageAvailable   float64 `json:"package_available"`
	PermanentBalance   float64 `json:"permanent_balance"`
	TotalAvailable     float64 `json:"total_available"`
	ActivePackageCount int     `json:"active_package_count"`
}

type AdminGrantBalancePackageRequest struct {
	UserID    int64      `json:"user_id"`
	PlanID    int64      `json:"plan_id"`
	StartsAt  *time.Time `json:"starts_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Reason    string     `json:"reason"`
}

type AdminResetBalancePackageUsageRequest struct {
	Daily   bool   `json:"daily"`
	Weekly  bool   `json:"weekly"`
	Monthly bool   `json:"monthly"`
	Reason  string `json:"reason"`
}

type AdminUpdateBalancePackageExpiryRequest struct {
	ExpiresAt time.Time `json:"expires_at"`
	Reason    string    `json:"reason"`
}

type AdminBalancePackageReasonRequest struct {
	Reason string `json:"reason"`
}

// BalancePackageBalanceLoader is optional on UserRepository implementations.
// Billing and API-key auth use it through a type assertion so existing test
// doubles remain source-compatible.
type BalancePackageBalanceLoader interface {
	GetAvailableBalancePackageAmount(ctx context.Context, userID int64) (float64, error)
}
