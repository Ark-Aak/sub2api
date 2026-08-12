package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openAIStableBackupEdgeRoutingCache struct {
	*openAIStableBackupClaimStoreStub
	sourceAccountID int64
}

func (c *openAIStableBackupEdgeRoutingCache) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	return c.sourceAccountID, nil
}

func (c *openAIStableBackupEdgeRoutingCache) GetOpenAIAccountHealthCircuit(
	_ context.Context,
	accountID int64,
	cohort string,
) (OpenAIAccountHealthCircuitState, error) {
	if accountID == c.sourceAccountID {
		return OpenAIAccountHealthCircuitState{
			AccountID:              accountID,
			Cohort:                 cohort,
			Phase:                  OpenAIAccountHealthCircuitOpen,
			OpenCount:              1,
			TrippedRevision:        1,
			CooldownUntilUnixMilli: time.Now().Add(time.Hour).UnixMilli(),
		}, nil
	}
	return OpenAIAccountHealthCircuitState{
		AccountID: accountID,
		Cohort:    cohort,
		Phase:     OpenAIAccountHealthCircuitClosed,
	}, nil
}

func (c *openAIStableBackupEdgeRoutingCache) TripOpenAIAccountHealthCircuit(
	_ context.Context,
	accountID int64,
	cohort string,
	_ int64,
	_, _, _ time.Duration,
) (OpenAIAccountHealthCircuitState, error) {
	return c.GetOpenAIAccountHealthCircuit(context.Background(), accountID, cohort)
}

func (c *openAIStableBackupEdgeRoutingCache) TryAcquireOpenAIAccountHealthProbe(
	_ context.Context,
	accountID int64,
	cohort, _ string,
	_, _ time.Duration,
) (OpenAIAccountHealthCircuitState, bool, error) {
	state, err := c.GetOpenAIAccountHealthCircuit(context.Background(), accountID, cohort)
	return state, false, err
}

func (c *openAIStableBackupEdgeRoutingCache) CompleteOpenAIAccountHealthProbe(
	_ context.Context,
	_ OpenAIAccountHealthProbe,
	_ bool,
	_, _, _ time.Duration,
) (OpenAIAccountHealthCircuitState, bool, error) {
	return OpenAIAccountHealthCircuitState{}, false, nil
}

func (c *openAIStableBackupEdgeRoutingCache) CancelOpenAIAccountHealthProbe(
	_ context.Context,
	_ OpenAIAccountHealthProbe,
	_ time.Duration,
) (bool, error) {
	return false, nil
}

func openAIStableBackupEdgeTestContext() context.Context {
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	policy.Sticky.AvailabilityFallback = false
	return withOpenAIAdmissionPolicy(context.Background(), policy)
}

func TestOpenAIStableBackupReplanTemporaryExcludedWinnerDoesNotReplaceClaim(t *testing.T) {
	source := openAIStableBackupTestAccount(41501)
	winner := openAIStableBackupTestAccount(41502)
	alternative := openAIStableBackupTestAccount(41503)
	claimStore := newOpenAIStableBackupClaimStoreStub()
	claimStore.claimResult = OpenAIStickyPreferredBackupClaim{WinnerID: winner.ID, StateRevision: 21}
	cache := &openAIStableBackupEdgeRoutingCache{
		openAIStableBackupClaimStoreStub: claimStore,
		sourceAccountID:                  source.ID,
	}
	leaseCache := &openAIStableBackupLeaseCache{
		schedulerTestConcurrencyCache: schedulerTestConcurrencyCache{loadMap: map[int64]*AccountLoadInfo{
			winner.ID:      {AccountID: winner.ID, CurrentConcurrency: winner.Concurrency},
			alternative.ID: {AccountID: alternative.ID},
		}},
		acquireResults: map[int64]bool{winner.ID: false, alternative.ID: true},
	}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{
			*source,
			*winner,
			*alternative,
		}},
		cache:              cache,
		cfg:                &config.Config{},
		rateLimitService:   newOpenAIAdvancedSchedulerRateLimitService("true"),
		concurrencyService: NewConcurrencyService(leaseCache),
	}
	ctx := openAIStableBackupEdgeTestContext()

	selection, _, err := svc.selectAccountWithScheduler(
		ctx,
		nil,
		"",
		"stable-backup-replan-excluded-winner",
		"",
		nil,
		OpenAIUpstreamTransportAny,
		"",
		"",
		false,
		PlatformOpenAI,
		false,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, winner.ID, selection.Account.ID)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, winner.ID, selection.WaitPlan.AccountID)
	require.NotNil(t, selection.Admission)
	require.Equal(t, []int64{alternative.ID}, claimStore.claimCalls)
	require.Empty(t, claimStore.replaceCalls)

	replanned, _, err := svc.ReplanOpenAIAccountSelection(
		ctx,
		selection.Admission,
		map[int64]struct{}{winner.ID: {}},
	)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, replanned)
	require.Equal(t, []int64{alternative.ID, alternative.ID}, claimStore.claimCalls)
	require.Empty(t, claimStore.replaceCalls)
}

func TestOpenAIStableBackupWinnerRemainsAuthoritativeAcrossSubscriptionAndRegularPools(t *testing.T) {
	source := openAIStableBackupTestAccount(41601)
	winner := openAIStableBackupTestAccount(41602)
	winner.Type = AccountTypeOAuth
	winner.Credentials = map[string]any{"plan_type": "plus"}
	regular := openAIStableBackupTestAccount(41603)
	claimStore := newOpenAIStableBackupClaimStoreStub()
	claimStore.claimResult = OpenAIStickyPreferredBackupClaim{WinnerID: winner.ID, StateRevision: 22}
	loadMap := map[int64]*AccountLoadInfo{
		winner.ID:  {AccountID: winner.ID},
		regular.ID: {AccountID: regular.ID},
	}
	leaseCache := &openAIStableBackupLeaseCache{
		schedulerTestConcurrencyCache: schedulerTestConcurrencyCache{loadMap: loadMap},
		acquireResults:                map[int64]bool{winner.ID: false, regular.ID: true},
	}
	scheduler := &defaultOpenAIAccountScheduler{service: &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{
			*source,
			*winner,
			*regular,
		}},
		cache:              claimStore,
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(leaseCache),
	}}
	req := OpenAIAccountScheduleRequest{
		Platform:                 PlatformOpenAI,
		SessionHash:              "stable-backup-cross-pool-winner",
		SubscriptionPriority:     true,
		PreserveStickyBinding:    true,
		MigrationSourceAccountID: source.ID,
	}
	budget := newOpenAISelectionProbeBudget()
	budget.registerMigrationCandidates([]*Account{winner, regular}, loadMap)
	subscriptionPool, regularPool := partitionOpenAIChatGPTSubscriptionAccounts([]*Account{winner, regular})
	require.Equal(t, []*Account{winner}, subscriptionPool)
	require.Equal(t, []*Account{regular}, regularPool)
	ctx := openAIStableBackupEdgeTestContext()

	subscriptionAttempt := scheduler.trySelectByLoadBalancePool(
		ctx,
		req,
		subscriptionPool,
		loadMap,
		budget,
	)
	require.NoError(t, subscriptionAttempt.err)
	require.Nil(t, subscriptionAttempt.result)
	require.True(t, budget.migration.coordinated)
	require.Equal(t, winner.ID, budget.migration.winnerID)
	require.Equal(t, []int64{winner.ID}, claimStore.claimCalls)

	regularAttempt := scheduler.trySelectByLoadBalancePool(
		ctx,
		req,
		regularPool,
		loadMap,
		budget,
	)
	require.NoError(t, regularAttempt.err)
	require.Nil(t, regularAttempt.result)
	require.Equal(t, []int64{winner.ID}, claimStore.claimCalls)
	require.Empty(t, claimStore.replaceCalls)

	selection, _, _, _, err := scheduler.finishLoadBalanceSelectionFallback(
		ctx,
		req,
		regularAttempt,
		budget,
		openAISelectionFilterStats{pool: 2},
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, winner.ID, selection.Account.ID)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, winner.ID, selection.WaitPlan.AccountID)
	require.Equal(t, []int64{winner.ID}, claimStore.claimCalls)
	require.Empty(t, claimStore.replaceCalls)
	acquiredAccountIDs := leaseCache.acquiredAccountIDs()
	require.NotEmpty(t, acquiredAccountIDs)
	require.NotContains(t, acquiredAccountIDs, regular.ID)
	for _, accountID := range acquiredAccountIDs {
		require.Equal(t, winner.ID, accountID)
	}
}

var _ GatewayCache = (*openAIStableBackupEdgeRoutingCache)(nil)
var _ OpenAIAccountHealthCircuitStore = (*openAIStableBackupEdgeRoutingCache)(nil)
