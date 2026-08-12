//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type admissionPolicySettingRepoStub struct {
	*settingHandlerRepoStub
	setErr error
}

func (r *admissionPolicySettingRepoStub) Set(_ context.Context, key, value string) error {
	if r.setErr != nil {
		return r.setErr
	}
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}

func TestOpenAIAdmissionPolicyDTOConversionRoundTrip(t *testing.T) {
	want := service.DefaultOpenAIAdmissionPolicySettings()
	want.Mode = service.OpenAIAdmissionPolicyModeObserve
	want.Admission.WaitStrategy = service.OpenAIAdmissionWaitStrategyFixedAccount

	got := openaiAdmissionPolicySettingsFromDTO(openaiAdmissionPolicySettingsToDTO(want))
	require.Equal(t, want, got)
}

func TestSettingHandlerOpenAIAdmissionPolicyPutGetRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &admissionPolicySettingRepoStub{settingHandlerRepoStub: &settingHandlerRepoStub{
		values: map[string]string{service.SettingKeyPromoCodeEnabled: "true"},
	}}
	settingService := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	handler := NewSettingHandler(settingService, nil, nil, nil, nil, nil, nil)

	policy := openaiAdmissionPolicySettingsToDTO(service.DefaultOpenAIAdmissionPolicySettings())
	policy.Mode = service.OpenAIAdmissionPolicyModeObserve
	body, err := json.Marshal(map[string]any{"openai_admission_policy_settings": policy})
	require.NoError(t, err)

	putRecorder := httptest.NewRecorder()
	putContext, _ := gin.CreateTestContext(putRecorder)
	putContext.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings", bytes.NewReader(body))
	putContext.Request.Header.Set("Content-Type", "application/json")
	handler.UpdateSettings(putContext)
	require.Equal(t, http.StatusOK, putRecorder.Code, putRecorder.Body.String())
	require.NotEmpty(t, repo.values[service.SettingKeyOpenAIAdmissionPolicySettings])

	getRecorder := httptest.NewRecorder()
	getContext, _ := gin.CreateTestContext(getRecorder)
	getContext.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil)
	handler.GetSettings(getContext)
	require.Equal(t, http.StatusOK, getRecorder.Code, getRecorder.Body.String())

	var envelope response.Response
	require.NoError(t, json.Unmarshal(getRecorder.Body.Bytes(), &envelope))
	data, ok := envelope.Data.(map[string]any)
	require.True(t, ok)
	policyData, ok := data["openai_admission_policy_settings"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, service.OpenAIAdmissionPolicyModeObserve, policyData["mode"])
	require.Equal(t, float64(service.OpenAIAdmissionPolicyVersion), policyData["version"])
}

func TestSettingHandlerOpenAIAdmissionPolicyRejectsInvalidVersion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &admissionPolicySettingRepoStub{settingHandlerRepoStub: &settingHandlerRepoStub{
		values: map[string]string{service.SettingKeyPromoCodeEnabled: "true"},
	}}
	settingService := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	handler := NewSettingHandler(settingService, nil, nil, nil, nil, nil, nil)

	policy := openaiAdmissionPolicySettingsToDTO(service.DefaultOpenAIAdmissionPolicySettings())
	policy.Version++
	body, err := json.Marshal(map[string]any{"openai_admission_policy_settings": policy})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	handler.UpdateSettings(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Empty(t, repo.values[service.SettingKeyOpenAIAdmissionPolicySettings])
}

func TestSettingHandlerOpenAIAdmissionPolicyPersistenceFailureIsServerError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &admissionPolicySettingRepoStub{
		settingHandlerRepoStub: &settingHandlerRepoStub{
			values: map[string]string{service.SettingKeyPromoCodeEnabled: "true"},
		},
		setErr: errors.New("database unavailable"),
	}
	settingService := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	handler := NewSettingHandler(settingService, nil, nil, nil, nil, nil, nil)

	body, err := json.Marshal(map[string]any{
		"openai_admission_policy_settings": openaiAdmissionPolicySettingsToDTO(service.DefaultOpenAIAdmissionPolicySettings()),
	})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	handler.UpdateSettings(c)
	require.Equal(t, http.StatusInternalServerError, recorder.Code, recorder.Body.String())
	require.Empty(t, repo.values[service.SettingKeyOpenAIAdmissionPolicySettings])
}

func TestSettingHandlerOpenAIAdmissionPolicyRejectsUnknownField(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &admissionPolicySettingRepoStub{settingHandlerRepoStub: &settingHandlerRepoStub{
		values: map[string]string{service.SettingKeyPromoCodeEnabled: "true"},
	}}
	settingService := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	handler := NewSettingHandler(settingService, nil, nil, nil, nil, nil, nil)

	policy := openaiAdmissionPolicySettingsToDTO(service.DefaultOpenAIAdmissionPolicySettings())
	policyJSON, err := json.Marshal(policy)
	require.NoError(t, err)
	var rawPolicy map[string]any
	require.NoError(t, json.Unmarshal(policyJSON, &rawPolicy))
	rawPolicy["mod"] = "enforce"
	body, err := json.Marshal(map[string]any{"openai_admission_policy_settings": rawPolicy})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	handler.UpdateSettings(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Empty(t, repo.values[service.SettingKeyOpenAIAdmissionPolicySettings])
}

func TestSettingHandlerOpenAIAdmissionPolicyRejectsScalarNull(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &admissionPolicySettingRepoStub{settingHandlerRepoStub: &settingHandlerRepoStub{
		values: map[string]string{service.SettingKeyPromoCodeEnabled: "true"},
	}}
	settingService := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	handler := NewSettingHandler(settingService, nil, nil, nil, nil, nil, nil)

	policyJSON, err := json.Marshal(openaiAdmissionPolicySettingsToDTO(service.DefaultOpenAIAdmissionPolicySettings()))
	require.NoError(t, err)
	var rawPolicy map[string]any
	require.NoError(t, json.Unmarshal(policyJSON, &rawPolicy))
	sticky := rawPolicy["sticky"].(map[string]any)
	sticky["availability_fallback"] = nil
	body, err := json.Marshal(map[string]any{"openai_admission_policy_settings": rawPolicy})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	handler.UpdateSettings(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Empty(t, repo.values[service.SettingKeyOpenAIAdmissionPolicySettings])
}

func TestSettingHandlerOmitsInvalidStoredAdmissionPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &admissionPolicySettingRepoStub{settingHandlerRepoStub: &settingHandlerRepoStub{
		values: map[string]string{
			service.SettingKeyPromoCodeEnabled:              "true",
			service.SettingKeyOpenAIAdmissionPolicySettings: `{"version":2}`,
		},
	}}
	settingService := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	handler := NewSettingHandler(settingService, nil, nil, nil, nil, nil, nil)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil)
	handler.GetSettings(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var envelope response.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	data, ok := envelope.Data.(map[string]any)
	require.True(t, ok)
	_, exists := data["openai_admission_policy_settings"]
	require.False(t, exists, "invalid/future schemas must not be presented as a loaded default")
}

func TestOpenAIAdmissionPolicyUpdateIsAudited(t *testing.T) {
	changed := diffSettings(
		&service.SystemSettings{},
		&service.SystemSettings{},
		nil,
		nil,
		UpdateSettingsRequest{
			OpenAIAdmissionPolicySettings: openaiAdmissionPolicySettingsToDTO(service.DefaultOpenAIAdmissionPolicySettings()),
		},
	)
	require.Contains(t, changed, "openai_admission_policy_settings")
}
