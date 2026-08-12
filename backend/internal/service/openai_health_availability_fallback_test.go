package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type schedulerHealthCircuitCache struct {
	*schedulerTestGatewayCache
}

func (c *schedulerHealthCircuitCache) GetOpenAIAccountHealthCircuit(_ context.Context, accountID int64, cohort string) (OpenAIAccountHealthCircuitState, error) {
	return OpenAIAccountHealthCircuitState{
		AccountID:              accountID,
		Cohort:                 cohort,
		Phase:                  OpenAIAccountHealthCircuitOpen,
		OpenCount:              1,
		TrippedRevision:        1,
		CooldownUntilUnixMilli: time.Now().Add(time.Hour).UnixMilli(),
	}, nil
}

func (c *schedulerHealthCircuitCache) TripOpenAIAccountHealthCircuit(_ context.Context, accountID int64, cohort string, _ int64, _, _, _ time.Duration) (OpenAIAccountHealthCircuitState, error) {
	return c.GetOpenAIAccountHealthCircuit(context.Background(), accountID, cohort)
}

func (c *schedulerHealthCircuitCache) TryAcquireOpenAIAccountHealthProbe(_ context.Context, accountID int64, cohort, _ string, _, _ time.Duration) (OpenAIAccountHealthCircuitState, bool, error) {
	state, err := c.GetOpenAIAccountHealthCircuit(context.Background(), accountID, cohort)
	return state, false, err
}

func (c *schedulerHealthCircuitCache) CompleteOpenAIAccountHealthProbe(_ context.Context, _ OpenAIAccountHealthProbe, _ bool, _, _, _ time.Duration) (OpenAIAccountHealthCircuitState, bool, error) {
	return OpenAIAccountHealthCircuitState{}, false, nil
}

func (c *schedulerHealthCircuitCache) CancelOpenAIAccountHealthProbe(_ context.Context, _ OpenAIAccountHealthProbe, _ time.Duration) (bool, error) {
	return false, nil
}

func TestOpenAIHealthAvailabilityFallbackPreventsCircuitFromZeroingPool(t *testing.T) {
	defer resetOpenAIAdvancedSchedulerSettingCacheForTest()
	groupID := int64(8801)
	account := Account{
		ID:          8802,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 0,
		GroupIDs:    []int64{groupID},
	}
	cache := &schedulerHealthCircuitCache{schedulerTestGatewayCache: &schedulerTestGatewayCache{
		sessionBindings: map[string]int64{"openai:fallback-session": account.ID},
	}}
	svc := &OpenAIGatewayService{
		accountRepo:      schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:            cache,
		cfg:              &config.Config{},
		rateLimitService: newOpenAIAdvancedSchedulerRateLimitService("true"),
	}

	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	ctx := withOpenAIAdmissionPolicy(context.Background(), policy)
	selection, decision, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "fallback-session", "gpt-test", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, account.ID, selection.Account.ID)
	require.True(t, selection.HealthAvailabilityFallback)
	require.True(t, decision.StickySessionHit)

	policy.Sticky.AvailabilityFallback = false
	ctx = withOpenAIAdmissionPolicy(context.Background(), policy)
	selection, _, err = svc.SelectAccountWithScheduler(ctx, &groupID, "", "fallback-session", "gpt-test", nil, OpenAIUpstreamTransportAny, false)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, selection)
}

var _ OpenAIAccountHealthCircuitStore = (*schedulerHealthCircuitCache)(nil)
