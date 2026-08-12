package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type accountQuotaEstimateHandlerRepo struct {
	values map[string]string
}

func (r *accountQuotaEstimateHandlerRepo) Get(_ context.Context, key string) (*service.Setting, error) {
	value, ok := r.values[key]
	if !ok {
		return nil, service.ErrSettingNotFound
	}
	return &service.Setting{Key: key, Value: value}, nil
}

func (r *accountQuotaEstimateHandlerRepo) GetValue(_ context.Context, key string) (string, error) {
	value, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return value, nil
}

func (r *accountQuotaEstimateHandlerRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}

func (r *accountQuotaEstimateHandlerRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			result[key] = value
		}
	}
	return result, nil
}

func (r *accountQuotaEstimateHandlerRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	if r.values == nil {
		r.values = make(map[string]string)
	}
	for key, value := range settings {
		r.values[key] = value
	}
	return nil
}

func (r *accountQuotaEstimateHandlerRepo) GetAll(_ context.Context) (map[string]string, error) {
	result := make(map[string]string, len(r.values))
	for key, value := range r.values {
		result[key] = value
	}
	return result, nil
}

func (r *accountQuotaEstimateHandlerRepo) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func newAccountQuotaEstimateHandler() (*SettingHandler, *accountQuotaEstimateHandlerRepo) {
	gin.SetMode(gin.TestMode)
	repo := &accountQuotaEstimateHandlerRepo{}
	svc := service.NewSettingService(repo, &config.Config{})
	return NewSettingHandler(svc, nil, nil, nil, nil, nil, nil), repo
}

func performAccountQuotaEstimateRequest(
	t *testing.T,
	h *SettingHandler,
	method string,
	body any,
) *httptest.ResponseRecorder {
	t.Helper()
	var requestBody *bytes.Reader
	if body == nil {
		requestBody = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		requestBody = bytes.NewReader(raw)
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(method, "/api/v1/admin/settings/account-quota-estimate", requestBody)
	c.Request.Header.Set("Content-Type", "application/json")
	if method == http.MethodGet {
		h.GetAccountQuotaEstimateSettings(c)
	} else {
		h.UpdateAccountQuotaEstimateSettings(c)
	}
	return recorder
}

func decodeAccountQuotaEstimateResponse(t *testing.T, recorder *httptest.ResponseRecorder) struct {
	Code int `json:"code"`
	Data struct {
		LowQualityThresholdUSD  float64 `json:"low_quality_threshold_usd"`
		HighQualityThresholdUSD float64 `json:"high_quality_threshold_usd"`
	} `json:"data"`
} {
	t.Helper()
	var body struct {
		Code int `json:"code"`
		Data struct {
			LowQualityThresholdUSD  float64 `json:"low_quality_threshold_usd"`
			HighQualityThresholdUSD float64 `json:"high_quality_threshold_usd"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	return body
}

func TestGetAccountQuotaEstimateSettingsHandlerReturnsDefaults(t *testing.T) {
	h, _ := newAccountQuotaEstimateHandler()

	recorder := performAccountQuotaEstimateRequest(t, h, http.MethodGet, nil)
	require.Equal(t, http.StatusOK, recorder.Code)
	body := decodeAccountQuotaEstimateResponse(t, recorder)
	require.Equal(t, 0, body.Code)
	require.Equal(t, 100.0, body.Data.LowQualityThresholdUSD)
	require.Equal(t, 120.0, body.Data.HighQualityThresholdUSD)
}

func TestUpdateAccountQuotaEstimateSettingsHandlerPersistsSettings(t *testing.T) {
	h, repo := newAccountQuotaEstimateHandler()

	recorder := performAccountQuotaEstimateRequest(t, h, http.MethodPut, map[string]any{
		"low_quality_threshold_usd":  95.5,
		"high_quality_threshold_usd": 130.5,
	})
	require.Equal(t, http.StatusOK, recorder.Code)
	body := decodeAccountQuotaEstimateResponse(t, recorder)
	require.Equal(t, 95.5, body.Data.LowQualityThresholdUSD)
	require.Equal(t, 130.5, body.Data.HighQualityThresholdUSD)
	require.Contains(t, repo.values[service.SettingKeyAccountQuotaEstimateSettings], `"low_quality_threshold_usd":95.5`)
}

func TestUpdateAccountQuotaEstimateSettingsHandlerRejectsInvalidPayload(t *testing.T) {
	tests := map[string]map[string]any{
		"missing low": {
			"high_quality_threshold_usd": 120,
		},
		"missing high": {
			"low_quality_threshold_usd": 100,
		},
		"negative": {
			"low_quality_threshold_usd":  -1,
			"high_quality_threshold_usd": 120,
		},
		"equal": {
			"low_quality_threshold_usd":  120,
			"high_quality_threshold_usd": 120,
		},
		"reversed": {
			"low_quality_threshold_usd":  130,
			"high_quality_threshold_usd": 120,
		},
	}

	for name, payload := range tests {
		t.Run(name, func(t *testing.T) {
			h, repo := newAccountQuotaEstimateHandler()
			recorder := performAccountQuotaEstimateRequest(t, h, http.MethodPut, payload)
			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.NotContains(t, repo.values, service.SettingKeyAccountQuotaEstimateSettings)
		})
	}
}
