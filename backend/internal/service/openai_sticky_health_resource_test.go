package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type stickyHealthResourceAccountRepo struct {
	AccountRepository
	accounts []Account
}

func (r *stickyHealthResourceAccountRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]Account, error) {
	return r.list(platform), nil
}

func (r *stickyHealthResourceAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, platform string) ([]Account, error) {
	return r.list(platform), nil
}

func (r *stickyHealthResourceAccountRepo) ListSchedulableUngroupedByPlatform(_ context.Context, platform string) ([]Account, error) {
	return r.list(platform), nil
}

func (r *stickyHealthResourceAccountRepo) list(platform string) []Account {
	result := make([]Account, 0, len(r.accounts))
	for _, account := range r.accounts {
		if account.Platform == platform {
			result = append(result, account)
		}
	}
	return result
}

type stickyHealthResourceCache struct {
	GatewayCache
	windows     map[int64]OpenAIAccountHealthWindow
	singleReads int
	batchReads  int
	batchIDs    []int64
}

type stickyHealthMigrationResourceCache struct {
	*stickyHealthResourceCache
	migrationState OpenAIStickyMigrationState
}

func (c *stickyHealthResourceCache) RecordOpenAIAccountHealthSample(context.Context, int64, string, OpenAIAccountHealthSample, int, time.Duration) (OpenAIAccountHealthWindow, error) {
	panic("unexpected health record")
}

func (c *stickyHealthResourceCache) GetOpenAIAccountHealthWindow(_ context.Context, accountID int64, _ string) (OpenAIAccountHealthWindow, error) {
	c.singleReads++
	window, found := c.windows[accountID]
	if !found {
		return OpenAIAccountHealthWindow{}, ErrOpenAIAccountHealthNotFound
	}
	return window, nil
}

func (c *stickyHealthResourceCache) GetOpenAIAccountHealthWindows(_ context.Context, accountIDs []int64, _ string) (map[int64]OpenAIAccountHealthWindow, error) {
	c.batchReads++
	c.batchIDs = append([]int64(nil), accountIDs...)
	result := make(map[int64]OpenAIAccountHealthWindow, len(accountIDs))
	for _, accountID := range accountIDs {
		if window, found := c.windows[accountID]; found {
			result[accountID] = window
		}
	}
	return result, nil
}

func (c *stickyHealthResourceCache) DeleteOpenAIAccountHealthWindow(context.Context, int64, string) error {
	return nil
}

func (c *stickyHealthMigrationResourceCache) GetOpenAIStickyMigrationState(context.Context, int64, string) (OpenAIStickyMigrationState, error) {
	if !c.migrationState.Valid() {
		return OpenAIStickyMigrationState{}, ErrOpenAIStickyMigrationNotFound
	}
	return c.migrationState, nil
}

func (c *stickyHealthMigrationResourceCache) RecordOpenAIStickyBindingTransition(context.Context, int64, string, int64, int64, int64, string, int, time.Duration, time.Duration, time.Duration, time.Duration, time.Duration) (OpenAIStickyMigrationState, error) {
	panic("unexpected migration transition")
}

func (c *stickyHealthMigrationResourceCache) ConsumeOpenAIStickyColdMigrationSample(context.Context, int64, string, int64, int64, string, time.Duration) (bool, error) {
	panic("unexpected cold migration sample")
}

func (c *stickyHealthMigrationResourceCache) RecordOpenAIStickyCacheUsage(context.Context, int64, string, int64, int64, string, int64, int64, time.Duration) (OpenAIStickyMigrationState, error) {
	panic("unexpected cache usage")
}

func (c *stickyHealthMigrationResourceCache) ClaimOpenAIStickyPreferredBackup(context.Context, int64, string, int64, int64, time.Duration, time.Duration) (int64, error) {
	panic("unexpected backup claim")
}

func stickyHealthResourceWindow(accountID int64, cohort string, now time.Time) OpenAIAccountHealthWindow {
	ttft := int64(100)
	samples := make([]OpenAIAccountHealthSample, 8)
	for index := range samples {
		samples[index] = OpenAIAccountHealthSample{
			ObservedAtUnixMilli: now.Add(time.Duration(index-8) * time.Second).UnixMilli(),
			Success:             true,
			TTFTMS:              &ttft,
		}
	}
	return OpenAIAccountHealthWindow{
		AccountID: accountID,
		Cohort:    cohort,
		State: OpenAIAccountHealthState{
			Revision:           accountID,
			UpdatedAtUnixMilli: now.UnixMilli(),
		},
		Samples: samples,
	}
}

func TestAssessOpenAIStickyHealthBoundsAndBatchesPeerReads(t *testing.T) {
	const accountCount = 100
	accounts := make([]Account, 0, accountCount)
	for id := int64(1); id <= accountCount; id++ {
		accounts = append(accounts, Account{ID: id, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true})
	}
	req := OpenAIAccountScheduleRequest{Platform: PlatformOpenAI, RequestedModel: "gpt-resource-test"}
	cohort := openAIAccountHealthCohortForScheduleRequest(req, &accounts[0])
	now := time.Now()
	windows := make(map[int64]OpenAIAccountHealthWindow, accountCount)
	for id := int64(1); id <= accountCount; id++ {
		windows[id] = stickyHealthResourceWindow(id, cohort, now)
	}
	cache := &stickyHealthResourceCache{windows: windows}
	svc := &OpenAIGatewayService{
		accountRepo: &stickyHealthResourceAccountRepo{accounts: accounts},
		cache:       cache,
	}
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive

	decision := svc.assessOpenAIStickyHealth(context.Background(), req, &accounts[0], policy)

	require.False(t, decision.Assessment.Unhealthy)
	require.Equal(t, 1, cache.singleReads, "the selected account should be read once")
	require.Equal(t, 1, cache.batchReads, "peer windows should use one batch call")
	require.Len(t, cache.batchIDs, openAIAccountHealthPeerReadLimit)
	for _, accountID := range cache.batchIDs {
		require.NotEqual(t, int64(1), accountID)
	}
}

func TestAssessOpenAIStickyHealthMigrationProtectionDoesNotMaskErrors(t *testing.T) {
	now := time.Now()
	account := Account{ID: 101, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true}
	req := OpenAIAccountScheduleRequest{
		Platform:       PlatformOpenAI,
		RequestedModel: "gpt-health-protection",
		SessionHash:    "health-protection",
	}
	cohort := openAIAccountHealthCohortForScheduleRequest(req, &account)
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive

	tests := []struct {
		name        string
		samples     []OpenAIAccountHealthSample
		wantReason  string
		wantBlocked bool
	}{
		{
			name: "error rate bypasses migration protection",
			samples: func() []OpenAIAccountHealthSample {
				samples := make([]OpenAIAccountHealthSample, policy.Sticky.MinSamples)
				for index := range samples {
					samples[index] = OpenAIAccountHealthSample{ObservedAtUnixMilli: now.Add(time.Duration(index) * time.Millisecond).UnixMilli()}
				}
				return samples
			}(),
			wantReason:  "error_rate",
			wantBlocked: false,
		},
		{
			name: "slow TTFT remains migration protected",
			samples: func() []OpenAIAccountHealthSample {
				ttft := int64(policy.Sticky.AbsoluteTTFTMS + 1)
				samples := make([]OpenAIAccountHealthSample, policy.Sticky.MinSamples)
				for index := range samples {
					samples[index] = OpenAIAccountHealthSample{
						ObservedAtUnixMilli: now.Add(time.Duration(index) * time.Millisecond).UnixMilli(),
						Success:             true,
						TTFTMS:              &ttft,
					}
				}
				return samples
			}(),
			wantReason:  "consecutive_slow_ttft",
			wantBlocked: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cache := &stickyHealthMigrationResourceCache{
				stickyHealthResourceCache: &stickyHealthResourceCache{windows: map[int64]OpenAIAccountHealthWindow{
					account.ID: {
						AccountID: account.ID,
						Cohort:    cohort,
						State:     OpenAIAccountHealthState{Revision: 1, UpdatedAtUnixMilli: now.UnixMilli()},
						Samples:   test.samples,
					},
				}},
				migrationState: OpenAIStickyMigrationState{
					Revision:                    1,
					BindingRevision:             1,
					CurrentAccountID:            account.ID,
					ResidenceUntilUnixMilli:     now.Add(time.Hour).UnixMilli(),
					MigrationCooldownUntilMilli: now.Add(time.Hour).UnixMilli(),
				},
			}
			svc := &OpenAIGatewayService{
				accountRepo: &stickyHealthResourceAccountRepo{accounts: []Account{account}},
				cache:       cache,
			}

			decision := svc.assessOpenAIStickyHealth(context.Background(), req, &account, policy)

			require.True(t, decision.Assessment.Unhealthy)
			require.Equal(t, test.wantReason, decision.Assessment.Reason)
			require.Equal(t, test.wantBlocked, decision.MigrationBlocked)
		})
	}
}

func TestAssessOpenAIStickyHealthProtectsSlowSessionUntilCacheTelemetryIsKnown(t *testing.T) {
	now := time.Now()
	account := Account{ID: 102, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true}
	req := OpenAIAccountScheduleRequest{
		Platform:       PlatformOpenAI,
		RequestedModel: "gpt-cache-telemetry-rollout",
		SessionHash:    "cache-telemetry-rollout",
	}
	cohort := openAIAccountHealthCohortForScheduleRequest(req, &account)
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	ttft := int64(policy.Sticky.AbsoluteTTFTMS + 1)
	samples := make([]OpenAIAccountHealthSample, policy.Sticky.MinSamples)
	for index := range samples {
		samples[index] = OpenAIAccountHealthSample{
			ObservedAtUnixMilli: now.Add(time.Duration(index) * time.Millisecond).UnixMilli(),
			Success:             true,
			TTFTMS:              &ttft,
		}
	}

	newService := func(state OpenAIStickyMigrationState, healthSamples []OpenAIAccountHealthSample) *OpenAIGatewayService {
		return &OpenAIGatewayService{
			accountRepo: &stickyHealthResourceAccountRepo{accounts: []Account{account}},
			cache: &stickyHealthMigrationResourceCache{
				stickyHealthResourceCache: &stickyHealthResourceCache{windows: map[int64]OpenAIAccountHealthWindow{
					account.ID: {
						AccountID: account.ID,
						Cohort:    cohort,
						State:     OpenAIAccountHealthState{Revision: 1, UpdatedAtUnixMilli: now.UnixMilli()},
						Samples:   healthSamples,
					},
				}},
				migrationState: state,
			},
		}
	}

	unknown := newService(OpenAIStickyMigrationState{
		Revision:         1,
		BindingRevision:  1,
		CurrentAccountID: account.ID,
	}, samples).assessOpenAIStickyHealth(context.Background(), req, &account, policy)
	require.True(t, unknown.Assessment.Unhealthy)
	require.False(t, unknown.CacheTelemetryKnown)
	require.True(t, unknown.CacheTelemetryGrace)
	require.True(t, unknown.MigrationBlocked)

	matureSamples := make([]OpenAIAccountHealthSample, policy.Sticky.SampleWindow)
	for index := range matureSamples {
		matureSamples[index] = OpenAIAccountHealthSample{
			ObservedAtUnixMilli: now.Add(time.Duration(index) * time.Millisecond).UnixMilli(),
			Success:             true,
			TTFTMS:              &ttft,
		}
	}
	matureUnknown := newService(OpenAIStickyMigrationState{
		Revision:         1,
		BindingRevision:  1,
		CurrentAccountID: account.ID,
	}, matureSamples).assessOpenAIStickyHealth(context.Background(), req, &account, policy)
	require.True(t, matureUnknown.Assessment.Unhealthy)
	require.False(t, matureUnknown.CacheTelemetryKnown)
	require.False(t, matureUnknown.CacheTelemetryGrace)
	require.False(t, matureUnknown.MigrationBlocked)

	oldSample := OpenAIAccountHealthSample{
		ObservedAtUnixMilli: now.Add(-time.Duration(policy.Sticky.SampleMaxAgeSeconds+1) * time.Second).UnixMilli(),
		Success:             true,
		TTFTMS:              &ttft,
	}
	staleRawWindow := append([]OpenAIAccountHealthSample{oldSample}, samples...)
	staleUnknown := newService(OpenAIStickyMigrationState{
		Revision:         1,
		BindingRevision:  1,
		CurrentAccountID: account.ID,
	}, staleRawWindow).assessOpenAIStickyHealth(context.Background(), req, &account, policy)
	require.True(t, staleUnknown.Assessment.Unhealthy)
	require.False(t, staleUnknown.CacheTelemetryKnown)
	require.False(t, staleUnknown.CacheTelemetryGrace)
	require.False(t, staleUnknown.MigrationBlocked)

	rawFullWindow := make([]OpenAIAccountHealthSample, 0, policy.Sticky.SampleWindow)
	for index := 0; index < policy.Sticky.SampleWindow-policy.Sticky.MinSamples; index++ {
		rawFullWindow = append(rawFullWindow, OpenAIAccountHealthSample{
			ObservedAtUnixMilli: now.Add(-time.Duration(policy.Sticky.SampleMaxAgeSeconds+index+1) * time.Second).UnixMilli(),
			Success:             true,
			TTFTMS:              &ttft,
		})
	}
	rawFullWindow = append(rawFullWindow, samples...)
	rawFullUnknown := newService(OpenAIStickyMigrationState{
		Revision:         1,
		BindingRevision:  1,
		CurrentAccountID: account.ID,
	}, rawFullWindow).assessOpenAIStickyHealth(context.Background(), req, &account, policy)
	require.True(t, rawFullUnknown.Assessment.Unhealthy)
	require.Equal(t, policy.Sticky.SampleWindow, rawFullUnknown.Assessment.RawValidSampleCount)
	require.False(t, rawFullUnknown.CacheTelemetryGrace)
	require.False(t, rawFullUnknown.MigrationBlocked)

	firstActiveRequest := newService(OpenAIStickyMigrationState{}, matureSamples).
		assessOpenAIStickyHealth(context.Background(), req, &account, policy)
	require.True(t, firstActiveRequest.Assessment.Unhealthy)
	require.False(t, firstActiveRequest.CacheTelemetryKnown)
	require.True(t, firstActiveRequest.CacheTelemetryGrace)
	require.True(t, firstActiveRequest.MigrationBlocked)

	knownCold := newService(OpenAIStickyMigrationState{
		Revision:                 1,
		BindingRevision:          1,
		CurrentAccountID:         account.ID,
		LastInputTokens:          4_096,
		LastCachedTokens:         0,
		CacheObservedAtUnixMilli: now.UnixMilli(),
	}, samples).assessOpenAIStickyHealth(context.Background(), req, &account, policy)
	require.True(t, knownCold.Assessment.Unhealthy)
	require.True(t, knownCold.CacheTelemetryKnown)
	require.False(t, knownCold.HotSession)
	require.False(t, knownCold.CacheTelemetryGrace)
	require.False(t, knownCold.MigrationBlocked)
}
