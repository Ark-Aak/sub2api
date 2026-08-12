package repository

import (
	"context"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var renewUserSlotLeaseScript = redis.NewScript(`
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

func (c *concurrencyCache) RenewUserSlotLease(ctx context.Context, userID int64, requestID string) (bool, error) {
	if c == nil || c.rdb == nil || userID <= 0 || strings.TrimSpace(requestID) == "" {
		return false, nil
	}
	result, now, err := runScriptInt64Pair(
		ctx,
		c.rdb,
		renewUserSlotLeaseScript,
		[]string{userSlotKey(userID)},
		c.slotTTLSeconds,
		requestID,
	)
	if err != nil {
		return false, err
	}
	if result != 1 {
		c.refreshUserActiveIndex(ctx, userID)
		return false, nil
	}
	c.touchActiveIndexAt(ctx, userActiveIndexKey, userID, now+int64(c.slotTTLSeconds))
	return true, nil
}

func (c *concurrencyCache) UserSlotLeaseTTL() time.Duration {
	if c == nil || c.slotTTLSeconds <= 0 {
		return 0
	}
	return time.Duration(c.slotTTLSeconds) * time.Second
}

var _ service.UserSlotLeaseCache = (*concurrencyCache)(nil)
