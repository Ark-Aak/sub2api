package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openAIStableBackupClaimStoreStub struct {
	*openAIStickyColdMigrationStoreStub

	mu sync.Mutex

	claimResult   OpenAIStickyPreferredBackupClaim
	claimErr      error
	claimCalls    []int64
	replaceResult []struct {
		claim    OpenAIStickyPreferredBackupClaim
		replaced bool
		err      error
	}
	replaceCalls           []OpenAIStickyPreferredBackupClaim
	replaceSourceRevisions []int64
}

func newOpenAIStableBackupClaimStoreStub() *openAIStableBackupClaimStoreStub {
	return &openAIStableBackupClaimStoreStub{openAIStickyColdMigrationStoreStub: &openAIStickyColdMigrationStoreStub{}}
}

type openAILegacyStableBackupClaimStore struct {
	*openAIStickyColdMigrationStoreStub
	winnerID int64
	calls    []int64
}

func (s *openAILegacyStableBackupClaimStore) ClaimOpenAIStickyPreferredBackup(
	_ context.Context,
	_ int64,
	_ string,
	_ int64,
	proposedBackupAccountID int64,
	_, _ time.Duration,
) (int64, error) {
	s.calls = append(s.calls, proposedBackupAccountID)
	return s.winnerID, nil
}

func (s *openAIStableBackupClaimStoreStub) ClaimOpenAIStickyPreferredBackupState(
	_ context.Context,
	_ int64,
	_ string,
	_ int64,
	_ int64,
	proposedBackupAccountID int64,
	_, _ time.Duration,
) (OpenAIStickyPreferredBackupClaim, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claimCalls = append(s.claimCalls, proposedBackupAccountID)
	if s.claimErr != nil {
		return OpenAIStickyPreferredBackupClaim{}, s.claimErr
	}
	claim := s.claimResult
	if claim.WinnerID <= 0 {
		claim = OpenAIStickyPreferredBackupClaim{WinnerID: proposedBackupAccountID, StateRevision: 1}
	}
	return claim, nil
}

func (s *openAIStableBackupClaimStoreStub) ReplaceOpenAIStickyPreferredBackup(
	_ context.Context,
	_ int64,
	_ string,
	_ int64,
	expectedSourceBindingRevision int64,
	expectedBackupAccountID int64,
	expectedStateRevision int64,
	_ int64,
	_, _ time.Duration,
) (OpenAIStickyPreferredBackupClaim, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replaceSourceRevisions = append(s.replaceSourceRevisions, expectedSourceBindingRevision)
	s.replaceCalls = append(s.replaceCalls, OpenAIStickyPreferredBackupClaim{
		WinnerID:      expectedBackupAccountID,
		StateRevision: expectedStateRevision,
	})
	index := len(s.replaceCalls) - 1
	if index >= len(s.replaceResult) {
		return OpenAIStickyPreferredBackupClaim{}, false, ErrOpenAIStickyMigrationCorrupt
	}
	result := s.replaceResult[index]
	return result.claim, result.replaced, result.err
}

type openAIStableBackupLeaseCache struct {
	schedulerTestConcurrencyCache

	mu             sync.Mutex
	acquireResults map[int64]bool
	acquiredIDs    []int64
}

type openAISourceGenerationChangeCache struct {
	*openAIStableBackupClaimStoreStub

	mu                  sync.Mutex
	binding             StickySessionBinding
	sourceAccountID     int64
	targetAccountID     int64
	claimCalls          int
	claimRevisions      []int64
	alwaysSourceChanged bool
}

type openAILegacyStableBackupCache struct {
	*openAISourceGenerationChangeCache

	legacyMu sync.Mutex

	bindings        map[string]StickySessionBinding
	bindingErrors   map[string]error
	nextRevision    int64
	initializeRace  StickySessionBinding
	scalarReads     int
	initializeCalls []int64
	claimSources    []int64
	claimRevisions  []int64
	claimKeys       []string
	winnerID        int64
}

func (c *openAILegacyStableBackupCache) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	c.legacyMu.Lock()
	defer c.legacyMu.Unlock()
	c.scalarReads++
	return c.winnerID, nil
}

func (c *openAILegacyStableBackupCache) GetSessionBinding(_ context.Context, _ int64, sessionKey string) (StickySessionBinding, error) {
	c.legacyMu.Lock()
	defer c.legacyMu.Unlock()
	if err := c.bindingErrors[sessionKey]; err != nil {
		return StickySessionBinding{}, err
	}
	binding, found := c.bindings[sessionKey]
	if !found {
		return StickySessionBinding{}, ErrStickySessionNotFound
	}
	return binding, nil
}

func (c *openAILegacyStableBackupCache) InitializeSessionBinding(_ context.Context, _ int64, sessionKey string, accountID int64, _ time.Duration) (StickySessionBindingMutation, error) {
	c.legacyMu.Lock()
	defer c.legacyMu.Unlock()
	c.initializeCalls = append(c.initializeCalls, accountID)
	if current, found := c.bindings[sessionKey]; found {
		return StickySessionBindingMutation{Previous: current, Current: current}, nil
	}
	if c.initializeRace.Valid() {
		current := c.initializeRace
		c.initializeRace = StickySessionBinding{}
		c.bindings[sessionKey] = current
		return StickySessionBindingMutation{Previous: current, Current: current}, nil
	}
	revision := c.nextRevision
	if revision <= 0 {
		revision = 1
	}
	c.nextRevision = revision + 1
	current := StickySessionBinding{AccountID: accountID, Revision: revision}
	c.bindings[sessionKey] = current
	return StickySessionBindingMutation{Applied: true, Current: current}, nil
}

func (c *openAILegacyStableBackupCache) CompareAndRefreshSessionBinding(_ context.Context, _ int64, sessionKey string, expected StickySessionBinding, _ time.Duration) (StickySessionBindingMutation, error) {
	c.legacyMu.Lock()
	defer c.legacyMu.Unlock()
	current := c.bindings[sessionKey]
	return StickySessionBindingMutation{Applied: current == expected, Previous: current, Current: current}, nil
}

func (c *openAILegacyStableBackupCache) CompareAndSwapSessionBinding(_ context.Context, _ int64, sessionKey string, expected StickySessionBinding, accountID int64, _ time.Duration) (StickySessionBindingMutation, error) {
	c.legacyMu.Lock()
	defer c.legacyMu.Unlock()
	previous := c.bindings[sessionKey]
	if previous != expected {
		return StickySessionBindingMutation{Previous: previous, Current: previous}, nil
	}
	current := StickySessionBinding{AccountID: accountID, Revision: previous.Revision + 1}
	c.bindings[sessionKey] = current
	return StickySessionBindingMutation{Applied: true, Previous: previous, Current: current}, nil
}

func (c *openAILegacyStableBackupCache) CompareAndDeleteSessionBinding(_ context.Context, _ int64, sessionKey string, expected StickySessionBinding) (StickySessionBindingMutation, error) {
	c.legacyMu.Lock()
	defer c.legacyMu.Unlock()
	previous := c.bindings[sessionKey]
	if previous != expected {
		return StickySessionBindingMutation{Previous: previous, Current: previous}, nil
	}
	delete(c.bindings, sessionKey)
	return StickySessionBindingMutation{Applied: true, Previous: previous}, nil
}

func (c *openAILegacyStableBackupCache) ClaimOpenAIStickyPreferredBackupState(
	_ context.Context,
	_ int64,
	sessionKey string,
	sourceAccountID int64,
	expectedSourceBindingRevision int64,
	_ int64,
	_, _ time.Duration,
) (OpenAIStickyPreferredBackupClaim, error) {
	c.legacyMu.Lock()
	defer c.legacyMu.Unlock()
	c.claimKeys = append(c.claimKeys, sessionKey)
	c.claimSources = append(c.claimSources, sourceAccountID)
	c.claimRevisions = append(c.claimRevisions, expectedSourceBindingRevision)
	binding := c.bindings[sessionKey]
	if !binding.Valid() || binding.AccountID != sourceAccountID || binding.Revision != expectedSourceBindingRevision {
		return OpenAIStickyPreferredBackupClaim{}, ErrOpenAIStickyMigrationSourceChanged
	}
	return OpenAIStickyPreferredBackupClaim{WinnerID: c.winnerID, StateRevision: 1}, nil
}

func (c *openAISourceGenerationChangeCache) GetSessionBinding(context.Context, int64, string) (StickySessionBinding, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.binding, nil
}

func (c *openAISourceGenerationChangeCache) InitializeSessionBinding(_ context.Context, _ int64, _ string, accountID int64, _ time.Duration) (StickySessionBindingMutation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous := c.binding
	c.binding = StickySessionBinding{AccountID: accountID, Revision: previous.Revision + 1}
	return StickySessionBindingMutation{Applied: true, Previous: previous, Current: c.binding}, nil
}

func (c *openAISourceGenerationChangeCache) CompareAndRefreshSessionBinding(_ context.Context, _ int64, _ string, expected StickySessionBinding, _ time.Duration) (StickySessionBindingMutation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return StickySessionBindingMutation{Applied: c.binding == expected, Previous: c.binding, Current: c.binding}, nil
}

func (c *openAISourceGenerationChangeCache) CompareAndSwapSessionBinding(_ context.Context, _ int64, _ string, expected StickySessionBinding, accountID int64, _ time.Duration) (StickySessionBindingMutation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous := c.binding
	if previous != expected {
		return StickySessionBindingMutation{Previous: previous, Current: previous}, nil
	}
	c.binding = StickySessionBinding{AccountID: accountID, Revision: previous.Revision + 1}
	return StickySessionBindingMutation{Applied: true, Previous: previous, Current: c.binding}, nil
}

func (c *openAISourceGenerationChangeCache) CompareAndDeleteSessionBinding(_ context.Context, _ int64, _ string, expected StickySessionBinding) (StickySessionBindingMutation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous := c.binding
	if previous != expected {
		return StickySessionBindingMutation{Previous: previous, Current: previous}, nil
	}
	c.binding = StickySessionBinding{}
	return StickySessionBindingMutation{Applied: true, Previous: previous}, nil
}

func (c *openAISourceGenerationChangeCache) ClaimOpenAIStickyPreferredBackupState(
	_ context.Context,
	_ int64,
	_ string,
	_ int64,
	expectedSourceBindingRevision int64,
	_ int64,
	_, _ time.Duration,
) (OpenAIStickyPreferredBackupClaim, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.claimCalls++
	c.claimRevisions = append(c.claimRevisions, expectedSourceBindingRevision)
	if c.alwaysSourceChanged {
		c.binding.Revision++
		return OpenAIStickyPreferredBackupClaim{}, ErrOpenAIStickyMigrationSourceChanged
	}
	if c.claimCalls == 1 {
		c.binding = StickySessionBinding{AccountID: c.targetAccountID, Revision: c.binding.Revision + 1}
		return OpenAIStickyPreferredBackupClaim{}, ErrOpenAIStickyMigrationSourceChanged
	}
	return OpenAIStickyPreferredBackupClaim{WinnerID: c.targetAccountID, StateRevision: 2}, nil
}

func (c *openAISourceGenerationChangeCache) GetOpenAIAccountHealthCircuit(_ context.Context, accountID int64, cohort string) (OpenAIAccountHealthCircuitState, error) {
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
	return OpenAIAccountHealthCircuitState{AccountID: accountID, Cohort: cohort, Phase: OpenAIAccountHealthCircuitClosed}, nil
}

func (c *openAISourceGenerationChangeCache) TripOpenAIAccountHealthCircuit(_ context.Context, accountID int64, cohort string, _ int64, _, _, _ time.Duration) (OpenAIAccountHealthCircuitState, error) {
	return c.GetOpenAIAccountHealthCircuit(context.Background(), accountID, cohort)
}

func (c *openAISourceGenerationChangeCache) TryAcquireOpenAIAccountHealthProbe(_ context.Context, accountID int64, cohort, _ string, _, _ time.Duration) (OpenAIAccountHealthCircuitState, bool, error) {
	state, err := c.GetOpenAIAccountHealthCircuit(context.Background(), accountID, cohort)
	return state, false, err
}

func (c *openAISourceGenerationChangeCache) CompleteOpenAIAccountHealthProbe(_ context.Context, _ OpenAIAccountHealthProbe, _ bool, _, _, _ time.Duration) (OpenAIAccountHealthCircuitState, bool, error) {
	return OpenAIAccountHealthCircuitState{}, false, nil
}

func (c *openAISourceGenerationChangeCache) CancelOpenAIAccountHealthProbe(_ context.Context, _ OpenAIAccountHealthProbe, _ time.Duration) (bool, error) {
	return false, nil
}

func (c *openAIStableBackupLeaseCache) TryAcquireUpstreamAccountSlotLease(
	_ context.Context,
	accountID int64,
	_ int,
	ownerToken string,
) (UpstreamAccountSlotLease, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acquiredIDs = append(c.acquiredIDs, accountID)
	acquired := true
	if value, ok := c.acquireResults[accountID]; ok {
		acquired = value
	}
	if !acquired {
		return UpstreamAccountSlotLease{}, false, nil
	}
	return UpstreamAccountSlotLease{AccountID: accountID, OwnerToken: ownerToken}, true, nil
}

func (c *openAIStableBackupLeaseCache) RenewUpstreamAccountSlotLease(context.Context, UpstreamAccountSlotLease) (bool, error) {
	return true, nil
}

func (c *openAIStableBackupLeaseCache) ReleaseUpstreamAccountSlotLease(context.Context, UpstreamAccountSlotLease) (bool, error) {
	return true, nil
}

func (c *openAIStableBackupLeaseCache) acquiredAccountIDs() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int64(nil), c.acquiredIDs...)
}

func openAIStableBackupTestContext() context.Context {
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	return withOpenAIAdmissionPolicy(context.Background(), policy)
}

func openAIStableBackupTestAccount(accountID int64) *Account {
	return &Account{
		ID:          accountID,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
	}
}

func TestOpenAIMigrationImmediateRedirectsBeforeSlotAcquire(t *testing.T) {
	ctx := openAIStableBackupTestContext()
	winner := openAIStableBackupTestAccount(41001)
	proposed := openAIStableBackupTestAccount(41002)
	claimStore := newOpenAIStableBackupClaimStoreStub()
	claimStore.claimResult = OpenAIStickyPreferredBackupClaim{WinnerID: winner.ID, StateRevision: 7}
	leaseCache := &openAIStableBackupLeaseCache{acquireResults: map[int64]bool{winner.ID: true, proposed.ID: true}}
	svc := &OpenAIGatewayService{
		cache:              claimStore,
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(leaseCache),
	}
	scheduler := &defaultOpenAIAccountScheduler{service: svc}
	budget := newOpenAISelectionProbeBudget()
	order := []openAIAccountCandidateScore{
		{account: proposed, loadInfo: &AccountLoadInfo{AccountID: proposed.ID}, loadKnown: true},
		{account: winner, loadInfo: &AccountLoadInfo{AccountID: winner.ID}, loadKnown: true},
	}
	budget.registerMigrationCandidates([]*Account{winner, proposed}, map[int64]*AccountLoadInfo{
		winner.ID:   order[1].loadInfo,
		proposed.ID: order[0].loadInfo,
	})

	selection, _, err := scheduler.tryAcquireOpenAISelectionOrderWithBudget(ctx, OpenAIAccountScheduleRequest{
		Platform:                 PlatformOpenAI,
		SessionHash:              "stable-redirect",
		PreserveStickyBinding:    true,
		MigrationSourceAccountID: 40999,
	}, order, budget)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, winner.ID, selection.Account.ID)
	require.Equal(t, []int64{winner.ID}, leaseCache.acquiredAccountIDs())
	require.Equal(t, []int64{proposed.ID}, claimStore.claimCalls)
	selection.ReleaseFunc()
}

func TestOpenAIMigrationSkipsKnownFullCandidateBeforeInitialClaim(t *testing.T) {
	ctx := openAIStableBackupTestContext()
	full := openAIStableBackupTestAccount(41101)
	available := openAIStableBackupTestAccount(41102)
	claimStore := newOpenAIStableBackupClaimStoreStub()
	leaseCache := &openAIStableBackupLeaseCache{acquireResults: map[int64]bool{available.ID: true}}
	svc := &OpenAIGatewayService{
		cache:              claimStore,
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(leaseCache),
	}
	scheduler := &defaultOpenAIAccountScheduler{service: svc}
	budget := newOpenAISelectionProbeBudget()
	order := []openAIAccountCandidateScore{
		{account: full, loadInfo: &AccountLoadInfo{AccountID: full.ID, CurrentConcurrency: 1}, loadKnown: true},
		{account: available, loadInfo: &AccountLoadInfo{AccountID: available.ID}, loadKnown: true},
	}
	budget.registerMigrationCandidates([]*Account{full, available}, map[int64]*AccountLoadInfo{
		full.ID:      order[0].loadInfo,
		available.ID: order[1].loadInfo,
	})

	selection, _, err := scheduler.tryAcquireOpenAISelectionOrderWithBudget(ctx, OpenAIAccountScheduleRequest{
		Platform:                 PlatformOpenAI,
		SessionHash:              "skip-full-before-claim",
		PreserveStickyBinding:    true,
		MigrationSourceAccountID: 41099,
	}, order, budget)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, available.ID, selection.Account.ID)
	require.Equal(t, []int64{available.ID}, leaseCache.acquiredAccountIDs())
	require.Equal(t, []int64{available.ID}, claimStore.claimCalls)
	selection.ReleaseFunc()
}

func TestOpenAIMigrationCoordinatedFullWinnerReturnsSameWaitPlan(t *testing.T) {
	ctx := openAIStableBackupTestContext()
	winner := openAIStableBackupTestAccount(41201)
	proposed := openAIStableBackupTestAccount(41202)
	claimStore := newOpenAIStableBackupClaimStoreStub()
	claimStore.claimResult = OpenAIStickyPreferredBackupClaim{WinnerID: winner.ID, StateRevision: 9}
	leaseCache := &openAIStableBackupLeaseCache{acquireResults: map[int64]bool{winner.ID: true, proposed.ID: true}}
	svc := &OpenAIGatewayService{
		cache:              claimStore,
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(leaseCache),
	}
	scheduler := &defaultOpenAIAccountScheduler{service: svc}
	budget := newOpenAISelectionProbeBudget()
	order := []openAIAccountCandidateScore{
		{account: proposed, loadInfo: &AccountLoadInfo{AccountID: proposed.ID}, loadKnown: true},
		{account: winner, loadInfo: &AccountLoadInfo{AccountID: winner.ID, CurrentConcurrency: 1}, loadKnown: true},
	}
	budget.registerMigrationCandidates([]*Account{winner, proposed}, map[int64]*AccountLoadInfo{
		winner.ID:   order[1].loadInfo,
		proposed.ID: order[0].loadInfo,
	})
	req := OpenAIAccountScheduleRequest{
		Platform:                 PlatformOpenAI,
		SessionHash:              "full-stable-winner",
		PreserveStickyBinding:    true,
		MigrationSourceAccountID: 41199,
	}

	selection, compactBlocked, err := scheduler.tryAcquireOpenAISelectionOrderWithBudget(ctx, req, order, budget)
	require.NoError(t, err)
	require.Nil(t, selection)
	require.False(t, compactBlocked)
	require.Empty(t, leaseCache.acquiredAccountIDs())

	selection, _, _, _, err = scheduler.finishLoadBalanceSelectionFallback(ctx, req, openAIAccountLoadSelectionAttempt{
		selectionOrder: order,
		candidateCount: len(order),
		topK:           len(order),
	}, budget, openAISelectionFilterStats{pool: len(order)})
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, winner.ID, selection.Account.ID)
	require.NotNil(t, selection.WaitPlan)
	require.Equal(t, winner.ID, selection.WaitPlan.AccountID)
	require.Empty(t, claimStore.replaceCalls)
}

func TestOpenAIMigrationReplacementRetriesRevisionOnlyCASOnce(t *testing.T) {
	ctx := openAIStableBackupTestContext()
	claimStore := newOpenAIStableBackupClaimStoreStub()
	claimStore.replaceResult = []struct {
		claim    OpenAIStickyPreferredBackupClaim
		replaced bool
		err      error
	}{
		{claim: OpenAIStickyPreferredBackupClaim{WinnerID: 41301, StateRevision: 12}},
		{claim: OpenAIStickyPreferredBackupClaim{WinnerID: 41302, StateRevision: 13}, replaced: true},
	}
	scheduler := &defaultOpenAIAccountScheduler{service: &OpenAIGatewayService{cache: claimStore}}
	budget := newOpenAISelectionProbeBudget()
	budget.migration = openAIMigrationBackupAttempt{
		claimAttempted:    true,
		coordinated:       true,
		winnerID:          41301,
		stateRevision:     11,
		replacementNeeded: true,
	}

	claim, err := scheduler.coordinateOpenAIMigrationBackup(ctx, OpenAIAccountScheduleRequest{
		SessionHash:                    "revision-race",
		MigrationSourceAccountID:       41299,
		MigrationSourceBindingRevision: 5,
	}, 41302, budget)
	require.NoError(t, err)
	require.Equal(t, OpenAIStickyPreferredBackupClaim{WinnerID: 41302, StateRevision: 13}, claim)
	require.Equal(t, []OpenAIStickyPreferredBackupClaim{
		{WinnerID: 41301, StateRevision: 11},
		{WinnerID: 41301, StateRevision: 12},
	}, claimStore.replaceCalls)
	require.Equal(t, []int64{5, 5}, claimStore.replaceSourceRevisions)
	require.Equal(t, 1, budget.migration.replacementCount)
	require.False(t, budget.migration.replacementNeeded)
}

func TestOpenAIMigrationHardInvalidWinnerCanOnlyBeReplacedOnce(t *testing.T) {
	ctx := openAIStableBackupTestContext()
	claimStore := newOpenAIStableBackupClaimStoreStub()
	claimStore.replaceResult = []struct {
		claim    OpenAIStickyPreferredBackupClaim
		replaced bool
		err      error
	}{
		{claim: OpenAIStickyPreferredBackupClaim{WinnerID: 41312, StateRevision: 12}, replaced: true},
	}
	scheduler := &defaultOpenAIAccountScheduler{service: &OpenAIGatewayService{cache: claimStore}}
	budget := newOpenAISelectionProbeBudget()
	budget.migration = openAIMigrationBackupAttempt{
		claimAttempted: true,
		coordinated:    true,
		winnerID:       41311,
		stateRevision:  11,
	}
	require.True(t, markOpenAIMigrationWinnerHardInvalid(budget))

	claim, err := scheduler.coordinateOpenAIMigrationBackup(ctx, OpenAIAccountScheduleRequest{
		SessionHash:                    "hard-invalid-once",
		MigrationSourceAccountID:       41310,
		MigrationSourceBindingRevision: 5,
	}, 41312, budget)
	require.NoError(t, err)
	require.Equal(t, OpenAIStickyPreferredBackupClaim{WinnerID: 41312, StateRevision: 12}, claim)
	require.False(t, markOpenAIMigrationWinnerHardInvalid(budget))

	claim, err = scheduler.coordinateOpenAIMigrationBackup(ctx, OpenAIAccountScheduleRequest{
		SessionHash:                    "hard-invalid-once",
		MigrationSourceAccountID:       41310,
		MigrationSourceBindingRevision: 5,
	}, 41313, budget)
	require.NoError(t, err)
	require.Equal(t, OpenAIStickyPreferredBackupClaim{WinnerID: 41312, StateRevision: 12}, claim)
	require.Len(t, claimStore.replaceCalls, 1)
	require.Equal(t, 1, budget.migration.replacementCount)
}

func TestOpenAIMigrationSourceGenerationRetryRefreshesDeferredStickyIntent(t *testing.T) {
	const sourceID int64 = 41401
	const targetID int64 = 41402
	source := *openAIStableBackupTestAccount(sourceID)
	target := *openAIStableBackupTestAccount(targetID)
	source.Concurrency = 0
	target.Concurrency = 0
	claimStore := newOpenAIStableBackupClaimStoreStub()
	cache := &openAISourceGenerationChangeCache{
		openAIStableBackupClaimStoreStub: claimStore,
		binding:                          StickySessionBinding{AccountID: sourceID, Revision: 1},
		sourceAccountID:                  sourceID,
		targetAccountID:                  targetID,
	}
	svc := &OpenAIGatewayService{
		accountRepo:      schedulerTestOpenAIAccountRepo{accounts: []Account{source, target}},
		cache:            cache,
		cfg:              &config.Config{},
		rateLimitService: newOpenAIAdvancedSchedulerRateLimitService("true", "true"),
	}

	selection, _, err := svc.selectAccountWithScheduler(
		openAIStableBackupTestContext(),
		nil,
		"",
		"source-generation-retry",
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
	require.Equal(t, targetID, selection.Account.ID)
	require.NotNil(t, selection.StickyIntent)
	require.Equal(t, OpenAIStickyBindingRefresh, selection.StickyIntent.Kind)
	require.Equal(t, StickySessionBinding{AccountID: targetID, Revision: 2}, selection.StickyIntent.Expected)
	require.Equal(t, 1, cache.claimCalls)
	require.Equal(t, []int64{1}, cache.claimRevisions)
}

func TestOpenAIMigrationSourceGenerationChangeReselectsOnlyOnceGlobally(t *testing.T) {
	const sourceID int64 = 41405
	const targetID int64 = 41406
	source := *openAIStableBackupTestAccount(sourceID)
	target := *openAIStableBackupTestAccount(targetID)
	source.Concurrency = 0
	target.Concurrency = 0
	cache := &openAISourceGenerationChangeCache{
		openAIStableBackupClaimStoreStub: newOpenAIStableBackupClaimStoreStub(),
		binding:                          StickySessionBinding{AccountID: sourceID, Revision: 1},
		sourceAccountID:                  sourceID,
		targetAccountID:                  targetID,
		alwaysSourceChanged:              true,
	}
	svc := &OpenAIGatewayService{
		accountRepo:      schedulerTestOpenAIAccountRepo{accounts: []Account{source, target}},
		cache:            cache,
		cfg:              &config.Config{},
		rateLimitService: newOpenAIAdvancedSchedulerRateLimitService("true", "true"),
	}

	selection, _, err := svc.selectAccountWithScheduler(
		openAIStableBackupTestContext(),
		nil,
		"",
		"source-generation-global-once",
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
	require.ErrorIs(t, err, ErrOpenAIStickyMigrationSourceChanged)
	require.Nil(t, selection)
	require.Equal(t, 2, cache.claimCalls)
	require.Equal(t, []int64{1, 2}, cache.claimRevisions)
}

func TestOpenAIMigrationLegacyHashPromotionUsesOneAuthoritativeBindingSnapshot(t *testing.T) {
	const sourceID int64 = 41411
	const winnerID int64 = 41412
	const promotedRevision int64 = 71
	source := *openAIStableBackupTestAccount(sourceID)
	winner := *openAIStableBackupTestAccount(winnerID)
	source.Concurrency = 0
	winner.Concurrency = 0
	cache := &openAILegacyStableBackupCache{
		openAISourceGenerationChangeCache: &openAISourceGenerationChangeCache{
			openAIStableBackupClaimStoreStub: newOpenAIStableBackupClaimStoreStub(),
			sourceAccountID:                  sourceID,
			targetAccountID:                  winnerID,
		},
		bindings: map[string]StickySessionBinding{
			"openai:legacy-hash": {AccountID: sourceID, Revision: 70},
		},
		bindingErrors: make(map[string]error),
		nextRevision:  promotedRevision,
		winnerID:      winnerID,
	}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{source, winner}},
		cache:       cache,
		cfg: &config.Config{Gateway: config.GatewayConfig{OpenAIWS: config.GatewayOpenAIWSConfig{
			SessionHashReadOldFallback: true,
		}}},
		rateLimitService: newOpenAIAdvancedSchedulerRateLimitService("true", "true"),
	}
	ctx := withOpenAILegacySessionHash(openAIStableBackupTestContext(), "legacy-hash")

	selection, _, err := svc.selectAccountWithScheduler(
		ctx,
		nil,
		"",
		"current-hash",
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
	require.Equal(t, winnerID, selection.Account.ID)
	promoted := StickySessionBinding{AccountID: sourceID, Revision: promotedRevision}
	require.Equal(t, promoted, cache.bindings["openai:current-hash"])
	require.Equal(t, []int64{sourceID}, cache.initializeCalls)
	require.Equal(t, []string{"openai:current-hash"}, cache.claimKeys)
	require.Equal(t, []int64{sourceID}, cache.claimSources)
	require.Equal(t, []int64{promotedRevision}, cache.claimRevisions)
	require.Zero(t, cache.scalarReads, "active routing must not re-read an account separately from its revision snapshot")
	require.NotNil(t, selection.StickyIntent)
	require.Equal(t, OpenAIStickyBindingMigrate, selection.StickyIntent.Kind)
	require.Equal(t, promoted, selection.StickyIntent.Expected)
	selection.ReleaseFunc()
}

func TestOpenAIMigrationLegacyHashPromotionAcceptsConcurrentCurrentKeyWinner(t *testing.T) {
	const legacySourceID int64 = 41431
	const currentSourceID int64 = 41432
	const winnerID int64 = 41433
	currentSource := *openAIStableBackupTestAccount(currentSourceID)
	winner := *openAIStableBackupTestAccount(winnerID)
	currentSource.Concurrency = 0
	winner.Concurrency = 0
	concurrentBinding := StickySessionBinding{AccountID: currentSourceID, Revision: 81}
	cache := &openAILegacyStableBackupCache{
		openAISourceGenerationChangeCache: &openAISourceGenerationChangeCache{
			openAIStableBackupClaimStoreStub: newOpenAIStableBackupClaimStoreStub(),
			sourceAccountID:                  currentSourceID,
			targetAccountID:                  winnerID,
		},
		bindings: map[string]StickySessionBinding{
			"openai:legacy-hash": {AccountID: legacySourceID, Revision: 80},
		},
		bindingErrors:  make(map[string]error),
		initializeRace: concurrentBinding,
		winnerID:       winnerID,
	}
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{currentSource, winner}},
		cache:       cache,
		cfg: &config.Config{Gateway: config.GatewayConfig{OpenAIWS: config.GatewayOpenAIWSConfig{
			SessionHashReadOldFallback: true,
		}}},
		rateLimitService: newOpenAIAdvancedSchedulerRateLimitService("true", "true"),
	}
	ctx := withOpenAILegacySessionHash(openAIStableBackupTestContext(), "legacy-hash")

	selection, _, err := svc.selectAccountWithScheduler(
		ctx,
		nil,
		"",
		"current-hash-race",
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
	require.Equal(t, winnerID, selection.Account.ID)
	require.Equal(t, concurrentBinding, cache.bindings["openai:current-hash-race"])
	require.Equal(t, []int64{legacySourceID}, cache.initializeCalls)
	require.Equal(t, []int64{currentSourceID}, cache.claimSources)
	require.Equal(t, []int64{concurrentBinding.Revision}, cache.claimRevisions)
	require.Zero(t, cache.scalarReads)
	require.NotNil(t, selection.StickyIntent)
	require.Equal(t, concurrentBinding, selection.StickyIntent.Expected)
	selection.ReleaseFunc()
}

func TestOpenAIMigrationBindingSnapshotFailsClosedWithoutValidRevision(t *testing.T) {
	const sourceID int64 = 41421
	tests := []struct {
		name       string
		bindingKey string
		binding    StickySessionBinding
		bindingErr error
	}{
		{
			name:       "current binding missing revision",
			bindingKey: "openai:current-hash",
			binding:    StickySessionBinding{AccountID: sourceID},
		},
		{
			name:       "legacy binding missing revision",
			bindingKey: "openai:legacy-hash",
			binding:    StickySessionBinding{AccountID: sourceID},
		},
		{
			name:       "legacy binding corrupt",
			bindingKey: "openai:legacy-hash",
			bindingErr: ErrStickySessionBindingCorrupt,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bindings := make(map[string]StickySessionBinding)
			if tt.binding.AccountID > 0 {
				bindings[tt.bindingKey] = tt.binding
			}
			bindingErrors := make(map[string]error)
			if tt.bindingErr != nil {
				bindingErrors[tt.bindingKey] = tt.bindingErr
			}
			cache := &openAILegacyStableBackupCache{
				openAISourceGenerationChangeCache: &openAISourceGenerationChangeCache{
					openAIStableBackupClaimStoreStub: newOpenAIStableBackupClaimStoreStub(),
					sourceAccountID:                  sourceID,
				},
				bindings:      bindings,
				bindingErrors: bindingErrors,
				winnerID:      sourceID + 1,
			}
			svc := &OpenAIGatewayService{
				cache: cache,
				cfg: &config.Config{Gateway: config.GatewayConfig{OpenAIWS: config.GatewayOpenAIWSConfig{
					SessionHashReadOldFallback: true,
				}}},
			}
			ctx := withOpenAILegacySessionHash(openAIStableBackupTestContext(), "legacy-hash")

			selection, _, err := svc.selectAccountWithScheduler(
				ctx,
				nil,
				"",
				"current-hash",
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
			require.ErrorIs(t, err, ErrStickySessionBindingCorrupt)
			require.Nil(t, selection)
			require.Zero(t, cache.scalarReads)
			require.Empty(t, cache.initializeCalls)
			require.Empty(t, cache.claimRevisions)
		})
	}
}

func TestOpenAIMigrationLegacyClaimStoreRemainsCompatible(t *testing.T) {
	store := &openAILegacyStableBackupClaimStore{
		openAIStickyColdMigrationStoreStub: &openAIStickyColdMigrationStoreStub{},
		winnerID:                           41452,
	}
	svc := &OpenAIGatewayService{cache: store, cfg: &config.Config{}}

	claim, err := svc.claimOpenAIStickyPreferredBackup(openAIStableBackupTestContext(), OpenAIAccountScheduleRequest{
		SessionHash:              "legacy-claim-store",
		MigrationSourceAccountID: 41450,
	}, 41451)
	require.NoError(t, err)
	require.Equal(t, OpenAIStickyPreferredBackupClaim{WinnerID: 41452}, claim)
	require.Equal(t, []int64{41451}, store.calls)
}

func TestOpenAIMigrationRevisionedClaimRejectsMissingSourceGeneration(t *testing.T) {
	cache := &openAISourceGenerationChangeCache{
		openAIStableBackupClaimStoreStub: newOpenAIStableBackupClaimStoreStub(),
		binding:                          StickySessionBinding{AccountID: 41501, Revision: 1},
		sourceAccountID:                  41501,
		targetAccountID:                  41502,
	}
	svc := &OpenAIGatewayService{cache: cache, cfg: &config.Config{}}

	_, err := svc.claimOpenAIStickyPreferredBackup(openAIStableBackupTestContext(), OpenAIAccountScheduleRequest{
		SessionHash:              "missing-source-generation",
		MigrationSourceAccountID: 41501,
	}, 41502)
	require.ErrorIs(t, err, ErrOpenAIStickyMigrationSourceChanged)
	require.Zero(t, cache.claimCalls)
}

var _ OpenAIStickyMigrationClaimStore = (*openAIStableBackupClaimStoreStub)(nil)
var _ OpenAIStickyMigrationStore = (*openAILegacyStableBackupClaimStore)(nil)
var _ UpstreamAccountSlotLeaseCache = (*openAIStableBackupLeaseCache)(nil)
var _ StickySessionBindingCache = (*openAISourceGenerationChangeCache)(nil)
var _ OpenAIAccountHealthCircuitStore = (*openAISourceGenerationChangeCache)(nil)
var _ GatewayCache = (*openAILegacyStableBackupCache)(nil)
var _ StickySessionBindingCache = (*openAILegacyStableBackupCache)(nil)
var _ OpenAIStickyMigrationClaimStore = (*openAILegacyStableBackupCache)(nil)
var _ OpenAIAccountHealthCircuitStore = (*openAILegacyStableBackupCache)(nil)
