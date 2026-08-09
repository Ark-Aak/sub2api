//go:build integration

package repository

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type GatewayCacheSuite struct {
	IntegrationRedisSuite
	cache service.GatewayCache
}

func (s *GatewayCacheSuite) SetupTest() {
	s.IntegrationRedisSuite.SetupTest()
	s.cache = NewGatewayCache(s.rdb)
}

func (s *GatewayCacheSuite) TestGetSessionAccountID_Missing() {
	_, err := s.cache.GetSessionAccountID(s.ctx, 1, "nonexistent")
	require.True(s.T(), errors.Is(err, service.ErrStickySessionNotFound), "expected ErrStickySessionNotFound for missing session")
}

func (s *GatewayCacheSuite) TestSessionOwnerFirstBindIsAtomic() {
	store := s.cache.(service.SessionOwnerStore)
	const contenders = 32
	type result struct {
		groupID int64
		written bool
		err     error
	}

	start := make(chan struct{})
	results := make(chan result, contenders)
	var wg sync.WaitGroup
	for i := 1; i <= contenders; i++ {
		groupID := int64(i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			written, err := store.SetSessionOwnerGroupID(
				s.ctx, 901, service.SessionIsolationSourceOpenAI, "atomic", groupID, time.Minute,
			)
			results <- result{groupID: groupID, written: written, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var winner int64
	for item := range results {
		require.NoError(s.T(), item.err)
		if item.written {
			require.Zero(s.T(), winner, "SET NX must have exactly one winner")
			winner = item.groupID
		}
	}
	require.NotZero(s.T(), winner)
	owner, err := store.GetSessionOwnerGroupID(s.ctx, 901, service.SessionIsolationSourceOpenAI, "atomic")
	require.NoError(s.T(), err)
	require.Equal(s.T(), winner, owner)
}

func (s *GatewayCacheSuite) TestSessionOwnerTTLRefreshAndExpiry() {
	store := s.cache.(service.SessionOwnerStore)
	written, err := store.SetSessionOwnerGroupID(
		s.ctx, 902, service.SessionIsolationSourceGateway, "ttl", 77, 500*time.Millisecond,
	)
	require.NoError(s.T(), err)
	require.True(s.T(), written)

	time.Sleep(200 * time.Millisecond)
	refreshed, err := store.RefreshSessionOwnerTTL(
		s.ctx, 902, service.SessionIsolationSourceGateway, "ttl", 77, 750*time.Millisecond,
	)
	require.NoError(s.T(), err)
	require.True(s.T(), refreshed)
	time.Sleep(400 * time.Millisecond)
	owner, err := store.GetSessionOwnerGroupID(s.ctx, 902, service.SessionIsolationSourceGateway, "ttl")
	require.NoError(s.T(), err)
	require.Equal(s.T(), int64(77), owner)

	require.Eventually(s.T(), func() bool {
		_, getErr := store.GetSessionOwnerGroupID(s.ctx, 902, service.SessionIsolationSourceGateway, "ttl")
		return errors.Is(getErr, service.ErrSessionOwnerNotFound)
	}, time.Second, 25*time.Millisecond)
}

func (s *GatewayCacheSuite) TestSetAndGetSessionAccountID() {
	sessionID := "s1"
	accountID := int64(99)
	groupID := int64(1)
	sessionTTL := 1 * time.Minute

	require.NoError(s.T(), s.cache.SetSessionAccountID(s.ctx, groupID, sessionID, accountID, sessionTTL), "SetSessionAccountID")

	sid, err := s.cache.GetSessionAccountID(s.ctx, groupID, sessionID)
	require.NoError(s.T(), err, "GetSessionAccountID")
	require.Equal(s.T(), accountID, sid, "session id mismatch")
}

func (s *GatewayCacheSuite) TestSessionAccountID_TTL() {
	sessionID := "s2"
	accountID := int64(100)
	groupID := int64(1)
	sessionTTL := 1 * time.Minute

	require.NoError(s.T(), s.cache.SetSessionAccountID(s.ctx, groupID, sessionID, accountID, sessionTTL), "SetSessionAccountID")

	sessionKey := buildSessionKey(groupID, sessionID)
	ttl, err := s.rdb.TTL(s.ctx, sessionKey).Result()
	require.NoError(s.T(), err, "TTL sessionKey after Set")
	s.AssertTTLWithin(ttl, 1*time.Second, sessionTTL)
}

func (s *GatewayCacheSuite) TestRefreshSessionTTL() {
	sessionID := "s3"
	accountID := int64(101)
	groupID := int64(1)
	initialTTL := 1 * time.Minute
	refreshTTL := 3 * time.Minute

	require.NoError(s.T(), s.cache.SetSessionAccountID(s.ctx, groupID, sessionID, accountID, initialTTL), "SetSessionAccountID")

	require.NoError(s.T(), s.cache.RefreshSessionTTL(s.ctx, groupID, sessionID, refreshTTL), "RefreshSessionTTL")

	sessionKey := buildSessionKey(groupID, sessionID)
	ttl, err := s.rdb.TTL(s.ctx, sessionKey).Result()
	require.NoError(s.T(), err, "TTL after Refresh")
	s.AssertTTLWithin(ttl, 1*time.Second, refreshTTL)
}

func (s *GatewayCacheSuite) TestRefreshSessionTTL_MissingKey() {
	// RefreshSessionTTL on a missing key should not error (no-op)
	err := s.cache.RefreshSessionTTL(s.ctx, 1, "missing-session", 1*time.Minute)
	require.NoError(s.T(), err, "RefreshSessionTTL on missing key should not error")
}

func (s *GatewayCacheSuite) TestDeleteSessionAccountID() {
	sessionID := "openai:s4"
	accountID := int64(102)
	groupID := int64(1)
	sessionTTL := 1 * time.Minute

	require.NoError(s.T(), s.cache.SetSessionAccountID(s.ctx, groupID, sessionID, accountID, sessionTTL), "SetSessionAccountID")
	require.NoError(s.T(), s.cache.DeleteSessionAccountID(s.ctx, groupID, sessionID), "DeleteSessionAccountID")

	_, err := s.cache.GetSessionAccountID(s.ctx, groupID, sessionID)
	require.True(s.T(), errors.Is(err, service.ErrStickySessionNotFound), "expected ErrStickySessionNotFound after delete")
}

func (s *GatewayCacheSuite) TestGetSessionAccountID_CorruptedValue() {
	sessionID := "corrupted"
	groupID := int64(1)
	sessionKey := buildSessionKey(groupID, sessionID)

	// Set a non-integer value
	require.NoError(s.T(), s.rdb.Set(s.ctx, sessionKey, "not-a-number", 1*time.Minute).Err(), "Set invalid value")

	_, err := s.cache.GetSessionAccountID(s.ctx, groupID, sessionID)
	require.Error(s.T(), err, "expected error for corrupted value")
	require.False(s.T(), errors.Is(err, service.ErrStickySessionNotFound), "expected parsing error, not a miss")
}

func TestGatewayCacheSuite(t *testing.T) {
	suite.Run(t, new(GatewayCacheSuite))
}
