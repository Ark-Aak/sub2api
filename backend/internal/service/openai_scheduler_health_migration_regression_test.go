package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openAIBlockedStableWinnerCache struct {
	*openAIStableBackupClaimStoreStub
	blockedAccountID int64
}

func (c *openAIBlockedStableWinnerCache) GetOpenAIAccountHealthCircuit(
	_ context.Context,
	accountID int64,
	cohort string,
) (OpenAIAccountHealthCircuitState, error) {
	state := OpenAIAccountHealthCircuitState{
		AccountID: accountID,
		Cohort:    cohort,
		Phase:     OpenAIAccountHealthCircuitClosed,
	}
	if accountID == c.blockedAccountID {
		state.Phase = OpenAIAccountHealthCircuitOpen
		state.OpenCount = 1
		state.TrippedRevision = 1
		state.CooldownUntilUnixMilli = time.Now().Add(time.Hour).UnixMilli()
	}
	return state, nil
}

func (c *openAIBlockedStableWinnerCache) TripOpenAIAccountHealthCircuit(
	_ context.Context,
	accountID int64,
	cohort string,
	_ int64,
	_, _, _ time.Duration,
) (OpenAIAccountHealthCircuitState, error) {
	return c.GetOpenAIAccountHealthCircuit(context.Background(), accountID, cohort)
}

func (c *openAIBlockedStableWinnerCache) TryAcquireOpenAIAccountHealthProbe(
	_ context.Context,
	accountID int64,
	cohort, _ string,
	_, _ time.Duration,
) (OpenAIAccountHealthCircuitState, bool, error) {
	state, err := c.GetOpenAIAccountHealthCircuit(context.Background(), accountID, cohort)
	return state, false, err
}

func (c *openAIBlockedStableWinnerCache) CompleteOpenAIAccountHealthProbe(
	_ context.Context,
	_ OpenAIAccountHealthProbe,
	_ bool,
	_, _, _ time.Duration,
) (OpenAIAccountHealthCircuitState, bool, error) {
	return OpenAIAccountHealthCircuitState{}, false, nil
}

func (c *openAIBlockedStableWinnerCache) CancelOpenAIAccountHealthProbe(
	_ context.Context,
	_ OpenAIAccountHealthProbe,
	_ time.Duration,
) (bool, error) {
	return false, nil
}

func TestOpenAILegacyStickyEscapeExcludesSourceFromFallback(t *testing.T) {
	for _, weighted := range []bool{false, true} {
		name := "non-weighted"
		if weighted {
			name = "weighted"
		}
		t.Run(name, func(t *testing.T) {
			source := *openAIStableBackupTestAccount(42101)
			source.Priority = 100
			backup := *openAIStableBackupTestAccount(42102)
			cfg := &config.Config{}
			cfg.Gateway.OpenAIWS.LBTopK = 1
			cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
			cfg.Gateway.OpenAIScheduler.StickyEscapeEnabled = true
			cfg.Gateway.OpenAIScheduler.StickyEscapeErrorRate = 0.1
			acquiredIDs := make([]int64, 0, 1)
			svc := &OpenAIGatewayService{
				accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{source, backup}},
				cache:       &schedulerTestGatewayCache{},
				cfg:         cfg,
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{
					acquiredIDs: &acquiredIDs,
				}),
			}
			stats := newOpenAIAccountRuntimeStats()
			stats.report(source.ID, false, nil)
			scheduler := &defaultOpenAIAccountScheduler{service: svc, stats: stats}
			policy := *DefaultOpenAIAdmissionPolicySettings()
			policy.Mode = OpenAIAdmissionPolicyModeOff
			originalExcluded := map[int64]struct{}{42999: {}}

			selection, _, err := scheduler.Select(withOpenAIAdmissionPolicy(context.Background(), policy), OpenAIAccountScheduleRequest{
				Platform:          PlatformOpenAI,
				SessionHash:       "legacy-sticky-escape",
				StickyAccountID:   source.ID,
				StickyWeighted:    weighted,
				RequiredTransport: OpenAIUpstreamTransportAny,
				ExcludedIDs:       originalExcluded,
			})

			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, backup.ID, selection.Account.ID)
			require.Equal(t, []int64{backup.ID}, acquiredIDs)
			_, sourceWasAddedToCallerMap := originalExcluded[source.ID]
			require.False(t, sourceWasAddedToCallerMap, "scheduler must clone caller-owned exclusions")
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
		})
	}
}

func TestOpenAIMigrationCircuitBlockedClaimWinnerIsReplacedBeforeAcquire(t *testing.T) {
	blockedWinner := openAIStableBackupTestAccount(42201)
	replacement := openAIStableBackupTestAccount(42202)
	claimStore := newOpenAIStableBackupClaimStoreStub()
	claimStore.claimResult = OpenAIStickyPreferredBackupClaim{WinnerID: blockedWinner.ID, StateRevision: 7}
	claimStore.replaceResult = []struct {
		claim    OpenAIStickyPreferredBackupClaim
		replaced bool
		err      error
	}{
		{claim: OpenAIStickyPreferredBackupClaim{WinnerID: replacement.ID, StateRevision: 8}, replaced: true},
	}
	cache := &openAIBlockedStableWinnerCache{
		openAIStableBackupClaimStoreStub: claimStore,
		blockedAccountID:                 blockedWinner.ID,
	}
	leaseCache := &openAIStableBackupLeaseCache{acquireResults: map[int64]bool{
		blockedWinner.ID: true,
		replacement.ID:   true,
	}}
	scheduler := &defaultOpenAIAccountScheduler{service: &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{*blockedWinner, *replacement}},
		cache:              cache,
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(leaseCache),
	}}
	order := []openAIAccountCandidateScore{
		{account: replacement, loadInfo: &AccountLoadInfo{AccountID: replacement.ID}, loadKnown: true},
		{account: blockedWinner, loadInfo: &AccountLoadInfo{AccountID: blockedWinner.ID}, loadKnown: true},
	}
	budget := newOpenAISelectionProbeBudget()
	budget.registerMigrationCandidates([]*Account{blockedWinner, replacement}, map[int64]*AccountLoadInfo{
		blockedWinner.ID: order[1].loadInfo,
		replacement.ID:   order[0].loadInfo,
	})

	selection, _, err := scheduler.tryAcquireOpenAISelectionOrderWithBudget(openAIStableBackupTestContext(), OpenAIAccountScheduleRequest{
		Platform:                 PlatformOpenAI,
		SessionHash:              "blocked-stable-winner-acquire",
		PreserveStickyBinding:    true,
		MigrationSourceAccountID: 42199,
	}, order, budget)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, replacement.ID, selection.Account.ID)
	require.Equal(t, []int64{replacement.ID}, leaseCache.acquiredAccountIDs())
	require.Equal(t, []OpenAIStickyPreferredBackupClaim{{WinnerID: blockedWinner.ID, StateRevision: 7}}, claimStore.replaceCalls)
	require.Equal(t, 1, budget.migration.replacementCount)
	selection.ReleaseFunc()
}

func TestOpenAIMigrationCircuitBlockedWaitWinnerIsReplaced(t *testing.T) {
	blockedWinner := openAIStableBackupTestAccount(42301)
	replacement := openAIStableBackupTestAccount(42302)
	claimStore := newOpenAIStableBackupClaimStoreStub()
	claimStore.replaceResult = []struct {
		claim    OpenAIStickyPreferredBackupClaim
		replaced bool
		err      error
	}{
		{claim: OpenAIStickyPreferredBackupClaim{WinnerID: replacement.ID, StateRevision: 12}, replaced: true},
	}
	cache := &openAIBlockedStableWinnerCache{
		openAIStableBackupClaimStoreStub: claimStore,
		blockedAccountID:                 blockedWinner.ID,
	}
	scheduler := &defaultOpenAIAccountScheduler{service: &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*blockedWinner, *replacement}},
		cache:       cache,
		cfg:         &config.Config{},
	}}
	order := []openAIAccountCandidateScore{
		{account: blockedWinner, loadInfo: &AccountLoadInfo{AccountID: blockedWinner.ID}, loadKnown: true},
		{account: replacement, loadInfo: &AccountLoadInfo{AccountID: replacement.ID}, loadKnown: true},
	}
	budget := newOpenAISelectionProbeBudget()
	budget.registerMigrationCandidates([]*Account{blockedWinner, replacement}, map[int64]*AccountLoadInfo{
		blockedWinner.ID: order[0].loadInfo,
		replacement.ID:   order[1].loadInfo,
	})
	budget.migration = openAIMigrationBackupAttempt{
		claimAttempted: true,
		coordinated:    true,
		winnerID:       blockedWinner.ID,
		stateRevision:  11,
	}
	req := OpenAIAccountScheduleRequest{
		Platform:                 PlatformOpenAI,
		SessionHash:              "blocked-stable-winner-wait",
		PreserveStickyBinding:    true,
		MigrationSourceAccountID: 42299,
	}

	selection, _, _, _, err := scheduler.finishLoadBalanceSelectionFallback(
		openAIStableBackupTestContext(),
		req,
		openAIAccountLoadSelectionAttempt{
			selectionOrder: order,
			candidateCount: len(order),
			topK:           len(order),
		},
		budget,
		openAISelectionFilterStats{pool: len(order)},
	)

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, replacement.ID, selection.Account.ID)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, replacement.ID, selection.WaitPlan.AccountID)
	require.Equal(t, []OpenAIStickyPreferredBackupClaim{{WinnerID: blockedWinner.ID, StateRevision: 11}}, claimStore.replaceCalls)
	require.Equal(t, 1, budget.migration.replacementCount)
}

var _ OpenAIAccountHealthCircuitStore = (*openAIBlockedStableWinnerCache)(nil)
