package service

import (
	"context"
	"math"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type accountQuotaEstimateSettingRepo struct {
	values map[string]string
}

func (r *accountQuotaEstimateSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	value, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: value}, nil
}

func (r *accountQuotaEstimateSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	value, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *accountQuotaEstimateSettingRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}

func (r *accountQuotaEstimateSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			result[key] = value
		}
	}
	return result, nil
}

func (r *accountQuotaEstimateSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	if r.values == nil {
		r.values = make(map[string]string)
	}
	for key, value := range settings {
		r.values[key] = value
	}
	return nil
}

func (r *accountQuotaEstimateSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	result := make(map[string]string, len(r.values))
	for key, value := range r.values {
		result[key] = value
	}
	return result, nil
}

func (r *accountQuotaEstimateSettingRepo) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func newAccountQuotaEstimateTestService(repo SettingRepository) *SettingService {
	return NewSettingService(repo, &config.Config{})
}

func TestGetAccountQuotaEstimateSettingsDefaults(t *testing.T) {
	svc := newAccountQuotaEstimateTestService(&accountQuotaEstimateSettingRepo{})

	settings, err := svc.GetAccountQuotaEstimateSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, DefaultAccountQuotaEstimateSettings(), settings)
}

func TestGetAccountQuotaEstimateSettingsStoredValue(t *testing.T) {
	repo := &accountQuotaEstimateSettingRepo{values: map[string]string{
		SettingKeyAccountQuotaEstimateSettings: `{"low_quality_threshold_usd":95.5,"high_quality_threshold_usd":130}`,
	}}
	svc := newAccountQuotaEstimateTestService(repo)

	settings, err := svc.GetAccountQuotaEstimateSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, 95.5, settings.LowQualityThresholdUSD)
	require.Equal(t, 130.0, settings.HighQualityThresholdUSD)
}

func TestGetAccountQuotaEstimateSettingsInvalidValueFallsBack(t *testing.T) {
	tests := map[string]string{
		"empty":          "   ",
		"malformed json": "{not-json",
		"negative":       `{"low_quality_threshold_usd":-1,"high_quality_threshold_usd":120}`,
		"same threshold": `{"low_quality_threshold_usd":120,"high_quality_threshold_usd":120}`,
		"reversed":       `{"low_quality_threshold_usd":130,"high_quality_threshold_usd":120}`,
	}

	for name, value := range tests {
		t.Run(name, func(t *testing.T) {
			repo := &accountQuotaEstimateSettingRepo{values: map[string]string{
				SettingKeyAccountQuotaEstimateSettings: value,
			}}
			svc := newAccountQuotaEstimateTestService(repo)

			settings, err := svc.GetAccountQuotaEstimateSettings(context.Background())
			require.NoError(t, err)
			require.Equal(t, DefaultAccountQuotaEstimateSettings(), settings)
		})
	}
}

func TestSetAccountQuotaEstimateSettingsValidation(t *testing.T) {
	svc := newAccountQuotaEstimateTestService(&accountQuotaEstimateSettingRepo{})

	tests := map[string]*AccountQuotaEstimateSettings{
		"nil":      nil,
		"nan low":  {LowQualityThresholdUSD: math.NaN(), HighQualityThresholdUSD: 120},
		"inf high": {LowQualityThresholdUSD: 100, HighQualityThresholdUSD: math.Inf(1)},
		"negative": {LowQualityThresholdUSD: -1, HighQualityThresholdUSD: 120},
		"equal":    {LowQualityThresholdUSD: 120, HighQualityThresholdUSD: 120},
		"reversed": {LowQualityThresholdUSD: 121, HighQualityThresholdUSD: 120},
	}
	for name, settings := range tests {
		t.Run(name, func(t *testing.T) {
			require.Error(t, svc.SetAccountQuotaEstimateSettings(context.Background(), settings))
		})
	}
}

func TestSetAccountQuotaEstimateSettingsRoundTrip(t *testing.T) {
	repo := &accountQuotaEstimateSettingRepo{}
	svc := newAccountQuotaEstimateTestService(repo)
	want := &AccountQuotaEstimateSettings{
		LowQualityThresholdUSD:  99.25,
		HighQualityThresholdUSD: 125.75,
	}

	require.NoError(t, svc.SetAccountQuotaEstimateSettings(context.Background(), want))
	stored, err := svc.GetAccountQuotaEstimateSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, want, stored)
}
