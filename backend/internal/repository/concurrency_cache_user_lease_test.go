package repository

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUserSlotLeaseRenewKeepsExactMemberAlive(t *testing.T) {
	cache, server := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()
	require.NoError(t, cache.rdb.FlushDB(ctx).Err())

	acquired, err := cache.AcquireUserSlot(ctx, 21, 1, "request-a")
	require.NoError(t, err)
	require.True(t, acquired)
	server.FastForward(30 * time.Second)

	renewed, err := cache.RenewUserSlotLease(ctx, 21, "request-a")
	require.NoError(t, err)
	require.True(t, renewed)
	server.FastForward(40 * time.Second)

	count, err := cache.GetUserConcurrency(ctx, 21)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestUserSlotLeaseRenewDoesNotRecreateReleasedOrExpiredMember(t *testing.T) {
	cache, server := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()
	require.NoError(t, cache.rdb.FlushDB(ctx).Err())

	acquired, err := cache.AcquireUserSlot(ctx, 22, 1, "released")
	require.NoError(t, err)
	require.True(t, acquired)
	require.NoError(t, cache.ReleaseUserSlot(ctx, 22, "released"))
	renewed, err := cache.RenewUserSlotLease(ctx, 22, "released")
	require.NoError(t, err)
	require.False(t, renewed)

	acquired, err = cache.AcquireUserSlot(ctx, 22, 1, "expired")
	require.NoError(t, err)
	require.True(t, acquired)
	server.FastForward(61 * time.Second)
	renewed, err = cache.RenewUserSlotLease(ctx, 22, "expired")
	require.NoError(t, err)
	require.False(t, renewed)

	count, err := cache.GetUserConcurrency(ctx, 22)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestUserSlotLeaseStaleRenewCannotRefreshSuccessor(t *testing.T) {
	cache, _ := newUpstreamAccountSlotLeaseTestCache(t)
	ctx := context.Background()
	require.NoError(t, cache.rdb.FlushDB(ctx).Err())

	acquired, err := cache.AcquireUserSlot(ctx, 23, 1, "old-request")
	require.NoError(t, err)
	require.True(t, acquired)
	require.NoError(t, cache.ReleaseUserSlot(ctx, 23, "old-request"))
	acquired, err = cache.AcquireUserSlot(ctx, 23, 1, "new-request")
	require.NoError(t, err)
	require.True(t, acquired)

	renewed, err := cache.RenewUserSlotLease(ctx, 23, "old-request")
	require.NoError(t, err)
	require.False(t, renewed)
	renewed, err = cache.RenewUserSlotLease(ctx, 23, "new-request")
	require.NoError(t, err)
	require.True(t, renewed)
}
