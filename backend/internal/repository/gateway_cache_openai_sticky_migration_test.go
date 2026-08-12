package repository

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

const openAIStickyMigrationTestCohort = "openai:responses:gpt-test"

func TestOpenAIStickyPreferredBackupClaimHasOneStableWinner(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	_, err := cache.InitializeSessionBinding(ctx, 3, "stable", 10, time.Hour)
	require.NoError(t, err)
	const contenders = 16
	start := make(chan struct{})
	winners := make(chan int64, contenders)
	var wait sync.WaitGroup
	for index := int64(1); index <= contenders; index++ {
		candidate := 100 + index
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			winner, claimErr := cache.ClaimOpenAIStickyPreferredBackup(ctx, 3, "stable", 10, candidate, time.Minute, time.Hour)
			require.NoError(t, claimErr)
			winners <- winner
		}()
	}
	close(start)
	wait.Wait()
	close(winners)
	var expected int64
	for winner := range winners {
		if expected == 0 {
			expected = winner
		}
		require.Equal(t, expected, winner)
	}
	require.Greater(t, expected, int64(100))
}

func TestOpenAIStickyPreferredBackupClaimReportsChangedSourceGeneration(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 31, "source-changed", 10, time.Hour)
	require.NoError(t, err)
	swapped, err := cache.CompareAndSwapSessionBinding(ctx, 31, "source-changed", created.Current, 11, time.Hour)
	require.NoError(t, err)
	require.True(t, swapped.Applied)

	_, err = cache.ClaimOpenAIStickyPreferredBackupState(ctx, 31, "source-changed", 10, created.Current.Revision, 20, time.Minute, time.Hour)
	require.ErrorIs(t, err, service.ErrOpenAIStickyMigrationSourceChanged)
}

func TestOpenAIStickyPreferredBackupReplaceReturnsFreshCASRevision(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 32, "replace-revision", 10, time.Hour)
	require.NoError(t, err)
	claim, err := cache.ClaimOpenAIStickyPreferredBackupState(ctx, 32, "replace-revision", 10, created.Current.Revision, 20, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, int64(20), claim.WinnerID)

	_, err = cache.RecordOpenAIStickyBindingTransition(ctx, 32, "replace-revision", 0, 10, created.Current.Revision, openAIStickyMigrationTestCohort, 0, time.Minute, 0, 0, 0, time.Hour)
	require.NoError(t, err)
	usageState, err := cache.RecordOpenAIStickyCacheUsage(ctx, 32, "replace-revision", 10, created.Current.Revision, openAIStickyMigrationTestCohort, 100, 50, time.Hour)
	require.NoError(t, err)
	require.Greater(t, usageState.Revision, claim.StateRevision)

	current, replaced, err := cache.ReplaceOpenAIStickyPreferredBackup(
		ctx, 32, "replace-revision", 10, created.Current.Revision, claim.WinnerID, claim.StateRevision, 30, time.Minute, time.Hour,
	)
	require.NoError(t, err)
	require.False(t, replaced)
	require.Equal(t, claim.WinnerID, current.WinnerID)
	require.Equal(t, usageState.Revision, current.StateRevision)

	updated, replaced, err := cache.ReplaceOpenAIStickyPreferredBackup(
		ctx, 32, "replace-revision", 10, created.Current.Revision, current.WinnerID, current.StateRevision, 30, time.Minute, time.Hour,
	)
	require.NoError(t, err)
	require.True(t, replaced)
	require.Equal(t, int64(30), updated.WinnerID)
	require.Greater(t, updated.StateRevision, current.StateRevision)
}

func TestOpenAIStickyPreferredBackupClaimRejectsABASourceGeneration(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 33, "source-aba", 10, time.Hour)
	require.NoError(t, err)
	claim, err := cache.ClaimOpenAIStickyPreferredBackupState(ctx, 33, "source-aba", 10, created.Current.Revision, 20, time.Minute, time.Hour)
	require.NoError(t, err)

	moved, err := cache.CompareAndSwapSessionBinding(ctx, 33, "source-aba", created.Current, 11, time.Hour)
	require.NoError(t, err)
	require.True(t, moved.Applied)
	returned, err := cache.CompareAndSwapSessionBinding(ctx, 33, "source-aba", moved.Current, 10, time.Hour)
	require.NoError(t, err)
	require.True(t, returned.Applied)
	require.Greater(t, returned.Current.Revision, created.Current.Revision)

	_, err = cache.ClaimOpenAIStickyPreferredBackupState(ctx, 33, "source-aba", 10, created.Current.Revision, 30, time.Minute, time.Hour)
	require.ErrorIs(t, err, service.ErrOpenAIStickyMigrationSourceChanged)
	_, _, err = cache.ReplaceOpenAIStickyPreferredBackup(
		ctx, 33, "source-aba", 10, created.Current.Revision, claim.WinnerID, claim.StateRevision, 30, time.Minute, time.Hour,
	)
	require.ErrorIs(t, err, service.ErrOpenAIStickyMigrationSourceChanged)

	refreshed, err := cache.ClaimOpenAIStickyPreferredBackupState(ctx, 33, "source-aba", 10, returned.Current.Revision, 30, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, int64(30), refreshed.WinnerID)
}

func TestOpenAIStickyBindingAtomicCommitUpdatesMigrationAndOldHashAlias(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 8, "openai:new-hash", 10, time.Hour)
	require.NoError(t, err)
	oldHashCreated, err := cache.InitializeSessionBinding(ctx, 8, "openai:old-hash", 99, time.Hour)
	require.NoError(t, err)
	oldHashRevisionFloor := oldHashCreated.Current.Revision + 100
	require.NoError(t, client.HSet(ctx, buildSessionV2Key(8, "openai:old-hash"), "revision", oldHashRevisionFloor).Err())
	require.NoError(t, client.Del(ctx, buildSessionGenerationKey(8, "openai:old-hash")).Err())
	require.NoError(t, client.Set(ctx, buildSessionKey(8, "openai:new-hash"), 77, time.Hour).Err())
	commit := service.OpenAIStickyBindingAtomicCommit{
		Kind:                       service.OpenAIStickyBindingMigrate,
		GroupID:                    8,
		SessionCacheKey:            "openai:new-hash",
		LegacySessionCacheKey:      "openai:old-hash",
		Expected:                   created.Current,
		TargetID:                   20,
		BindingTTL:                 time.Hour,
		LegacyBindingTTL:           10 * time.Minute,
		ColdMigrationSamplesToSkip: 2,
		MinimumResidence:           time.Minute,
		MigrationCooldown:          2 * time.Minute,
		StableBackupTTL:            3 * time.Minute,
		MigrationStateTTL:          time.Hour,
		CacheTelemetryPending:      time.Minute,
		HealthCohort:               openAIStickyMigrationTestCohort,
	}

	mutation, err := cache.CommitOpenAIStickyBindingAtomic(ctx, commit)
	require.NoError(t, err)
	require.True(t, mutation.Applied)
	require.Equal(t, created.Current.Revision+1, mutation.Current.Revision)

	state, err := cache.GetOpenAIStickyMigrationState(ctx, 8, "openai:new-hash")
	require.NoError(t, err)
	require.Equal(t, mutation.Current.Revision, state.BindingRevision)
	require.Equal(t, int64(10), state.PreviousAccountID)
	require.Equal(t, int64(20), state.CurrentAccountID)
	require.Equal(t, int64(2), state.ColdMigrationSamplesRemaining)
	primaryScalar, err := client.Get(ctx, buildSessionKey(8, "openai:new-hash")).Int64()
	require.NoError(t, err)
	require.Equal(t, int64(20), primaryScalar)

	oldHashBinding, err := cache.GetSessionBinding(ctx, 8, "openai:old-hash")
	require.NoError(t, err)
	require.Equal(t, mutation.Current.AccountID, oldHashBinding.AccountID)
	require.Greater(t, oldHashBinding.Revision, oldHashRevisionFloor)
	oldHashScalar, err := client.Get(ctx, buildSessionKey(8, "openai:old-hash")).Int64()
	require.NoError(t, err)
	require.Equal(t, int64(20), oldHashScalar)

	loser, err := cache.CommitOpenAIStickyBindingAtomic(ctx, commit)
	require.NoError(t, err)
	require.False(t, loser.Applied)
	require.Equal(t, mutation.Current, loser.Current)
	oldHashAfterLoser, err := cache.GetSessionBinding(ctx, 8, "openai:old-hash")
	require.NoError(t, err)
	require.Equal(t, oldHashBinding, oldHashAfterLoser)
	stateAfterLoser, err := cache.GetOpenAIStickyMigrationState(ctx, 8, "openai:new-hash")
	require.NoError(t, err)
	require.Equal(t, int64(2), stateAfterLoser.ColdMigrationSamplesRemaining)
}

func TestOpenAIStickyAtomicRefreshUpgradesLegacyMigrationStateInPlace(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 18, "legacy-migration-state", 10, time.Hour)
	require.NoError(t, err)
	const migratedAt int64 = 1_800_000_000_000
	const residenceUntil int64 = migratedAt + 60_000
	const cooldownUntil int64 = migratedAt + 120_000
	const preferredUntil int64 = migratedAt + 180_000
	migrationKey := openAIStickyMigrationKey(18, "legacy-migration-state")
	require.NoError(t, client.HSet(ctx, migrationKey,
		"revision", 7,
		"binding_revision", 0,
		"current_account_id", 10,
		"previous_account_id", 9,
		"preferred_source_account_id", 9,
		"preferred_backup_account_id", 10,
		"migrated_at_ms", migratedAt,
		"residence_until_ms", residenceUntil,
		"migration_cooldown_until_ms", cooldownUntil,
		"preferred_backup_until_ms", preferredUntil,
		"last_input_tokens", 2_000,
		"last_cached_tokens", 1_000,
		"cache_observed_at_ms", migratedAt+1_000,
		"cold_migration_samples_remaining", 2,
	).Err())
	require.NoError(t, client.PExpire(ctx, migrationKey, time.Hour).Err())

	mutation, err := cache.CommitOpenAIStickyBindingAtomic(ctx, service.OpenAIStickyBindingAtomicCommit{
		Kind:              service.OpenAIStickyBindingRefresh,
		GroupID:           18,
		SessionCacheKey:   "legacy-migration-state",
		Expected:          created.Current,
		TargetID:          10,
		BindingTTL:        time.Hour,
		MigrationStateTTL: time.Hour,
		MinimumResidence:  time.Minute,
		MigrationCooldown: 2 * time.Minute,
		StableBackupTTL:   3 * time.Minute,
		CacheTelemetryPending: time.Minute,
		HealthCohort: openAIStickyMigrationTestCohort,
	})
	require.NoError(t, err)
	require.True(t, mutation.Applied)

	state, err := cache.GetOpenAIStickyMigrationState(ctx, 18, "legacy-migration-state")
	require.NoError(t, err)
	require.Equal(t, created.Current.Revision, state.BindingRevision)
	require.Equal(t, int64(9), state.PreviousAccountID)
	require.Equal(t, residenceUntil, state.ResidenceUntilUnixMilli)
	require.Equal(t, cooldownUntil, state.MigrationCooldownUntilMilli)
	require.Equal(t, preferredUntil, state.PreferredBackupUntilMilli)
	require.Equal(t, int64(2), state.ColdMigrationSamplesRemaining)
}

func TestOpenAIStickyMigrationStateCannotResurrectAcrossBindingTTLGeneration(t *testing.T) {
	cache, client, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	first, err := cache.InitializeSessionBinding(ctx, 9, "ttl-generation", 10, time.Second)
	require.NoError(t, err)
	_, err = cache.ClaimOpenAIStickyPreferredBackup(ctx, 9, "ttl-generation", 10, 20, time.Minute, time.Hour)
	require.NoError(t, err)

	server.FastForward(12 * time.Second)
	second, err := cache.InitializeSessionBinding(ctx, 9, "ttl-generation", 10, time.Hour)
	require.NoError(t, err)
	require.Greater(t, second.Current.Revision, first.Current.Revision)

	_, err = cache.GetOpenAIStickyMigrationState(ctx, 9, "ttl-generation")
	require.True(t, errors.Is(err, service.ErrOpenAIStickyMigrationNotFound))
	exists, err := client.Exists(ctx, openAIStickyMigrationKey(9, "ttl-generation")).Result()
	require.NoError(t, err)
	require.Zero(t, exists)
}

func TestOpenAIStickyMigrationTracksResidenceCooldownAndCache(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	created, err := cache.InitializeSessionBinding(ctx, 4, "state", 10, time.Hour)
	require.NoError(t, err)
	swapped, err := cache.CompareAndSwapSessionBinding(ctx, 4, "state", created.Current, 20, time.Hour)
	require.NoError(t, err)
	require.True(t, swapped.Applied)

	state, err := cache.RecordOpenAIStickyBindingTransition(ctx, 4, "state", 10, 20, swapped.Current.Revision, openAIStickyMigrationTestCohort, 2, time.Minute, 5*time.Minute, 10*time.Minute, 30*time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, swapped.Current.Revision, state.BindingRevision)
	require.Equal(t, int64(10), state.PreviousAccountID)
	require.Equal(t, int64(20), state.CurrentAccountID)
	require.Equal(t, int64(20), state.PreferredBackupAccountID)
	require.Equal(t, int64(2), state.ColdMigrationSamplesRemaining)
	require.Greater(t, state.ResidenceUntilUnixMilli, state.MigratedAtUnixMilli)
	require.Greater(t, state.MigrationCooldownUntilMilli, state.ResidenceUntilUnixMilli)

	state, err = cache.RecordOpenAIStickyCacheUsage(ctx, 4, "state", 20, swapped.Current.Revision, openAIStickyMigrationTestCohort, 10_000, 4_000, time.Hour)
	require.NoError(t, err)
	require.Equal(t, int64(10_000), state.LastInputTokens)
	require.Equal(t, int64(4_000), state.LastCachedTokens)
	require.Equal(t, 0.4, state.CacheHitRate())

	stale, err := cache.RecordOpenAIStickyCacheUsage(ctx, 4, "state", 10, swapped.Current.Revision, openAIStickyMigrationTestCohort, 20_000, 20_000, time.Hour)
	require.NoError(t, err)
	require.Equal(t, int64(20), stale.CurrentAccountID)
	require.Equal(t, int64(10_000), stale.LastInputTokens)
}

func TestOpenAIStickyCacheUsageRejectsStaleSameAccountGeneration(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	first, err := cache.InitializeSessionBinding(ctx, 40, "usage-aba", 10, time.Hour)
	require.NoError(t, err)
	_, err = cache.RecordOpenAIStickyBindingTransition(ctx, 40, "usage-aba", 0, 10, first.Current.Revision, openAIStickyMigrationTestCohort, 0, time.Minute, 0, 0, 0, time.Hour)
	require.NoError(t, err)
	initial, err := cache.RecordOpenAIStickyCacheUsage(ctx, 40, "usage-aba", 10, first.Current.Revision, openAIStickyMigrationTestCohort, 1_000, 500, time.Hour)
	require.NoError(t, err)
	require.Equal(t, first.Current.Revision, initial.BindingRevision)

	toTwenty, err := cache.CompareAndSwapSessionBinding(ctx, 40, "usage-aba", first.Current, 20, time.Hour)
	require.NoError(t, err)
	require.True(t, toTwenty.Applied)
	backToTen, err := cache.CompareAndSwapSessionBinding(ctx, 40, "usage-aba", toTwenty.Current, 10, time.Hour)
	require.NoError(t, err)
	require.True(t, backToTen.Applied)
	require.Greater(t, backToTen.Current.Revision, first.Current.Revision)

	_, err = cache.RecordOpenAIStickyBindingTransition(ctx, 40, "usage-aba", 20, 10, backToTen.Current.Revision, openAIStickyMigrationTestCohort, 0, time.Minute, 0, 0, 0, time.Hour)
	require.NoError(t, err)
	current, err := cache.RecordOpenAIStickyCacheUsage(ctx, 40, "usage-aba", 10, backToTen.Current.Revision, openAIStickyMigrationTestCohort, 2_000, 1_500, time.Hour)
	require.NoError(t, err)
	require.Equal(t, backToTen.Current.Revision, current.BindingRevision)

	stale, err := cache.RecordOpenAIStickyCacheUsage(ctx, 40, "usage-aba", 10, first.Current.Revision, openAIStickyMigrationTestCohort, 9_000, 9_000, time.Hour)
	require.NoError(t, err)
	require.Equal(t, backToTen.Current.Revision, stale.BindingRevision)
	require.Equal(t, int64(2_000), stale.LastInputTokens)
	require.Equal(t, int64(1_500), stale.LastCachedTokens)
}

func TestOpenAIStickyColdMigrationSamplesAreConsumedExactlyOnceAcrossContenders(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 5, "cold-race", 10, time.Hour)
	require.NoError(t, err)
	swapped, err := cache.CompareAndSwapSessionBinding(ctx, 5, "cold-race", created.Current, 20, time.Hour)
	require.NoError(t, err)
	require.True(t, swapped.Applied)
	_, err = cache.RecordOpenAIStickyBindingTransition(ctx, 5, "cold-race", 10, 20, swapped.Current.Revision, openAIStickyMigrationTestCohort, 5, time.Minute, time.Minute, time.Minute, time.Minute, time.Hour)
	require.NoError(t, err)

	const contenders = 32
	start := make(chan struct{})
	results := make(chan bool, contenders)
	errs := make(chan error, contenders)
	var wait sync.WaitGroup
	for range contenders {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			consumed, consumeErr := cache.ConsumeOpenAIStickyColdMigrationSample(ctx, 5, "cold-race", 20, swapped.Current.Revision, openAIStickyMigrationTestCohort, time.Hour)
			results <- consumed
			errs <- consumeErr
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	close(errs)

	for consumeErr := range errs {
		require.NoError(t, consumeErr)
	}
	consumedCount := 0
	for consumed := range results {
		if consumed {
			consumedCount++
		}
	}
	require.Equal(t, 5, consumedCount)
	state, err := cache.GetOpenAIStickyMigrationState(ctx, 5, "cold-race")
	require.NoError(t, err)
	require.Zero(t, state.ColdMigrationSamplesRemaining)
}

func TestOpenAIStickyColdMigrationRejectsOldTargetAndGeneration(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 6, "cold-generation", 10, time.Hour)
	require.NoError(t, err)
	toTwenty, err := cache.CompareAndSwapSessionBinding(ctx, 6, "cold-generation", created.Current, 20, time.Hour)
	require.NoError(t, err)
	_, err = cache.RecordOpenAIStickyBindingTransition(ctx, 6, "cold-generation", 10, 20, toTwenty.Current.Revision, openAIStickyMigrationTestCohort, 2, time.Minute, time.Minute, time.Minute, time.Minute, time.Hour)
	require.NoError(t, err)

	toThirty, err := cache.CompareAndSwapSessionBinding(ctx, 6, "cold-generation", toTwenty.Current, 30, time.Hour)
	require.NoError(t, err)
	_, err = cache.RecordOpenAIStickyBindingTransition(ctx, 6, "cold-generation", 20, 30, toThirty.Current.Revision, openAIStickyMigrationTestCohort, 1, time.Minute, time.Minute, time.Minute, time.Minute, time.Hour)
	require.NoError(t, err)
	staleTarget, err := cache.ConsumeOpenAIStickyColdMigrationSample(ctx, 6, "cold-generation", 20, toTwenty.Current.Revision, openAIStickyMigrationTestCohort, time.Hour)
	require.NoError(t, err)
	require.False(t, staleTarget)

	// A delayed transition from the previous binding generation cannot roll the
	// migration state back after the authoritative sticky binding has advanced.
	_, err = cache.RecordOpenAIStickyBindingTransition(ctx, 6, "cold-generation", 10, 20, toTwenty.Current.Revision, openAIStickyMigrationTestCohort, 2, time.Minute, time.Minute, time.Minute, time.Minute, time.Hour)
	require.NoError(t, err)
	state, err := cache.GetOpenAIStickyMigrationState(ctx, 6, "cold-generation")
	require.NoError(t, err)
	require.Equal(t, int64(30), state.CurrentAccountID)
	require.Equal(t, toThirty.Current.Revision, state.BindingRevision)

	backToTwenty, err := cache.CompareAndSwapSessionBinding(ctx, 6, "cold-generation", toThirty.Current, 20, time.Hour)
	require.NoError(t, err)
	_, err = cache.RecordOpenAIStickyBindingTransition(ctx, 6, "cold-generation", 30, 20, backToTwenty.Current.Revision, openAIStickyMigrationTestCohort, 1, time.Minute, time.Minute, time.Minute, time.Minute, time.Hour)
	require.NoError(t, err)
	staleGeneration, err := cache.ConsumeOpenAIStickyColdMigrationSample(ctx, 6, "cold-generation", 20, toTwenty.Current.Revision, openAIStickyMigrationTestCohort, time.Hour)
	require.NoError(t, err)
	require.False(t, staleGeneration)
	currentGeneration, err := cache.ConsumeOpenAIStickyColdMigrationSample(ctx, 6, "cold-generation", 20, backToTwenty.Current.Revision, openAIStickyMigrationTestCohort, time.Hour)
	require.NoError(t, err)
	require.True(t, currentGeneration)
}

func TestOpenAIStickyColdMigrationZeroBudgetNeverSkips(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 7, "cold-zero", 10, time.Hour)
	require.NoError(t, err)
	swapped, err := cache.CompareAndSwapSessionBinding(ctx, 7, "cold-zero", created.Current, 20, time.Hour)
	require.NoError(t, err)
	state, err := cache.RecordOpenAIStickyBindingTransition(ctx, 7, "cold-zero", 10, 20, swapped.Current.Revision, openAIStickyMigrationTestCohort, 0, time.Minute, time.Minute, time.Minute, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Zero(t, state.ColdMigrationSamplesRemaining)
	consumed, err := cache.ConsumeOpenAIStickyColdMigrationSample(ctx, 7, "cold-zero", 20, swapped.Current.Revision, openAIStickyMigrationTestCohort, time.Hour)
	require.NoError(t, err)
	require.False(t, consumed)
}
