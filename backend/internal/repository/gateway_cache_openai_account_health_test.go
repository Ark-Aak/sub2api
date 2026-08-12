package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func healthSample(observedAt int64, success bool, ttftMS *int64) service.OpenAIAccountHealthSample {
	return service.OpenAIAccountHealthSample{
		ObservedAtUnixMilli: observedAt,
		Success:             success,
		TTFTMS:              ttftMS,
	}
}

func int64Pointer(value int64) *int64 {
	return &value
}

func TestOpenAIAccountHealthRecordIsBoundedAndVersioned(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	var previousRevision int64

	for i := int64(1); i <= 5; i++ {
		window, err := cache.RecordOpenAIAccountHealthSample(
			ctx,
			10,
			"GPT-5:Responses",
			healthSample(1_000+i, true, int64Pointer(i*100)),
			3,
			time.Minute,
		)
		require.NoError(t, err)
		require.Greater(t, window.State.Revision, previousRevision)
		previousRevision = window.State.Revision
		require.LessOrEqual(t, len(window.Samples), 3)
	}

	window, err := cache.GetOpenAIAccountHealthWindow(ctx, 10, "gpt-5:responses")
	require.NoError(t, err)
	require.Equal(t, previousRevision, window.State.Revision)
	require.Equal(t, "gpt-5:responses", window.Cohort)
	require.Len(t, window.Samples, 3)
	require.Equal(t, []int64{1_003, 1_004, 1_005}, []int64{
		window.Samples[0].ObservedAtUnixMilli,
		window.Samples[1].ObservedAtUnixMilli,
		window.Samples[2].ObservedAtUnixMilli,
	})
	require.Equal(t, int64(300), *window.Samples[0].TTFTMS)
}

func TestOpenAIAccountHealthRecordRefreshesTTL(t *testing.T) {
	cache, _, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	_, err := cache.RecordOpenAIAccountHealthSample(ctx, 11, "cohort", healthSample(1_000, true, int64Pointer(50)), 8, 5*time.Second)
	require.NoError(t, err)
	server.FastForward(3 * time.Second)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 11, "cohort", healthSample(2_000, false, nil), 8, 5*time.Second)
	require.NoError(t, err)
	server.FastForward(3 * time.Second)

	window, err := cache.GetOpenAIAccountHealthWindow(ctx, 11, "cohort")
	require.NoError(t, err)
	require.Len(t, window.Samples, 2)
	server.FastForward(3 * time.Second)
	_, err = cache.GetOpenAIAccountHealthWindow(ctx, 11, "cohort")
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthNotFound)
}

func TestOpenAIAccountHealthScopesAccountsAndCohorts(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	_, err := cache.RecordOpenAIAccountHealthSample(ctx, 12, "responses:gpt-5", healthSample(1_000, true, int64Pointer(10)), 8, time.Minute)
	require.NoError(t, err)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 12, "chat:gpt-5", healthSample(2_000, true, int64Pointer(20)), 8, time.Minute)
	require.NoError(t, err)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 13, "responses:gpt-5", healthSample(3_000, true, int64Pointer(30)), 8, time.Minute)
	require.NoError(t, err)

	first, err := cache.GetOpenAIAccountHealthWindow(ctx, 12, "responses:gpt-5")
	require.NoError(t, err)
	second, err := cache.GetOpenAIAccountHealthWindow(ctx, 12, "chat:gpt-5")
	require.NoError(t, err)
	third, err := cache.GetOpenAIAccountHealthWindow(ctx, 13, "responses:gpt-5")
	require.NoError(t, err)
	require.Equal(t, int64(10), *first.Samples[0].TTFTMS)
	require.Equal(t, int64(20), *second.Samples[0].TTFTMS)
	require.Equal(t, int64(30), *third.Samples[0].TTFTMS)
}

func TestOpenAIAccountHealthCohortCardinalityIsBoundedPerAccount(t *testing.T) {
	cache, client, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	server.SetTime(now)
	sample := healthSample(1_000, true, int64Pointer(10))

	for index := 0; index < openAIAccountHealthMaxCohorts; index++ {
		_, err := cache.RecordOpenAIAccountHealthSample(
			ctx,
			20,
			fmt.Sprintf("responses:attacker-model-%d", index),
			sample,
			8,
			time.Minute,
		)
		require.NoError(t, err)
	}

	_, err := cache.RecordOpenAIAccountHealthSample(
		ctx,
		20,
		"responses:attacker-model-overflow",
		sample,
		8,
		time.Minute,
	)
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthCohortLimit)

	// The cap rejects only new cohorts. Existing telemetry and another account
	// remain usable, so health storage pressure never removes routing capacity.
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 20, "responses:attacker-model-0", sample, 8, time.Minute)
	require.NoError(t, err)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 21, "responses:new-account", sample, 8, time.Minute)
	require.NoError(t, err)

	// Refreshing one still-used cohort must not refresh the other 63 entries.
	// Once their revision-retention horizon passes, a new legitimate cohort can
	// enter without waiting for the whole account index to become idle.
	advanceMiniRedisClock(server, &now, openAIAccountHealthRevisionTTL/2)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 20, "responses:attacker-model-0", sample, 8, time.Minute)
	require.NoError(t, err)
	advanceMiniRedisClock(server, &now, openAIAccountHealthRevisionTTL/2+time.Second)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 20, "responses:legitimate-new-model", sample, 8, time.Minute)
	require.NoError(t, err)
	cohortCount, err := client.ZCard(ctx, openAIAccountHealthCohortIndexKey(20)).Result()
	require.NoError(t, err)
	require.Equal(t, int64(2), cohortCount)
}

func TestOpenAIAccountHealthMigratesBoundedLegacyCohortSet(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	const accountID int64 = 120
	const cohort = "responses:legacy-model"
	digest := sha256.Sum256([]byte(cohort))
	indexKey := openAIAccountHealthCohortIndexKey(accountID)
	require.NoError(t, client.SAdd(ctx, indexKey, hex.EncodeToString(digest[:])).Err())
	require.NoError(t, client.Expire(ctx, indexKey, time.Minute).Err())

	_, err := cache.RecordOpenAIAccountHealthSample(
		ctx, accountID, cohort, healthSample(1_000, true, int64Pointer(10)), 8, time.Minute,
	)
	require.NoError(t, err)
	require.Equal(t, "zset", client.Type(ctx, indexKey).Val())
	require.Equal(t, int64(1), client.ZCard(ctx, indexKey).Val())
	require.Greater(t, client.PTTL(ctx, indexKey).Val(), openAIAccountHealthRevisionTTL)
}

func TestOpenAIAccountHealthRejectsOversizedLegacyCohortSetWithoutConvertingIt(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	const accountID int64 = 121
	indexKey := openAIAccountHealthCohortIndexKey(accountID)
	members := make([]any, 0, openAIAccountHealthMaxCohorts+1)
	for index := 0; index <= openAIAccountHealthMaxCohorts; index++ {
		members = append(members, fmt.Sprintf("legacy-%d", index))
	}
	require.NoError(t, client.SAdd(ctx, indexKey, members...).Err())

	_, err := cache.RecordOpenAIAccountHealthSample(
		ctx, accountID, "responses:new-model", healthSample(1_000, true, nil), 8, time.Minute,
	)
	require.ErrorContains(t, err, "oversized legacy openai account health cohort index")
	require.Equal(t, "set", client.Type(ctx, indexKey).Val())
	require.Equal(t, int64(openAIAccountHealthMaxCohorts+1), client.SCard(ctx, indexKey).Val())
}

func TestOpenAIAccountHealthBatchReadReturnsPresentWindows(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	cohort := "responses:gpt-5"

	_, err := cache.RecordOpenAIAccountHealthSample(ctx, 21, cohort, healthSample(1_000, true, int64Pointer(10)), 8, time.Minute)
	require.NoError(t, err)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 22, cohort, healthSample(2_000, true, int64Pointer(20)), 8, time.Minute)
	require.NoError(t, err)

	windows, err := cache.GetOpenAIAccountHealthWindows(ctx, []int64{21, 22, 23, 21}, cohort)

	require.NoError(t, err)
	require.Len(t, windows, 2)
	require.Equal(t, int64(10), *windows[21].Samples[0].TTFTMS)
	require.Equal(t, int64(20), *windows[22].Samples[0].TTFTMS)
	_, missing := windows[23]
	require.False(t, missing)
}

func TestOpenAIAccountHealthConcurrentRecordIsAtomic(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	const samples = 32
	start := make(chan struct{})
	errs := make(chan error, samples)
	var wait sync.WaitGroup
	for i := 0; i < samples; i++ {
		observedAt := int64(10_000 + i)
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			_, err := cache.RecordOpenAIAccountHealthSample(ctx, 14, "race", healthSample(observedAt, true, int64Pointer(100)), samples, time.Minute)
			errs <- err
		}()
	}
	close(start)
	wait.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	window, err := cache.GetOpenAIAccountHealthWindow(ctx, 14, "race")
	require.NoError(t, err)
	require.Greater(t, window.State.Revision, int64(0))
	require.Len(t, window.Samples, samples)
}

func TestOpenAIAccountHealthRevisionDoesNotABAAfterTTL(t *testing.T) {
	cache, _, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	first, err := cache.RecordOpenAIAccountHealthSample(ctx, 17, "ttl-generation", healthSample(1_000, true, nil), 8, time.Second)
	require.NoError(t, err)

	server.FastForward(2 * time.Second)
	second, err := cache.RecordOpenAIAccountHealthSample(ctx, 17, "ttl-generation", healthSample(2_000, true, nil), 8, time.Second)
	require.NoError(t, err)
	require.Greater(t, second.State.Revision, first.State.Revision)
}

func TestOpenAIAccountHealthRevisionDoesNotABAAfterDelete(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	first, err := cache.RecordOpenAIAccountHealthSample(ctx, 18, "delete-generation", healthSample(1_000, true, nil), 8, time.Minute)
	require.NoError(t, err)
	require.NoError(t, cache.DeleteOpenAIAccountHealthWindow(ctx, 18, "delete-generation"))
	second, err := cache.RecordOpenAIAccountHealthSample(ctx, 18, "delete-generation", healthSample(2_000, true, nil), 8, time.Minute)
	require.NoError(t, err)
	require.Greater(t, second.State.Revision, first.State.Revision)
}

func TestOpenAIAccountHealthRevisionPreservesExactLargeDecimal(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	const revision int64 = 8_000_000_000_000_001
	_, _, revisionKey := openAIAccountHealthKeys(19, "large-decimal")
	require.NoError(t, client.Set(ctx, revisionKey, revision, time.Hour).Err())

	window, err := cache.RecordOpenAIAccountHealthSample(
		ctx, 19, "large-decimal", healthSample(2_000, true, nil), 8, time.Minute,
	)
	require.NoError(t, err)
	require.Equal(t, revision+1, window.State.Revision)
	storedRevision, err := client.Get(ctx, revisionKey).Int64()
	require.NoError(t, err)
	require.Equal(t, revision+1, storedRevision)
}

func TestOpenAIAccountHealthDetectsCorruptState(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	samplesKey, stateKey, _ := openAIAccountHealthKeys(15, "corrupt")
	require.NoError(t, client.RPush(ctx, samplesKey, `{"observed_at_unix_ms":1000,"success":true}`).Err())
	require.NoError(t, client.HSet(ctx, stateKey, "revision", "not-a-number", "updated_at_ms", 1_000).Err())

	_, err := cache.GetOpenAIAccountHealthWindow(ctx, 15, "corrupt")
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthCorrupt)

	require.NoError(t, client.Del(ctx, samplesKey, stateKey).Err())
	require.NoError(t, client.Set(ctx, samplesKey, "wrong-type", time.Minute).Err())
	require.NoError(t, client.HSet(ctx, stateKey, "revision", 1, "updated_at_ms", 1_000).Err())
	_, err = cache.GetOpenAIAccountHealthWindow(ctx, 15, "corrupt")
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthCorrupt)

	require.NoError(t, client.Del(ctx, samplesKey, stateKey).Err())
	encoded := `{"observed_at_unix_ms":1000,"success":true}`
	entries := make([]any, openAIAccountHealthMaxWindowSize+1)
	for index := range entries {
		entries[index] = encoded
	}
	require.NoError(t, client.RPush(ctx, samplesKey, entries...).Err())
	require.NoError(t, client.HSet(ctx, stateKey, "revision", 1, "updated_at_ms", 1_000).Err())
	_, err = cache.GetOpenAIAccountHealthWindow(ctx, 15, "corrupt")
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthCorrupt)
}

func TestOpenAIAccountHealthDelete(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	_, err := cache.RecordOpenAIAccountHealthSample(ctx, 16, "delete", healthSample(1_000, true, nil), 8, time.Minute)
	require.NoError(t, err)
	require.NoError(t, cache.DeleteOpenAIAccountHealthWindow(ctx, 16, "delete"))
	_, err = cache.GetOpenAIAccountHealthWindow(ctx, 16, "delete")
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthNotFound)
}

func TestOpenAIAccountHealthValidatesInputs(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	valid := healthSample(1_000, true, nil)

	_, err := cache.RecordOpenAIAccountHealthSample(ctx, 0, "cohort", valid, 8, time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthInvalid)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 1, " ", valid, 8, time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthInvalid)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 1, "cohort", service.OpenAIAccountHealthSample{}, 8, time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthInvalid)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 1, "cohort", valid, 0, time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthInvalid)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 1, "cohort", valid, openAIAccountHealthMaxWindowSize+1, time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthInvalid)
	_, err = cache.RecordOpenAIAccountHealthSample(ctx, 1, "cohort", valid, 8, time.Nanosecond)
	require.ErrorIs(t, err, service.ErrOpenAIAccountHealthInvalid)
}
