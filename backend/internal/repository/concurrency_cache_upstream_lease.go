package repository

import (
	"context"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const upstreamAccountSlotLeaseMemberPrefix = "upstream:"

var renewUpstreamAccountSlotLeaseScript = redis.NewScript(`
	redis.replicate_commands()
	local key = KEYS[1]
	local ttl = tonumber(ARGV[1])
	local member = ARGV[2]
	local now = tonumber(redis.call('TIME')[1])
	redis.call('ZREMRANGEBYSCORE', key, '-inf', now - ttl)
	if redis.call('ZSCORE', key, member) == false then
		return {0, now}
	end
	redis.call('ZADD', key, now, member)
	redis.call('EXPIRE', key, ttl)
	return {1, now}
`)

var releaseUpstreamAccountSlotLeaseScript = redis.NewScript(`
	return redis.call('ZREM', KEYS[1], ARGV[1])
`)

func upstreamAccountSlotLeaseMember(ownerToken string) string {
	return upstreamAccountSlotLeaseMemberPrefix + ownerToken
}

func validateUpstreamAccountSlotLease(accountID int64, ownerToken string) error {
	if accountID <= 0 || strings.TrimSpace(ownerToken) == "" {
		return service.ErrUpstreamAccountSlotLeaseInvalid
	}
	return nil
}

func (c *concurrencyCache) TryAcquireUpstreamAccountSlotLease(
	ctx context.Context,
	accountID int64,
	maxConcurrency int,
	ownerToken string,
) (service.UpstreamAccountSlotLease, bool, error) {
	lease := service.UpstreamAccountSlotLease{AccountID: accountID, OwnerToken: ownerToken}
	if c == nil || c.rdb == nil || validateUpstreamAccountSlotLease(accountID, ownerToken) != nil || maxConcurrency <= 0 {
		return service.UpstreamAccountSlotLease{}, false, service.ErrUpstreamAccountSlotLeaseInvalid
	}
	result, now, err := runScriptInt64Pair(
		ctx,
		c.rdb,
		acquireScript,
		[]string{accountSlotKey(accountID), liveAccountSlotKey(accountID)},
		maxConcurrency,
		c.slotTTLSeconds,
		upstreamAccountSlotLeaseMember(ownerToken),
	)
	if err != nil {
		return service.UpstreamAccountSlotLease{}, false, err
	}
	if result != 1 {
		return lease, false, nil
	}
	c.touchActiveIndexAt(ctx, accountActiveIndexKey, accountID, now+int64(c.slotTTLSeconds))
	return lease, true, nil
}

func (c *concurrencyCache) RenewUpstreamAccountSlotLease(ctx context.Context, lease service.UpstreamAccountSlotLease) (bool, error) {
	if c == nil || c.rdb == nil || validateUpstreamAccountSlotLease(lease.AccountID, lease.OwnerToken) != nil {
		return false, service.ErrUpstreamAccountSlotLeaseInvalid
	}
	result, now, err := runScriptInt64Pair(
		ctx,
		c.rdb,
		renewUpstreamAccountSlotLeaseScript,
		[]string{accountSlotKey(lease.AccountID)},
		c.slotTTLSeconds,
		upstreamAccountSlotLeaseMember(lease.OwnerToken),
	)
	if err != nil {
		return false, err
	}
	if result != 1 {
		c.refreshAccountActiveIndex(ctx, lease.AccountID)
		return false, nil
	}
	c.touchActiveIndexAt(ctx, accountActiveIndexKey, lease.AccountID, now+int64(c.slotTTLSeconds))
	return true, nil
}

func (c *concurrencyCache) ReleaseUpstreamAccountSlotLease(ctx context.Context, lease service.UpstreamAccountSlotLease) (bool, error) {
	if c == nil || c.rdb == nil || validateUpstreamAccountSlotLease(lease.AccountID, lease.OwnerToken) != nil {
		return false, service.ErrUpstreamAccountSlotLeaseInvalid
	}
	removed, err := releaseUpstreamAccountSlotLeaseScript.Run(
		ctx,
		c.rdb,
		[]string{accountSlotKey(lease.AccountID)},
		upstreamAccountSlotLeaseMember(lease.OwnerToken),
	).Int64()
	if err != nil {
		return false, err
	}
	c.refreshAccountActiveIndex(ctx, lease.AccountID)
	return removed == 1, nil
}

func (c *concurrencyCache) UpstreamAccountSlotLeaseTTL() time.Duration {
	if c == nil || c.slotTTLSeconds <= 0 {
		return 0
	}
	return time.Duration(c.slotTTLSeconds) * time.Second
}

var _ service.UpstreamAccountSlotLeaseCache = (*concurrencyCache)(nil)
var _ service.UpstreamAccountSlotLeaseTTLProvider = (*concurrencyCache)(nil)
