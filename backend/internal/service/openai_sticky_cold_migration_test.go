package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type openAIStickyColdMigrationStoreStub struct {
	transitionCalls int
	transitionCold  int
	transitionRev   int64
	consumeCalls    int
	consumeResult   bool
}

type openAIStickyAtomicCommitStoreStub struct {
	commit   OpenAIStickyBindingAtomicCommit
	mutation StickySessionBindingMutation
}

func TestOpenAIStickyMutationDeferredNilContextIsFalse(t *testing.T) {
	require.False(t, openAIStickyMutationDeferred(nil))
}

func (s *openAIStickyAtomicCommitStoreStub) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	return 0, ErrStickySessionNotFound
}

func (s *openAIStickyAtomicCommitStoreStub) SetSessionAccountID(context.Context, int64, string, int64, time.Duration) error {
	return nil
}

func (s *openAIStickyAtomicCommitStoreStub) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (s *openAIStickyAtomicCommitStoreStub) DeleteSessionAccountID(context.Context, int64, string) error {
	return nil
}

func (s *openAIStickyAtomicCommitStoreStub) GetSessionBinding(context.Context, int64, string) (StickySessionBinding, error) {
	return StickySessionBinding{}, ErrStickySessionNotFound
}

func (s *openAIStickyAtomicCommitStoreStub) InitializeSessionBinding(context.Context, int64, string, int64, time.Duration) (StickySessionBindingMutation, error) {
	return StickySessionBindingMutation{}, nil
}

func (s *openAIStickyAtomicCommitStoreStub) CompareAndRefreshSessionBinding(context.Context, int64, string, StickySessionBinding, time.Duration) (StickySessionBindingMutation, error) {
	return StickySessionBindingMutation{}, nil
}

func (s *openAIStickyAtomicCommitStoreStub) CompareAndSwapSessionBinding(context.Context, int64, string, StickySessionBinding, int64, time.Duration) (StickySessionBindingMutation, error) {
	return StickySessionBindingMutation{}, nil
}

func (s *openAIStickyAtomicCommitStoreStub) CompareAndDeleteSessionBinding(context.Context, int64, string, StickySessionBinding) (StickySessionBindingMutation, error) {
	return StickySessionBindingMutation{}, nil
}

func (s *openAIStickyAtomicCommitStoreStub) CommitOpenAIStickyBindingAtomic(_ context.Context, commit OpenAIStickyBindingAtomicCommit) (StickySessionBindingMutation, error) {
	s.commit = commit
	return s.mutation, nil
}

func (s *openAIStickyColdMigrationStoreStub) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	return 0, ErrStickySessionNotFound
}

func (s *openAIStickyColdMigrationStoreStub) SetSessionAccountID(context.Context, int64, string, int64, time.Duration) error {
	return nil
}

func (s *openAIStickyColdMigrationStoreStub) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (s *openAIStickyColdMigrationStoreStub) DeleteSessionAccountID(context.Context, int64, string) error {
	return nil
}

func (s *openAIStickyColdMigrationStoreStub) GetOpenAIStickyMigrationState(context.Context, int64, string) (OpenAIStickyMigrationState, error) {
	return OpenAIStickyMigrationState{}, ErrOpenAIStickyMigrationNotFound
}

func (s *openAIStickyColdMigrationStoreStub) RecordOpenAIStickyBindingTransition(
	_ context.Context,
	_ int64,
	_ string,
	_, _, bindingRevision int64,
	_ string,
	coldMigrationSamplesToSkip int,
	_, _, _, _, _ time.Duration,
) (OpenAIStickyMigrationState, error) {
	s.transitionCalls++
	s.transitionCold = coldMigrationSamplesToSkip
	s.transitionRev = bindingRevision
	return OpenAIStickyMigrationState{}, nil
}

func (s *openAIStickyColdMigrationStoreStub) ConsumeOpenAIStickyColdMigrationSample(
	context.Context,
	int64,
	string,
	int64,
	int64,
	string,
	time.Duration,
) (bool, error) {
	s.consumeCalls++
	return s.consumeResult, nil
}

func (s *openAIStickyColdMigrationStoreStub) RecordOpenAIStickyCacheUsage(context.Context, int64, string, int64, int64, string, int64, int64, time.Duration) (OpenAIStickyMigrationState, error) {
	return OpenAIStickyMigrationState{}, nil
}

func (s *openAIStickyColdMigrationStoreStub) ClaimOpenAIStickyPreferredBackup(context.Context, int64, string, int64, int64, time.Duration, time.Duration) (int64, error) {
	return 0, nil
}

func TestRecordOpenAIStickyBindingTransitionInitializesColdBudgetOnlyForAppliedMigration(t *testing.T) {
	store := &openAIStickyColdMigrationStoreStub{}
	svc := &OpenAIGatewayService{cache: store}
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	policy.CacheProtection.Enabled = true
	policy.CacheProtection.ColdMigrationSamplesToSkip = 3
	intent := &OpenAIStickyBindingIntent{
		Kind:        OpenAIStickyBindingMigrate,
		GroupID:     4,
		SessionHash: "session",
		HealthCohort: "openai:responses:gpt-test",
		Expected:    StickySessionBinding{AccountID: 10, Revision: 1},
		TargetID:    20,
	}

	err := svc.recordOpenAIStickyBindingTransition(context.Background(), intent, StickySessionBindingMutation{
		Applied:  false,
		Previous: intent.Expected,
		Current:  StickySessionBinding{AccountID: 20, Revision: 2},
	}, policy)
	require.NoError(t, err)
	require.Zero(t, store.transitionCalls)

	err = svc.recordOpenAIStickyBindingTransition(context.Background(), intent, StickySessionBindingMutation{
		Applied:  true,
		Previous: intent.Expected,
		Current:  StickySessionBinding{AccountID: 20, Revision: 2},
	}, policy)
	require.NoError(t, err)
	require.Equal(t, 1, store.transitionCalls)
	require.Equal(t, 3, store.transitionCold)
	require.Equal(t, int64(2), store.transitionRev)

	policy.CacheProtection.Enabled = false
	disabledIntent := &OpenAIStickyBindingIntent{
		Kind:        OpenAIStickyBindingMigrate,
		GroupID:     4,
		SessionHash: "session",
		HealthCohort: "openai:responses:gpt-test",
		Expected:    StickySessionBinding{AccountID: 20, Revision: 2},
		TargetID:    30,
	}
	err = svc.recordOpenAIStickyBindingTransition(context.Background(), disabledIntent, StickySessionBindingMutation{
		Applied:  true,
		Previous: disabledIntent.Expected,
		Current:  StickySessionBinding{AccountID: 30, Revision: 3},
	}, policy)
	require.NoError(t, err)
	require.Equal(t, 2, store.transitionCalls)
	require.Zero(t, store.transitionCold)
}

func TestConsumeOpenAIStickyColdMigrationSampleHonorsPolicyGuards(t *testing.T) {
	store := &openAIStickyColdMigrationStoreStub{consumeResult: true}
	svc := &OpenAIGatewayService{cache: store}
	selection := &AccountSelectionResult{
		Account: &Account{ID: 20},
		Admission: &OpenAIAdmissionRequirements{
			GroupID:     4,
			HasGroupID:  true,
			SessionHash: "session",
		},
	}
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	policy.CacheProtection.Enabled = false

	consumed, err := svc.ConsumeOpenAIStickyColdMigrationSample(context.Background(), selection, 2, policy)
	require.NoError(t, err)
	require.False(t, consumed)
	require.Zero(t, store.consumeCalls)

	policy.CacheProtection.Enabled = true
	policy.CacheProtection.ColdMigrationSamplesToSkip = 0
	consumed, err = svc.ConsumeOpenAIStickyColdMigrationSample(context.Background(), selection, 2, policy)
	require.NoError(t, err)
	require.False(t, consumed)
	require.Zero(t, store.consumeCalls)

	policy.CacheProtection.ColdMigrationSamplesToSkip = 1
	consumed, err = svc.ConsumeOpenAIStickyColdMigrationSample(context.Background(), selection, 2, policy)
	require.NoError(t, err)
	require.True(t, consumed)
	require.Equal(t, 1, store.consumeCalls)
}

func TestCommitOpenAIStickyBindingIntentPassesOldHashToAtomicStore(t *testing.T) {
	expected := StickySessionBinding{AccountID: 10, Revision: 100}
	store := &openAIStickyAtomicCommitStoreStub{mutation: StickySessionBindingMutation{
		Applied:  true,
		Previous: expected,
		Current:  StickySessionBinding{AccountID: 20, Revision: 101},
	}}
	svc := &OpenAIGatewayService{cache: store}
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = OpenAIAdmissionPolicyModeActive
	ctx := withOpenAIAdmissionPolicy(context.Background(), policy)
	intent := &OpenAIStickyBindingIntent{
		Kind:              OpenAIStickyBindingMigrate,
		GroupID:           4,
		SessionHash:       "new-hash",
		LegacySessionHash: "old-hash",
		HealthCohort:      "openai:responses:gpt-test",
		Expected:          expected,
		TargetID:          20,
	}

	mutation, err := svc.CommitOpenAIStickyBindingIntent(ctx, intent)
	require.NoError(t, err)
	require.Equal(t, store.mutation, mutation)
	require.Equal(t, "openai:new-hash", store.commit.SessionCacheKey)
	require.Equal(t, "openai:old-hash", store.commit.LegacySessionCacheKey)
	require.Equal(t, policy.CacheProtection.ColdMigrationSamplesToSkip, store.commit.ColdMigrationSamplesToSkip)
}

func TestOpenAIMigrationCandidateRoutingOnlyChangesActiveMode(t *testing.T) {
	first := &Account{ID: 1}
	second := &Account{ID: 2}
	order := []openAIAccountCandidateScore{
		{account: first, backupHealthSamples: 1, migrationCostOverflow: true},
		{account: second, backupHealthSamples: 1, backupKnownHealthy: true},
	}
	req := OpenAIAccountScheduleRequest{MigrationSourceAccountID: 99}
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Migration.MinimumBackupHealthSamples = 1

	for _, mode := range []string{OpenAIAdmissionPolicyModeOff, OpenAIAdmissionPolicyModeShadow} {
		policy.Mode = mode
		got := prioritizeOpenAIMigrationCandidates(order, req, policy)
		require.Equal(t, []int64{1, 2}, []int64{got[0].account.ID, got[1].account.ID})
		require.False(t, openAIMigrationRoutingActive(req, policy))
	}

	policy.Mode = OpenAIAdmissionPolicyModeActive
	got := prioritizeOpenAIMigrationCandidates(order, req, policy)
	require.Equal(t, []int64{2, 1}, []int64{got[0].account.ID, got[1].account.ID})
	require.True(t, openAIMigrationRoutingActive(req, policy))
}

func TestOpenAIMigrationCandidateRoutingExpandsPastTopKOnlyInActiveMode(t *testing.T) {
	scheduler := &defaultOpenAIAccountScheduler{}
	first := &Account{ID: 1}
	second := &Account{ID: 2}
	candidates := []openAIAccountCandidateScore{
		{account: first, score: 10, backupHealthSamples: 1, migrationCostOverflow: true},
		{account: second, score: 1, backupHealthSamples: 1, backupKnownHealthy: true},
	}
	req := OpenAIAccountScheduleRequest{MigrationSourceAccountID: 99}
	policy := *DefaultOpenAIAdmissionPolicySettings()
	policy.Migration.MinimumBackupHealthSamples = 1

	for _, mode := range []string{OpenAIAdmissionPolicyModeOff, OpenAIAdmissionPolicyModeShadow} {
		policy.Mode = mode
		plan := openAIAccountLoadPlan{
			candidates:              candidates,
			topK:                    1,
			includeOverflowFallback: openAIMigrationRoutingActive(req, policy),
		}
		got := prioritizeOpenAIMigrationCandidates(scheduler.buildOpenAISelectionOrder(req, plan), req, policy)
		require.Equal(t, []int64{1}, []int64{got[0].account.ID})
	}

	policy.Mode = OpenAIAdmissionPolicyModeActive
	plan := openAIAccountLoadPlan{
		candidates:              candidates,
		topK:                    1,
		includeOverflowFallback: openAIMigrationRoutingActive(req, policy),
	}
	got := prioritizeOpenAIMigrationCandidates(scheduler.buildOpenAISelectionOrder(req, plan), req, policy)
	require.Equal(t, []int64{2, 1}, []int64{got[0].account.ID, got[1].account.ID})
}

var _ GatewayCache = (*openAIStickyColdMigrationStoreStub)(nil)
var _ OpenAIStickyMigrationStore = (*openAIStickyColdMigrationStoreStub)(nil)
var _ GatewayCache = (*openAIStickyAtomicCommitStoreStub)(nil)
var _ StickySessionBindingCache = (*openAIStickyAtomicCommitStoreStub)(nil)
var _ OpenAIStickyBindingAtomicCommitStore = (*openAIStickyAtomicCommitStoreStub)(nil)
