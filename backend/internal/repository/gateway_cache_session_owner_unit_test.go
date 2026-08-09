//go:build unit

package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newGatewayCacheSessionOwnerUnit(t *testing.T) (*gatewayCache, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return &gatewayCache{rdb: rdb}, mr
}

func TestGatewayCacheSessionOwnerFirstBindIsAtomic(t *testing.T) {
	ctx := context.Background()
	cache, _ := newGatewayCacheSessionOwnerUnit(t)

	type result struct {
		groupID int64
		written bool
		err     error
	}
	const contenders = 32
	results := make(chan result, contenders)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 1; i <= contenders; i++ {
		groupID := int64(i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			written, err := cache.SetSessionOwnerGroupID(ctx, 99, service.SessionIsolationSourceOpenAI, "hash", groupID, time.Hour)
			results <- result{groupID: groupID, written: written, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var winner int64
	for item := range results {
		require.NoError(t, item.err)
		if item.written {
			require.Zero(t, winner, "SET NX must have exactly one winner")
			winner = item.groupID
		}
	}
	require.NotZero(t, winner)
	owner, err := cache.GetSessionOwnerGroupID(ctx, 99, service.SessionIsolationSourceOpenAI, "hash")
	require.NoError(t, err)
	require.Equal(t, winner, owner)
}

func TestGatewayCacheSessionOwnerTTLRefreshAndExpiry(t *testing.T) {
	ctx := context.Background()
	cache, mr := newGatewayCacheSessionOwnerUnit(t)
	written, err := cache.SetSessionOwnerGroupID(ctx, 100, service.SessionIsolationSourceGateway, "hash", 41, 2*time.Second)
	require.NoError(t, err)
	require.True(t, written)

	mr.FastForward(1500 * time.Millisecond)
	refreshed, err := cache.RefreshSessionOwnerTTL(ctx, 100, service.SessionIsolationSourceGateway, "hash", 41, 5*time.Second)
	require.NoError(t, err)
	require.True(t, refreshed)
	mr.FastForward(2 * time.Second)
	owner, err := cache.GetSessionOwnerGroupID(ctx, 100, service.SessionIsolationSourceGateway, "hash")
	require.NoError(t, err)
	require.Equal(t, int64(41), owner)

	mr.FastForward(4 * time.Second)
	_, err = cache.GetSessionOwnerGroupID(ctx, 100, service.SessionIsolationSourceGateway, "hash")
	require.ErrorIs(t, err, service.ErrSessionOwnerNotFound)
}

func TestGatewayCacheSessionOwnerTTLRefreshRequiresCurrentOwner(t *testing.T) {
	ctx := context.Background()
	cache, mr := newGatewayCacheSessionOwnerUnit(t)
	written, err := cache.SetSessionOwnerGroupID(ctx, 101, service.SessionIsolationSourceGateway, "hash", 51, 2*time.Second)
	require.NoError(t, err)
	require.True(t, written)

	refreshed, err := cache.RefreshSessionOwnerTTL(ctx, 101, service.SessionIsolationSourceGateway, "hash", 52, 10*time.Second)
	require.NoError(t, err)
	require.False(t, refreshed)
	mr.FastForward(3 * time.Second)
	_, err = cache.GetSessionOwnerGroupID(ctx, 101, service.SessionIsolationSourceGateway, "hash")
	require.ErrorIs(t, err, service.ErrSessionOwnerNotFound)
}
