package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newUpstreamAccountSlotLeaseTestCache(t *testing.T) (*concurrencyCache, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	cache := NewConcurrencyCache(client, 1, 60).(*concurrencyCache)
	return cache, server
}

func TestUpstreamAccountSlotLeaseHonorsAccountLimit(t *testing.T) {
	cache, _ := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()

	first, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 10, 1, "owner-a")
	require.NoError(t, err)
	require.True(t, acquired)
	require.Equal(t, service.UpstreamAccountSlotLease{AccountID: 10, OwnerToken: "owner-a"}, first)
	_, acquired, err = cache.TryAcquireUpstreamAccountSlotLease(ctx, 10, 1, "owner-b")
	require.NoError(t, err)
	require.False(t, acquired)
}

func TestUpstreamAccountSlotLeaseRenewOnlyCurrentOwner(t *testing.T) {
	cache, server := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()
	lease, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 11, 1, "renew-owner")
	require.NoError(t, err)
	require.True(t, acquired)
	server.FastForward(30 * time.Second)

	renewed, err := cache.RenewUpstreamAccountSlotLease(ctx, lease)
	require.NoError(t, err)
	require.True(t, renewed)
	renewed, err = cache.RenewUpstreamAccountSlotLease(ctx, service.UpstreamAccountSlotLease{AccountID: 11, OwnerToken: "other-owner"})
	require.NoError(t, err)
	require.False(t, renewed)

	server.FastForward(40 * time.Second)
	count, err := cache.GetAccountConcurrency(ctx, 11)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestUpstreamAccountSlotLeaseRenewDoesNotRecreateLostLease(t *testing.T) {
	cache, _ := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()
	lease, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 12, 1, "lost-owner")
	require.NoError(t, err)
	require.True(t, acquired)
	released, err := cache.ReleaseUpstreamAccountSlotLease(ctx, lease)
	require.NoError(t, err)
	require.True(t, released)

	renewed, err := cache.RenewUpstreamAccountSlotLease(ctx, lease)
	require.NoError(t, err)
	require.False(t, renewed)
	count, err := cache.GetAccountConcurrency(ctx, 12)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestUpstreamAccountSlotLeaseStaleReleaseDoesNotDeleteSuccessor(t *testing.T) {
	cache, _ := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()
	oldLease, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 13, 1, "old-owner")
	require.NoError(t, err)
	require.True(t, acquired)
	released, err := cache.ReleaseUpstreamAccountSlotLease(ctx, oldLease)
	require.NoError(t, err)
	require.True(t, released)

	newLease, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 13, 1, "new-owner")
	require.NoError(t, err)
	require.True(t, acquired)
	released, err = cache.ReleaseUpstreamAccountSlotLease(ctx, oldLease)
	require.NoError(t, err)
	require.False(t, released)
	renewed, err := cache.RenewUpstreamAccountSlotLease(ctx, newLease)
	require.NoError(t, err)
	require.True(t, renewed)
}

func TestUpstreamAccountSlotLeaseSharesOrdinaryCapacity(t *testing.T) {
	cache, _ := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()

	ordinary, err := cache.AcquireAccountSlot(ctx, 14, 1, "ordinary")
	require.NoError(t, err)
	require.True(t, ordinary)
	_, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 14, 1, "upstream-blocked")
	require.NoError(t, err)
	require.False(t, acquired)
	require.NoError(t, cache.ReleaseAccountSlot(ctx, 14, "ordinary"))

	lease, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 14, 1, "upstream")
	require.NoError(t, err)
	require.True(t, acquired)
	ordinary, err = cache.AcquireAccountSlot(ctx, 14, 1, "ordinary-blocked")
	require.NoError(t, err)
	require.False(t, ordinary)
	released, err := cache.ReleaseUpstreamAccountSlotLease(ctx, lease)
	require.NoError(t, err)
	require.True(t, released)
	ordinary, err = cache.AcquireAccountSlot(ctx, 14, 1, "ordinary-allowed")
	require.NoError(t, err)
	require.True(t, ordinary)
}

func TestUpstreamAccountSlotLeaseExpires(t *testing.T) {
	cache, server := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()
	lease, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 15, 1, "expiring-owner")
	require.NoError(t, err)
	require.True(t, acquired)
	server.FastForward(61 * time.Second)

	renewed, err := cache.RenewUpstreamAccountSlotLease(ctx, lease)
	require.NoError(t, err)
	require.False(t, renewed)
	ordinary, err := cache.AcquireAccountSlot(ctx, 15, 1, "after-expiry")
	require.NoError(t, err)
	require.True(t, ordinary)
}

func TestUpstreamAccountSlotLeaseValidatesInputs(t *testing.T) {
	cache, _ := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()

	_, _, err := cache.TryAcquireUpstreamAccountSlotLease(ctx, 0, 1, "owner")
	require.ErrorIs(t, err, service.ErrUpstreamAccountSlotLeaseInvalid)
	_, _, err = cache.TryAcquireUpstreamAccountSlotLease(ctx, 1, 0, "owner")
	require.ErrorIs(t, err, service.ErrUpstreamAccountSlotLeaseInvalid)
	_, _, err = cache.TryAcquireUpstreamAccountSlotLease(ctx, 1, 1, " ")
	require.ErrorIs(t, err, service.ErrUpstreamAccountSlotLeaseInvalid)
	_, err = cache.RenewUpstreamAccountSlotLease(ctx, service.UpstreamAccountSlotLease{})
	require.ErrorIs(t, err, service.ErrUpstreamAccountSlotLeaseInvalid)
	_, err = cache.ReleaseUpstreamAccountSlotLease(ctx, service.UpstreamAccountSlotLease{})
	require.ErrorIs(t, err, service.ErrUpstreamAccountSlotLeaseInvalid)
}
