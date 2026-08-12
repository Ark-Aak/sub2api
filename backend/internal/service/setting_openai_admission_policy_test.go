//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openAIAdmissionPolicyRepoStub struct {
	mu       sync.Mutex
	values   map[string]string
	getCalls int
	getErr   error
	setErr   error
}

type blockingOpenAIAdmissionPolicyRepo struct {
	*openAIAdmissionPolicyRepoStub
	getStarted chan struct{}
	releaseGet chan struct{}
	once       sync.Once
}

func (r *blockingOpenAIAdmissionPolicyRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	r.getCalls++
	value, ok := r.values[key]
	r.mu.Unlock()
	r.once.Do(func() { close(r.getStarted) })
	<-r.releaseGet
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *openAIAdmissionPolicyRepoStub) Get(context.Context, string) (*Setting, error) {
	return nil, ErrSettingNotFound
}

func (r *openAIAdmissionPolicyRepoStub) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getCalls++
	if r.getErr != nil {
		return "", r.getErr
	}
	value, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *openAIAdmissionPolicyRepoStub) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.setErr != nil {
		return r.setErr
	}
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}

func (r *openAIAdmissionPolicyRepoStub) GetMultiple(context.Context, []string) (map[string]string, error) {
	return nil, nil
}

func (r *openAIAdmissionPolicyRepoStub) SetMultiple(context.Context, map[string]string) error {
	return nil
}

func (r *openAIAdmissionPolicyRepoStub) GetAll(context.Context) (map[string]string, error) {
	return nil, nil
}

func (r *openAIAdmissionPolicyRepoStub) Delete(context.Context, string) error {
	return nil
}

func (r *openAIAdmissionPolicyRepoStub) getCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getCalls
}

func TestOpenAIAdmissionPolicyDefaultsAreValidAndOff(t *testing.T) {
	settings := DefaultOpenAIAdmissionPolicySettings()
	require.Equal(t, OpenAIAdmissionPolicyVersion, settings.Version)
	require.Equal(t, OpenAIAdmissionPolicyModeOff, settings.Mode)
	require.Zero(t, settings.Rollout.Percentage)
	require.False(t, settings.AutoRollback.Enabled)
	require.NotNil(t, settings.Rollout.GroupAllowlist)
	require.NoError(t, validateOpenAIAdmissionPolicySettings(settings))
}

func TestSetOpenAIAdmissionPolicySettingsRejectsInvalidPolicy(t *testing.T) {
	repo := &openAIAdmissionPolicyRepoStub{}
	service := NewSettingService(repo, &config.Config{})

	tests := []struct {
		name   string
		mutate func(*OpenAIAdmissionPolicySettings)
	}{
		{name: "unsupported version", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Version++ }},
		{name: "unknown mode", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Mode = "enabled" }},
		{name: "too many reselections", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Admission.MaxReselectAttempts = 9 }},
		{name: "unknown wait strategy", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Admission.WaitStrategy = "random" }},
		{name: "wait deadline too short", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Admission.TotalWaitTimeoutMS = 999 }},
		{name: "slice exceeds deadline", mutate: func(s *OpenAIAdmissionPolicySettings) {
			s.Admission.TotalWaitTimeoutMS = 1_000
			s.Admission.WaitSliceMS = 1_001
		}},
		{name: "renew interval too short", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Lease.RenewIntervalSeconds = 4 }},
		{name: "operation timeout too long", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Lease.OperationTimeoutMS = 5_001 }},
		{name: "renew cannot reach fail closed deadline", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Lease.RenewIntervalSeconds = s.Lease.FailClosedAfterSeconds }},
		{name: "unknown disconnect policy", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Lease.DisconnectPolicy = "drop" }},
		{name: "unknown lease lost policy", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Lease.LeaseLostPolicy = "ignore" }},
		{name: "minimum samples exceeds window", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.MinSamples = 17 }},
		{name: "sample age too short", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.SampleMaxAgeSeconds = 29 }},
		{name: "ttft too small", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.AbsoluteTTFTMS = 99 }},
		{name: "relative multiplier too high", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.RelativeTTFTMultiplier = 10.1 }},
		{name: "error rate out of range", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.ErrorRateThreshold = 1.1 }},
		{name: "error rate is not finite", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.ErrorRateThreshold = math.NaN() }},
		{name: "slow count exceeds window", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.SlowCount = 9 }},
		{name: "max cooldown below cooldown", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.MaxCooldownSeconds = 299 }},
		{name: "wrong commit point", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.CommitPoint = "on_admission" }},
		{name: "wrong mutation mode", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.MutationMode = "set" }},
		{name: "wrong conflict policy", mutate: func(s *OpenAIAdmissionPolicySettings) { s.Sticky.ConflictPolicy = "overwrite" }},
		{name: "unimplemented auto rollback", mutate: func(s *OpenAIAdmissionPolicySettings) { s.AutoRollback.Enabled = true }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings := DefaultOpenAIAdmissionPolicySettings()
			tt.mutate(settings)
			require.Error(t, service.SetOpenAIAdmissionPolicySettings(context.Background(), settings))
			require.Empty(t, repo.values)
		})
	}
}

func TestOpenAIAdmissionPolicyCacheIsImmutableAndHotAfterUpdate(t *testing.T) {
	repo := &openAIAdmissionPolicyRepoStub{}
	service := NewSettingService(repo, &config.Config{})

	initial, err := service.GetOpenAIAdmissionPolicySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, OpenAIAdmissionPolicyModeOff, initial.Mode)
	require.Equal(t, 1, repo.getCount())

	updated := DefaultOpenAIAdmissionPolicySettings()
	updated.Mode = " ENFORCE "
	updated.Sticky.MinSamples = 10
	require.NoError(t, service.SetOpenAIAdmissionPolicySettings(context.Background(), updated))

	updated.Mode = OpenAIAdmissionPolicyModeObserve
	updated.Sticky.MinSamples = 1
	first, err := service.GetOpenAIAdmissionPolicySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, OpenAIAdmissionPolicyModeEnforce, first.Mode)
	require.Equal(t, 10, first.Sticky.MinSamples)
	require.Equal(t, 1, repo.getCount(), "hot update must not wait for a DB reload")

	first.Mode = OpenAIAdmissionPolicyModeOff
	first.Sticky.MinSamples = 2
	second, err := service.GetOpenAIAdmissionPolicySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, OpenAIAdmissionPolicyModeEnforce, second.Mode)
	require.Equal(t, 10, second.Sticky.MinSamples)
}

func TestOpenAIAdmissionPolicyPersistenceFailureKeepsPriorSnapshot(t *testing.T) {
	repo := &openAIAdmissionPolicyRepoStub{}
	service := NewSettingService(repo, &config.Config{})
	_, err := service.GetOpenAIAdmissionPolicySettings(context.Background())
	require.NoError(t, err)

	repo.mu.Lock()
	repo.setErr = errors.New("database unavailable")
	repo.mu.Unlock()
	updated := DefaultOpenAIAdmissionPolicySettings()
	updated.Mode = OpenAIAdmissionPolicyModeEnforce
	require.Error(t, service.SetOpenAIAdmissionPolicySettings(context.Background(), updated))

	got, err := service.GetOpenAIAdmissionPolicySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, OpenAIAdmissionPolicyModeOff, got.Mode)
}

func TestOpenAIAdmissionPolicyCacheMissCannotOverwriteConcurrentSet(t *testing.T) {
	stored := DefaultOpenAIAdmissionPolicySettings()
	storedJSON, err := json.Marshal(stored)
	require.NoError(t, err)
	repo := &blockingOpenAIAdmissionPolicyRepo{
		openAIAdmissionPolicyRepoStub: &openAIAdmissionPolicyRepoStub{values: map[string]string{
			SettingKeyOpenAIAdmissionPolicySettings: string(storedJSON),
		}},
		getStarted: make(chan struct{}),
		releaseGet: make(chan struct{}),
	}
	service := NewSettingService(repo, &config.Config{})

	getDone := make(chan error, 1)
	go func() {
		_, getErr := service.GetOpenAIAdmissionPolicySettings(context.Background())
		getDone <- getErr
	}()
	<-repo.getStarted

	updated := DefaultOpenAIAdmissionPolicySettings()
	updated.Mode = OpenAIAdmissionPolicyModeActive
	setDone := make(chan error, 1)
	go func() {
		setDone <- service.SetOpenAIAdmissionPolicySettings(context.Background(), updated)
	}()

	select {
	case setErr := <-setDone:
		require.Failf(t, "set published before stale load completed", "error: %v", setErr)
	case <-time.After(25 * time.Millisecond):
	}
	close(repo.releaseGet)
	require.NoError(t, <-getDone)
	require.NoError(t, <-setDone)

	got, err := service.GetOpenAIAdmissionPolicySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, OpenAIAdmissionPolicyModeActive, got.Mode)
}

func TestOpenAIAdmissionPolicyStoredJSONIsStrict(t *testing.T) {
	repo := &openAIAdmissionPolicyRepoStub{values: map[string]string{
		SettingKeyOpenAIAdmissionPolicySettings: `{"version":1,"mode":"enforce","admission":{"max_reselect_attempts":3,"require_fresh_slot":true,"reserve_before_forward":true,"wait_strategy":"dynamic_reschedule","total_wait_timeout_ms":45000,"wait_slice_ms":5000,"unknown":true},"lease":{"renew_interval_seconds":10,"operation_timeout_ms":500,"fail_closed_after_seconds":30,"disconnect_policy":"hold_until_upstream_drain","lease_lost_policy":"abort_before_output_drain_after_output"},"sticky":{"min_samples":8,"sample_window":16,"sample_max_age_seconds":1800,"absolute_ttft_ms":8000,"relative_ttft_multiplier":2,"error_rate_threshold":0.5,"consecutive_slow":3,"slow_count":5,"slow_window":8,"cooldown_seconds":300,"max_cooldown_seconds":1800,"commit_point":"first_semantic_output","mutation_mode":"versioned_cas","conflict_policy":"preserve_current"}}`,
	}}
	service := NewSettingService(repo, &config.Config{})

	got, err := service.GetOpenAIAdmissionPolicySettings(context.Background())
	require.Error(t, err)
	require.Equal(t, OpenAIAdmissionPolicyModeOff, got.Mode, "unknown fields must fail closed")

	got, err = service.GetOpenAIAdmissionPolicySettings(context.Background())
	require.Error(t, err, "cached fail-off snapshots must retain the load error for admin callers")
	require.Equal(t, OpenAIAdmissionPolicyModeOff, got.Mode)
	require.Equal(t, 1, repo.getCount())
}

func TestOpenAIAdmissionPolicyRepositoryErrorsAreBrieflyCached(t *testing.T) {
	repo := &openAIAdmissionPolicyRepoStub{getErr: errors.New("database unavailable")}
	settingService := NewSettingService(repo, &config.Config{})

	first, err := settingService.GetOpenAIAdmissionPolicySettings(context.Background())
	require.ErrorContains(t, err, "database unavailable")
	require.Equal(t, OpenAIAdmissionPolicyModeOff, first.Mode)

	second, err := settingService.GetOpenAIAdmissionPolicySettings(context.Background())
	require.ErrorContains(t, err, "database unavailable")
	require.Equal(t, OpenAIAdmissionPolicyModeOff, second.Mode)
	require.Equal(t, 1, repo.getCount())
}

func TestOpenAIAdmissionPolicyCallerCancellationIsNotCached(t *testing.T) {
	repo := &openAIAdmissionPolicyRepoStub{getErr: context.Canceled}
	settingService := NewSettingService(repo, &config.Config{})

	_, err := settingService.GetOpenAIAdmissionPolicySettings(context.Background())
	require.ErrorIs(t, err, context.Canceled)
	_, err = settingService.GetOpenAIAdmissionPolicySettings(context.Background())
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 2, repo.getCount())
}

func TestParseOpenAIAdmissionPolicyRejectsNullValues(t *testing.T) {
	settings := DefaultOpenAIAdmissionPolicySettings()
	data, err := json.Marshal(settings)
	require.NoError(t, err)

	var policy map[string]any
	require.NoError(t, json.Unmarshal(data, &policy))
	policy["mode"] = nil
	data, err = json.Marshal(policy)
	require.NoError(t, err)
	_, err = ParseOpenAIAdmissionPolicySettingsJSON(data)
	require.ErrorContains(t, err, "openai_admission_policy_settings.mode cannot be null")
}

func TestOpenAIAdmissionPolicyEmptyAllowlistMarshalsAsArray(t *testing.T) {
	cloned := cloneOpenAIAdmissionPolicySettings(DefaultOpenAIAdmissionPolicySettings())
	require.NotNil(t, cloned.Rollout.GroupAllowlist)
	data, err := json.Marshal(cloned)
	require.NoError(t, err)
	require.Contains(t, string(data), `"group_allowlist":[]`)
}

func TestSetOpenAIAdmissionPolicyCanonicalizesNilAllowlist(t *testing.T) {
	repo := &openAIAdmissionPolicyRepoStub{}
	settingService := NewSettingService(repo, &config.Config{})
	policy := DefaultOpenAIAdmissionPolicySettings()
	policy.Rollout.GroupAllowlist = nil

	require.NoError(t, settingService.SetOpenAIAdmissionPolicySettings(context.Background(), policy))
	raw := repo.values[SettingKeyOpenAIAdmissionPolicySettings]
	require.Contains(t, raw, `"group_allowlist":[]`)

	parsed, err := ParseOpenAIAdmissionPolicySettingsJSON([]byte(raw))
	require.NoError(t, err)
	require.NotNil(t, parsed.Rollout.GroupAllowlist)
	require.Empty(t, parsed.Rollout.GroupAllowlist)
}
