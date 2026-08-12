package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
)

const (
	defaultLowQualityQuotaThresholdUSD  = 100.0
	defaultHighQualityQuotaThresholdUSD = 120.0
)

// AccountQuotaEstimateSettings controls the quality labels shown for an
// estimated OpenAI OAuth weekly quota. Estimates below the low threshold are
// marked poor; estimates above the high threshold are marked good.
type AccountQuotaEstimateSettings struct {
	LowQualityThresholdUSD  float64 `json:"low_quality_threshold_usd"`
	HighQualityThresholdUSD float64 `json:"high_quality_threshold_usd"`
}

// DefaultAccountQuotaEstimateSettings returns the account quota estimate
// thresholds used when no valid setting has been stored.
func DefaultAccountQuotaEstimateSettings() *AccountQuotaEstimateSettings {
	return &AccountQuotaEstimateSettings{
		LowQualityThresholdUSD:  defaultLowQualityQuotaThresholdUSD,
		HighQualityThresholdUSD: defaultHighQualityQuotaThresholdUSD,
	}
}

func validateAccountQuotaEstimateSettings(settings *AccountQuotaEstimateSettings) error {
	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}
	low := settings.LowQualityThresholdUSD
	high := settings.HighQualityThresholdUSD
	if math.IsNaN(low) || math.IsInf(low, 0) || math.IsNaN(high) || math.IsInf(high, 0) {
		return fmt.Errorf("quota estimate thresholds must be finite numbers")
	}
	if low < 0 || high < 0 {
		return fmt.Errorf("quota estimate thresholds cannot be negative")
	}
	if low >= high {
		return fmt.Errorf("low quality threshold must be less than high quality threshold")
	}
	return nil
}

// GetAccountQuotaEstimateSettings returns the configured quota estimate
// thresholds. Missing, empty, malformed, or semantically invalid values fall
// back to defaults so a damaged optional display setting cannot break the
// account management page.
func (s *SettingService) GetAccountQuotaEstimateSettings(ctx context.Context) (*AccountQuotaEstimateSettings, error) {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAccountQuotaEstimateSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return DefaultAccountQuotaEstimateSettings(), nil
		}
		return nil, fmt.Errorf("get account quota estimate settings: %w", err)
	}
	if strings.TrimSpace(value) == "" {
		return DefaultAccountQuotaEstimateSettings(), nil
	}

	settings := &AccountQuotaEstimateSettings{}
	if err := json.Unmarshal([]byte(value), settings); err != nil {
		slog.Warn("failed to unmarshal account quota estimate settings, falling back to defaults",
			"error", err, "key", SettingKeyAccountQuotaEstimateSettings)
		return DefaultAccountQuotaEstimateSettings(), nil
	}
	if err := validateAccountQuotaEstimateSettings(settings); err != nil {
		slog.Warn("invalid account quota estimate settings, falling back to defaults",
			"error", err, "key", SettingKeyAccountQuotaEstimateSettings)
		return DefaultAccountQuotaEstimateSettings(), nil
	}
	return settings, nil
}

// SetAccountQuotaEstimateSettings validates and persists the quota estimate
// thresholds as one atomic JSON setting.
func (s *SettingService) SetAccountQuotaEstimateSettings(ctx context.Context, settings *AccountQuotaEstimateSettings) error {
	if err := validateAccountQuotaEstimateSettings(settings); err != nil {
		return err
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal account quota estimate settings: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyAccountQuotaEstimateSettings, string(data)); err != nil {
		return fmt.Errorf("set account quota estimate settings: %w", err)
	}
	return nil
}
