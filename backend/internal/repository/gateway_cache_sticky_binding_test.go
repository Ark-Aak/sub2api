package repository

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newStickySessionBindingTestCache(t *testing.T) (*gatewayCache, *redis.Client, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	return &gatewayCache{rdb: client}, client, server
}

func advanceMiniRedisClock(server *miniredis.Miniredis, now *time.Time, duration time.Duration) {
	server.FastForward(duration)
	*now = now.Add(duration)
	server.SetTime(*now)
}

func TestStickySessionBindingInitializeHasOneWinner(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	const contenders = 24
	start := make(chan struct{})
	results := make(chan service.StickySessionBindingMutation, contenders)
	errs := make(chan error, contenders)
	var wait sync.WaitGroup
	for i := 1; i <= contenders; i++ {
		accountID := int64(i)
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			mutation, err := cache.InitializeSessionBinding(ctx, 1, "initial-race", accountID, time.Minute)
			results <- mutation
			errs <- err
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}
	winners := 0
	var selected service.StickySessionBinding
	for result := range results {
		if result.Applied {
			winners++
			selected = result.Current
		}
	}
	require.Equal(t, 1, winners)
	require.Greater(t, selected.Revision, int64(0))
	stored, err := cache.GetSessionBinding(ctx, 1, "initial-race")
	require.NoError(t, err)
	require.Equal(t, selected, stored)
}

func TestStickySessionBindingImportsLegacyAndPreservesTTL(t *testing.T) {
	cache, client, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	legacyKey := buildSessionKey(2, "legacy")
	require.NoError(t, client.Set(ctx, legacyKey, 42, 10*time.Second).Err())
	server.FastForward(2 * time.Second)

	binding, err := cache.GetSessionBinding(ctx, 2, "legacy")
	require.NoError(t, err)
	require.Equal(t, int64(42), binding.AccountID)
	require.Greater(t, binding.Revision, int64(0))

	pttl, err := client.PTTL(ctx, buildSessionV2Key(2, "legacy")).Result()
	require.NoError(t, err)
	require.GreaterOrEqual(t, pttl, 7*time.Second)
	require.LessOrEqual(t, pttl, 8*time.Second)
}

func TestStickySessionBindingLegacyImportGenerationCoversLongBindingTTL(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	const groupID int64 = 52
	const sessionHash = "legacy-long-generation"
	require.NoError(t, client.Set(ctx, buildSessionKey(groupID, sessionHash), 42, 2*time.Hour).Err())

	_, err := cache.GetSessionBinding(ctx, groupID, sessionHash)
	require.NoError(t, err)
	bindingTTL, err := client.PTTL(ctx, buildSessionV2Key(groupID, sessionHash)).Result()
	require.NoError(t, err)
	generationTTL, err := client.PTTL(ctx, buildSessionGenerationKey(groupID, sessionHash)).Result()
	require.NoError(t, err)
	require.GreaterOrEqual(t, generationTTL, bindingTTL)
}

func TestStickySessionBindingLegacyImportPreservesPersistentGeneration(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	const groupID int64 = 53
	const sessionHash = "legacy-persistent-generation"
	require.NoError(t, client.Set(ctx, buildSessionKey(groupID, sessionHash), 42, 0).Err())

	_, err := cache.GetSessionBinding(ctx, groupID, sessionHash)
	require.NoError(t, err)
	require.Equal(t, time.Duration(-1), client.PTTL(ctx, buildSessionV2Key(groupID, sessionHash)).Val())
	require.Equal(t, time.Duration(-1), client.PTTL(ctx, buildSessionGenerationKey(groupID, sessionHash)).Val())
}

func TestStickySessionBindingInitializeDoesNotOverwriteLegacy(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	require.NoError(t, client.Set(ctx, buildSessionKey(3, "legacy-wins"), 77, time.Minute).Err())

	mutation, err := cache.InitializeSessionBinding(ctx, 3, "legacy-wins", 88, time.Minute)
	require.NoError(t, err)
	require.False(t, mutation.Applied)
	require.Equal(t, int64(77), mutation.Current.AccountID)
	require.Greater(t, mutation.Current.Revision, int64(0))
	legacy, err := client.Get(ctx, buildSessionKey(3, "legacy-wins")).Int64()
	require.NoError(t, err)
	require.Equal(t, int64(77), legacy)
}

func TestStickySessionBindingCompareRefreshRequiresRevision(t *testing.T) {
	cache, client, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 4, "refresh", 10, 2*time.Second)
	require.NoError(t, err)
	server.FastForward(time.Second)

	refreshed, err := cache.CompareAndRefreshSessionBinding(ctx, 4, "refresh", created.Current, 5*time.Second)
	require.NoError(t, err)
	require.True(t, refreshed.Applied)
	stale, err := cache.CompareAndRefreshSessionBinding(ctx, 4, "refresh", service.StickySessionBinding{AccountID: 10, Revision: created.Current.Revision + 1}, 20*time.Second)
	require.NoError(t, err)
	require.False(t, stale.Applied)

	server.FastForward(4 * time.Second)
	_, err = cache.GetSessionBinding(ctx, 4, "refresh")
	require.NoError(t, err)
	server.FastForward(2 * time.Second)
	_, err = cache.GetSessionBinding(ctx, 4, "refresh")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
	legacyExists, err := client.Exists(ctx, buildSessionKey(4, "refresh")).Result()
	require.NoError(t, err)
	require.Zero(t, legacyExists)
}

func TestStickySessionBindingCASRevisionPreventsABA(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 5, "aba", 10, time.Minute)
	require.NoError(t, err)

	toB, err := cache.CompareAndSwapSessionBinding(ctx, 5, "aba", created.Current, 20, time.Minute)
	require.NoError(t, err)
	require.True(t, toB.Applied)
	require.Equal(t, service.StickySessionBinding{AccountID: 20, Revision: created.Current.Revision + 1}, toB.Current)
	toA, err := cache.CompareAndSwapSessionBinding(ctx, 5, "aba", toB.Current, 10, time.Minute)
	require.NoError(t, err)
	require.True(t, toA.Applied)
	require.Equal(t, service.StickySessionBinding{AccountID: 10, Revision: created.Current.Revision + 2}, toA.Current)

	stale, err := cache.CompareAndSwapSessionBinding(ctx, 5, "aba", created.Current, 30, time.Minute)
	require.NoError(t, err)
	require.False(t, stale.Applied)
	require.Equal(t, toA.Current, stale.Current)
}

func TestStickySessionBindingPreservesExactLargeDecimalRevision(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	const revision int64 = 8_000_000_000_000_001
	groupID := int64(51)
	sessionHash := "large-decimal-revision"
	require.NoError(t, client.HSet(ctx, buildSessionV2Key(groupID, sessionHash),
		"account_id", 10,
		"revision", revision,
		"updated_at_ms", 1_800_000_000_000,
	).Err())
	require.NoError(t, client.PExpire(ctx, buildSessionV2Key(groupID, sessionHash), time.Hour).Err())
	require.NoError(t, client.Set(ctx, buildSessionKey(groupID, sessionHash), 10, time.Hour).Err())
	require.NoError(t, client.Set(ctx, buildSessionGenerationKey(groupID, sessionHash), revision, time.Hour).Err())

	mutation, err := cache.CompareAndSwapSessionBinding(ctx, groupID, sessionHash,
		service.StickySessionBinding{AccountID: 10, Revision: revision}, 20, time.Hour)
	require.NoError(t, err)
	require.True(t, mutation.Applied)
	require.Equal(t, revision+1, mutation.Current.Revision)
	storedRevision, err := client.HGet(ctx, buildSessionV2Key(groupID, sessionHash), "revision").Int64()
	require.NoError(t, err)
	require.Equal(t, revision+1, storedRevision)
}

func TestStickySessionBindingCASHasOneWinner(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 6, "cas-race", 1, time.Minute)
	require.NoError(t, err)

	const contenders = 20
	start := make(chan struct{})
	results := make(chan service.StickySessionBindingMutation, contenders)
	errs := make(chan error, contenders)
	var wait sync.WaitGroup
	for i := 0; i < contenders; i++ {
		accountID := int64(100 + i)
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			mutation, swapErr := cache.CompareAndSwapSessionBinding(ctx, 6, "cas-race", created.Current, accountID, time.Minute)
			results <- mutation
			errs <- swapErr
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	close(errs)

	for swapErr := range errs {
		require.NoError(t, swapErr)
	}
	winners := 0
	for result := range results {
		if result.Applied {
			winners++
			require.Equal(t, created.Current.Revision+1, result.Current.Revision)
		}
	}
	require.Equal(t, 1, winners)
}

func TestStickySessionBindingPreservesConflictingLegacyScalar(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 7, "legacy-conflict", 10, time.Minute)
	require.NoError(t, err)
	require.NoError(t, client.Set(ctx, buildSessionKey(7, "legacy-conflict"), 99, time.Minute).Err())

	swapped, err := cache.CompareAndSwapSessionBinding(ctx, 7, "legacy-conflict", created.Current, 20, time.Minute)
	require.NoError(t, err)
	require.True(t, swapped.Applied)
	require.True(t, swapped.LegacyConflict)
	legacy, err := client.Get(ctx, buildSessionKey(7, "legacy-conflict")).Int64()
	require.NoError(t, err)
	require.Equal(t, int64(99), legacy)
	binding, err := cache.GetSessionBinding(ctx, 7, "legacy-conflict")
	require.NoError(t, err)
	require.Equal(t, service.StickySessionBinding{AccountID: 20, Revision: created.Current.Revision + 1}, binding)
}

func TestStickySessionBindingConditionalDelete(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	created, err := cache.InitializeSessionBinding(ctx, 8, "delete", 10, time.Minute)
	require.NoError(t, err)

	stale, err := cache.CompareAndDeleteSessionBinding(ctx, 8, "delete", service.StickySessionBinding{AccountID: 10, Revision: created.Current.Revision + 1})
	require.NoError(t, err)
	require.False(t, stale.Applied)
	exists, err := client.Exists(ctx, buildSessionV2Key(8, "delete")).Result()
	require.NoError(t, err)
	require.Equal(t, int64(1), exists)

	deleted, err := cache.CompareAndDeleteSessionBinding(ctx, 8, "delete", created.Current)
	require.NoError(t, err)
	require.True(t, deleted.Applied)
	require.False(t, deleted.Current.Valid())
	exists, err = client.Exists(ctx, buildSessionV2Key(8, "delete"), buildSessionKey(8, "delete")).Result()
	require.NoError(t, err)
	require.Zero(t, exists)
}

func TestStickySessionBindingRevisionDoesNotABAAfterDelete(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	first, err := cache.InitializeSessionBinding(ctx, 10, "delete-generation", 10, time.Minute)
	require.NoError(t, err)
	deleted, err := cache.CompareAndDeleteSessionBinding(ctx, 10, "delete-generation", first.Current)
	require.NoError(t, err)
	require.True(t, deleted.Applied)

	second, err := cache.InitializeSessionBinding(ctx, 10, "delete-generation", 10, time.Minute)
	require.NoError(t, err)
	require.True(t, second.Applied)
	require.Greater(t, second.Current.Revision, first.Current.Revision)

	stale, err := cache.CompareAndSwapSessionBinding(ctx, 10, "delete-generation", first.Current, 20, time.Minute)
	require.NoError(t, err)
	require.False(t, stale.Applied)
	require.Equal(t, second.Current, stale.Current)
}

func TestLegacyStickyMutationsInvalidateRevisionedStateAcrossModeSwitch(t *testing.T) {
	ctx := context.Background()

	newActiveState := func(t *testing.T, groupID int64, sessionHash string) (*gatewayCache, *redis.Client, service.StickySessionBinding) {
		t.Helper()
		cache, client, _ := newStickySessionBindingTestCache(t)
		created, err := cache.InitializeSessionBinding(ctx, groupID, sessionHash, 10, time.Hour)
		require.NoError(t, err)
		_, err = cache.RecordOpenAIStickyCacheUsage(ctx, groupID, sessionHash, 10, created.Current.Revision, 1_000, 500, time.Hour)
		require.NoError(t, err)
		return cache, client, created.Current
	}

	t.Run("set", func(t *testing.T) {
		const groupID int64 = 101
		const sessionHash = "openai:active-shadow-active-set"
		cache, client, activeBinding := newActiveState(t, groupID, sessionHash)
		generationKey := buildSessionGenerationKey(groupID, sessionHash)
		generationBefore, err := client.Get(ctx, generationKey).Int64()
		require.NoError(t, err)

		require.NoError(t, cache.SetSessionAccountID(ctx, groupID, sessionHash, 20, time.Hour))
		legacyAccount, err := client.Get(ctx, buildSessionKey(groupID, sessionHash)).Int64()
		require.NoError(t, err)
		require.Equal(t, int64(20), legacyAccount)
		require.Zero(t, client.Exists(ctx,
			buildSessionV2Key(groupID, sessionHash),
			openAIStickyMigrationKey(groupID, sessionHash),
		).Val())
		generationAfter, err := client.Get(ctx, generationKey).Int64()
		require.NoError(t, err)
		require.Equal(t, generationBefore, generationAfter)

		reimported, err := cache.GetSessionBinding(ctx, groupID, sessionHash)
		require.NoError(t, err)
		require.Equal(t, int64(20), reimported.AccountID)
		require.Greater(t, reimported.Revision, activeBinding.Revision)
	})

	t.Run("refresh", func(t *testing.T) {
		const groupID int64 = 102
		const sessionHash = "openai:active-shadow-active-refresh"
		cache, client, activeBinding := newActiveState(t, groupID, sessionHash)
		generationKey := buildSessionGenerationKey(groupID, sessionHash)
		generationBefore, err := client.Get(ctx, generationKey).Int64()
		require.NoError(t, err)
		// Simulate a scalar written by a pre-fix/shadow process while the old active
		// v2 value still exists. A legacy refresh must make the scalar authoritative.
		require.NoError(t, client.Set(ctx, buildSessionKey(groupID, sessionHash), 20, time.Minute).Err())

		require.NoError(t, cache.RefreshSessionTTL(ctx, groupID, sessionHash, time.Hour))
		require.Zero(t, client.Exists(ctx,
			buildSessionV2Key(groupID, sessionHash),
			openAIStickyMigrationKey(groupID, sessionHash),
		).Val())
		generationAfter, err := client.Get(ctx, generationKey).Int64()
		require.NoError(t, err)
		require.Equal(t, generationBefore, generationAfter)

		reimported, err := cache.GetSessionBinding(ctx, groupID, sessionHash)
		require.NoError(t, err)
		require.Equal(t, int64(20), reimported.AccountID)
		require.Greater(t, reimported.Revision, activeBinding.Revision)
	})

	t.Run("delete", func(t *testing.T) {
		const groupID int64 = 103
		const sessionHash = "openai:active-shadow-active-delete"
		cache, client, activeBinding := newActiveState(t, groupID, sessionHash)
		generationKey := buildSessionGenerationKey(groupID, sessionHash)
		generationBefore, err := client.Get(ctx, generationKey).Int64()
		require.NoError(t, err)

		require.NoError(t, cache.DeleteSessionAccountID(ctx, groupID, sessionHash))
		require.Zero(t, client.Exists(ctx,
			buildSessionKey(groupID, sessionHash),
			buildSessionV2Key(groupID, sessionHash),
			openAIStickyMigrationKey(groupID, sessionHash),
		).Val())
		generationAfter, err := client.Get(ctx, generationKey).Int64()
		require.NoError(t, err)
		require.Equal(t, generationBefore, generationAfter)

		recreated, err := cache.InitializeSessionBinding(ctx, groupID, sessionHash, 10, time.Hour)
		require.NoError(t, err)
		require.True(t, recreated.Applied)
		require.Greater(t, recreated.Current.Revision, activeBinding.Revision)
		stale, err := cache.CompareAndSwapSessionBinding(ctx, groupID, sessionHash, activeBinding, 20, time.Hour)
		require.NoError(t, err)
		require.False(t, stale.Applied)
		require.Equal(t, recreated.Current, stale.Current)
	})
}

func TestStickySessionBindingGetDoesNotRefreshGenerationTTL(t *testing.T) {
	cache, client, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	_, err := cache.InitializeSessionBinding(ctx, 11, "read-generation-ttl", 10, 2*time.Hour)
	require.NoError(t, err)

	generationKey := buildSessionGenerationKey(11, "read-generation-ttl")
	server.FastForward(time.Hour)
	before, err := client.PTTL(ctx, generationKey).Result()
	require.NoError(t, err)
	_, err = cache.GetSessionBinding(ctx, 11, "read-generation-ttl")
	require.NoError(t, err)
	after, err := client.PTTL(ctx, generationKey).Result()
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestStickySessionBindingGenerationRetentionTracksLiveState(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	_, err := cache.InitializeSessionBinding(ctx, 12, "bounded-generation-ttl", 10, time.Minute)
	require.NoError(t, err)

	pttl, err := client.PTTL(ctx, buildSessionGenerationKey(12, "bounded-generation-ttl")).Result()
	require.NoError(t, err)
	require.Greater(t, pttl, 59*time.Minute)
	require.LessOrEqual(t, pttl, stickySessionBindingGenerationTTL)
}

func TestStickySessionBindingRejectsCorruptValues(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	require.NoError(t, client.Set(ctx, buildSessionV2Key(9, "bad-v2"), "not-a-hash", time.Minute).Err())
	_, err := cache.GetSessionBinding(ctx, 9, "bad-v2")
	require.True(t, errors.Is(err, service.ErrStickySessionBindingCorrupt))

	require.NoError(t, client.Set(ctx, buildSessionKey(9, "bad-legacy"), "not-an-account", time.Minute).Err())
	_, err = cache.GetSessionBinding(ctx, 9, "bad-legacy")
	require.True(t, errors.Is(err, service.ErrStickySessionBindingCorrupt))
}

func TestStickySessionBindingValidatesInputs(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	created, err := cache.InitializeSessionBinding(ctx, 0, "ungrouped-session", 1, time.Minute)
	require.NoError(t, err)
	require.True(t, created.Applied)
	stored, err := cache.GetSessionBinding(ctx, 0, "ungrouped-session")
	require.NoError(t, err)
	require.Equal(t, created.Current, stored)
	swapped, err := cache.CompareAndSwapSessionBinding(ctx, 0, "ungrouped-session", stored, 2, time.Minute)
	require.NoError(t, err)
	require.True(t, swapped.Applied)
	require.Equal(t, service.StickySessionBinding{AccountID: 2, Revision: created.Current.Revision + 1}, swapped.Current)

	_, err = cache.InitializeSessionBinding(ctx, -1, "session", 1, time.Minute)
	require.ErrorIs(t, err, service.ErrStickySessionBindingInvalid)
	_, err = cache.InitializeSessionBinding(ctx, 1, " ", 1, time.Minute)
	require.ErrorIs(t, err, service.ErrStickySessionBindingInvalid)
	_, err = cache.InitializeSessionBinding(ctx, 1, "session", 0, time.Minute)
	require.ErrorIs(t, err, service.ErrStickySessionBindingInvalid)
	_, err = cache.InitializeSessionBinding(ctx, 1, "session", 1, time.Nanosecond)
	require.ErrorIs(t, err, service.ErrStickySessionBindingInvalid)
}
