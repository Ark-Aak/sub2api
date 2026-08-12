package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpenAIAccountHealthCircuitTripDeduplicatesRevision(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()

	first, err := cache.TripOpenAIAccountHealthCircuit(ctx, 91, "responses:gpt", 7, 10*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, service.OpenAIAccountHealthCircuitOpen, first.Phase)
	require.Equal(t, 1, first.OpenCount)

	duplicate, err := cache.TripOpenAIAccountHealthCircuit(ctx, 91, "responses:gpt", 7, 10*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, duplicate.OpenCount)
	require.Equal(t, first.CooldownUntilUnixMilli, duplicate.CooldownUntilUnixMilli)

	second, err := cache.TripOpenAIAccountHealthCircuit(ctx, 91, "responses:gpt", 8, 10*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 2, second.OpenCount)
	require.GreaterOrEqual(t, second.CooldownUntilUnixMilli-first.CooldownUntilUnixMilli, int64(9_000))
	require.LessOrEqual(t, second.CooldownUntilUnixMilli-first.CooldownUntilUnixMilli, int64(11_000))

	stale, err := cache.TripOpenAIAccountHealthCircuit(ctx, 91, "responses:gpt", 7, 10*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, second, stale)
}

func TestOpenAIAccountHealthCircuitComparesLargeRevisionExactly(t *testing.T) {
	cache, _, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	const revision int64 = 8_000_000_000_000_001

	first, err := cache.TripOpenAIAccountHealthCircuit(ctx, 191, "responses:large", revision, time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, revision, first.TrippedRevision)

	stale, err := cache.TripOpenAIAccountHealthCircuit(ctx, 191, "responses:large", revision-1, time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, first, stale)

	newer, err := cache.TripOpenAIAccountHealthCircuit(ctx, 191, "responses:large", revision+1, time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, revision+1, newer.TrippedRevision)
	require.Equal(t, first.OpenCount+1, newer.OpenCount)
}

func TestOpenAIAccountHealthCircuitAllowsOneHalfOpenProbe(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	_, err := cache.TripOpenAIAccountHealthCircuit(ctx, 92, "responses:gpt", 1, 5*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)

	_, acquired, err := cache.TryAcquireOpenAIAccountHealthProbe(ctx, 92, "responses:gpt", "early", time.Minute, time.Hour)
	require.NoError(t, err)
	require.False(t, acquired)
	require.NoError(t, client.HSet(ctx, openAIAccountHealthCircuitKey(92, "responses:gpt"), "cooldown_until_ms", 0).Err())

	const contenders = 24
	start := make(chan struct{})
	results := make(chan string, contenders)
	var wait sync.WaitGroup
	for index := 0; index < contenders; index++ {
		token := string(rune('a' + index))
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			_, won, probeErr := cache.TryAcquireOpenAIAccountHealthProbe(ctx, 92, "responses:gpt", token, time.Minute, time.Hour)
			require.NoError(t, probeErr)
			if won {
				results <- token
			}
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	winners := make([]string, 0, 1)
	for token := range results {
		winners = append(winners, token)
	}
	require.Len(t, winners, 1)

	probe := service.OpenAIAccountHealthProbe{AccountID: 92, Cohort: "responses:gpt", Token: winners[0]}
	_, changed, err := cache.CompleteOpenAIAccountHealthProbe(ctx, service.OpenAIAccountHealthProbe{AccountID: 92, Cohort: "responses:gpt", Token: "not-owner"}, true, 5*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.False(t, changed)
	_, changed, err = cache.CompleteOpenAIAccountHealthProbe(ctx, probe, true, 5*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.True(t, changed)
	closed, err := cache.GetOpenAIAccountHealthCircuit(ctx, 92, "responses:gpt")
	require.NoError(t, err)
	require.Equal(t, service.OpenAIAccountHealthCircuitClosed, closed.Phase)
	require.Equal(t, int64(1), closed.TrippedRevision)

	stale, err := cache.TripOpenAIAccountHealthCircuit(ctx, 92, "responses:gpt", 1, 5*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, service.OpenAIAccountHealthCircuitClosed, stale.Phase)
	require.Equal(t, int64(1), stale.TrippedRevision)

	reopened, err := cache.TripOpenAIAccountHealthCircuit(ctx, 92, "responses:gpt", 2, 5*time.Second, time.Minute, time.Hour)
	require.NoError(t, err)
	require.Equal(t, service.OpenAIAccountHealthCircuitOpen, reopened.Phase)
	require.Equal(t, 1, reopened.OpenCount)
}

func TestOpenAIAccountHealthCircuitFailedProbeReopensAndCannotBeRevived(t *testing.T) {
	cache, client, _ := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	_, err := cache.TripOpenAIAccountHealthCircuit(ctx, 93, "responses:gpt", 1, time.Second, 10*time.Second, time.Hour)
	require.NoError(t, err)
	require.NoError(t, client.HSet(ctx, openAIAccountHealthCircuitKey(93, "responses:gpt"), "cooldown_until_ms", 0).Err())
	_, acquired, err := cache.TryAcquireOpenAIAccountHealthProbe(ctx, 93, "responses:gpt", "owner", time.Minute, time.Hour)
	require.NoError(t, err)
	require.True(t, acquired)

	failed, changed, err := cache.CompleteOpenAIAccountHealthProbe(ctx, service.OpenAIAccountHealthProbe{AccountID: 93, Cohort: "responses:gpt", Token: "owner"}, false, time.Second, 10*time.Second, time.Hour)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, service.OpenAIAccountHealthCircuitOpen, failed.Phase)
	require.Equal(t, 2, failed.OpenCount)

	_, changed, err = cache.CompleteOpenAIAccountHealthProbe(ctx, service.OpenAIAccountHealthProbe{AccountID: 93, Cohort: "responses:gpt", Token: "owner"}, true, time.Second, 10*time.Second, time.Hour)
	require.NoError(t, err)
	require.False(t, changed)
	stillOpen, err := cache.GetOpenAIAccountHealthCircuit(ctx, 93, "responses:gpt")
	require.NoError(t, err)
	require.Equal(t, service.OpenAIAccountHealthCircuitOpen, stillOpen.Phase)
}

func TestOpenAIAccountHealthCircuitProbeRenewalIsOwnerCheckedAndCannotReviveExpiry(t *testing.T) {
	cache, client, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	server.SetTime(now)
	_, err := cache.TripOpenAIAccountHealthCircuit(ctx, 94, "responses:gpt", 1, time.Second, 10*time.Second, time.Hour)
	require.NoError(t, err)
	require.NoError(t, client.HSet(ctx, openAIAccountHealthCircuitKey(94, "responses:gpt"), "cooldown_until_ms", 0).Err())
	probe := service.OpenAIAccountHealthProbe{AccountID: 94, Cohort: "responses:gpt", Token: "owner"}
	_, acquired, err := cache.TryAcquireOpenAIAccountHealthProbe(ctx, probe.AccountID, probe.Cohort, probe.Token, time.Minute, time.Hour)
	require.NoError(t, err)
	require.True(t, acquired)

	advanceMiniRedisClock(server, &now, 40*time.Second)
	renewed, err := cache.RenewOpenAIAccountHealthProbe(ctx, service.OpenAIAccountHealthProbe{AccountID: 94, Cohort: "responses:gpt", Token: "other"}, time.Minute, time.Hour)
	require.NoError(t, err)
	require.False(t, renewed)
	renewed, err = cache.RenewOpenAIAccountHealthProbe(ctx, probe, time.Minute, time.Hour)
	require.NoError(t, err)
	require.True(t, renewed)

	advanceMiniRedisClock(server, &now, 61*time.Second)
	renewed, err = cache.RenewOpenAIAccountHealthProbe(ctx, probe, time.Minute, time.Hour)
	require.NoError(t, err)
	require.False(t, renewed)
}

func TestOpenAIAccountHealthCircuitExpiredProbeCannotComplete(t *testing.T) {
	cache, client, server := newStickySessionBindingTestCache(t)
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	server.SetTime(now)
	_, err := cache.TripOpenAIAccountHealthCircuit(ctx, 95, "responses:gpt", 1, time.Second, 10*time.Second, time.Hour)
	require.NoError(t, err)
	require.NoError(t, client.HSet(ctx, openAIAccountHealthCircuitKey(95, "responses:gpt"), "cooldown_until_ms", 0).Err())
	probe := service.OpenAIAccountHealthProbe{AccountID: 95, Cohort: "responses:gpt", Token: "owner"}
	_, acquired, err := cache.TryAcquireOpenAIAccountHealthProbe(ctx, probe.AccountID, probe.Cohort, probe.Token, time.Second, time.Hour)
	require.NoError(t, err)
	require.True(t, acquired)

	advanceMiniRedisClock(server, &now, 2*time.Second)
	state, changed, err := cache.CompleteOpenAIAccountHealthProbe(ctx, probe, true, time.Second, 10*time.Second, time.Hour)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, service.OpenAIAccountHealthCircuitHalfOpen, state.Phase)
	require.Equal(t, probe.Token, state.ProbeToken)
	cancelled, err := cache.CancelOpenAIAccountHealthProbe(ctx, probe, time.Hour)
	require.NoError(t, err)
	require.False(t, cancelled, "an expired probe no longer owns the half-open state")
}
