package service

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type sessionOwnerStoreStub struct {
	mu                    sync.Mutex
	owners                map[string]int64
	refreshCalls          int
	replaceOwnerOnRefresh *int64
}

func sessionOwnerStubKey(userID int64, source, sessionHash string) string {
	return strconv.FormatInt(userID, 10) + ":" + source + ":" + sessionHash
}

func (s *sessionOwnerStoreStub) SetSessionOwnerGroupID(_ context.Context, userID int64, source, sessionHash string, groupID int64, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.owners == nil {
		s.owners = make(map[string]int64)
	}
	key := sessionOwnerStubKey(userID, source, sessionHash)
	if _, exists := s.owners[key]; exists {
		return false, nil
	}
	s.owners[key] = groupID
	return true, nil
}

func (s *sessionOwnerStoreStub) GetSessionOwnerGroupID(_ context.Context, userID int64, source, sessionHash string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, exists := s.owners[sessionOwnerStubKey(userID, source, sessionHash)]
	if !exists {
		return 0, ErrSessionOwnerNotFound
	}
	return owner, nil
}

func (s *sessionOwnerStoreStub) RefreshSessionOwnerTTL(_ context.Context, userID int64, source, sessionHash string, groupID int64, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshCalls++
	key := sessionOwnerStubKey(userID, source, sessionHash)
	if s.replaceOwnerOnRefresh != nil {
		s.owners[key] = *s.replaceOwnerOnRefresh
		s.replaceOwnerOnRefresh = nil
		return false, nil
	}
	return s.owners[key] == groupID, nil
}

func isolatedAPIKey(groupID int64, enabled bool) *APIKey {
	return &APIKey{
		GroupID: &groupID,
		Group: &Group{
			ID:                      groupID,
			Status:                  StatusActive,
			SessionIsolationEnabled: enabled,
		},
	}
}

func TestEnsureSessionIsolationFirstOwnerSameGroupAndConflict(t *testing.T) {
	ctx := context.Background()
	store := &sessionOwnerStoreStub{}
	key := isolatedAPIKey(10, true)

	require.NoError(t, ensureSessionIsolation(ctx, store, key, 7, SessionIsolationSourceOpenAI, "hash", time.Hour))
	require.NoError(t, ensureSessionIsolation(ctx, store, key, 7, SessionIsolationSourceOpenAI, "hash", time.Hour))
	require.Equal(t, 1, store.refreshCalls)

	err := ensureSessionIsolation(ctx, store, isolatedAPIKey(11, true), 7, SessionIsolationSourceOpenAI, "hash", time.Hour)
	require.ErrorIs(t, err, ErrSessionIsolationConflict)
}

func TestEnsureSessionIsolationSeparatesUsersAndSources(t *testing.T) {
	ctx := context.Background()
	store := &sessionOwnerStoreStub{}
	require.NoError(t, ensureSessionIsolation(ctx, store, isolatedAPIKey(10, true), 7, SessionIsolationSourceOpenAI, "same", time.Hour))
	require.NoError(t, ensureSessionIsolation(ctx, store, isolatedAPIKey(11, true), 8, SessionIsolationSourceOpenAI, "same", time.Hour))
	require.NoError(t, ensureSessionIsolation(ctx, store, isolatedAPIKey(12, true), 7, SessionIsolationSourceGemini, "same", time.Hour))
}

func TestEnsureSessionIsolationRecordsNonIsolatedFirstOwner(t *testing.T) {
	ctx := context.Background()
	store := &sessionOwnerStoreStub{}
	require.NoError(t, ensureSessionIsolation(ctx, store, isolatedAPIKey(20, false), 9, SessionIsolationSourceGateway, "hash", time.Hour))

	err := ensureSessionIsolation(ctx, store, isolatedAPIKey(21, true), 9, SessionIsolationSourceGateway, "hash", time.Hour)
	require.ErrorIs(t, err, ErrSessionIsolationConflict)

	require.NoError(t, ensureSessionIsolation(ctx, store, isolatedAPIKey(22, false), 9, SessionIsolationSourceGateway, "hash", time.Hour))
}

func TestEnsureSessionIsolationIgnoresImplicitOrInvalidSessions(t *testing.T) {
	store := &sessionOwnerStoreStub{}
	require.NoError(t, ensureSessionIsolation(context.Background(), store, isolatedAPIKey(30, true), 0, SessionIsolationSourceOpenAI, "hash", time.Hour))
	require.NoError(t, ensureSessionIsolation(context.Background(), store, isolatedAPIKey(30, true), 1, "", "hash", time.Hour))
	require.NoError(t, ensureSessionIsolation(context.Background(), store, isolatedAPIKey(30, true), 1, SessionIsolationSourceOpenAI, "", time.Hour))
	require.Empty(t, store.owners)
}

func TestEnsureSessionIsolationRejectsOwnerChangedDuringTTLRefresh(t *testing.T) {
	ctx := context.Background()
	store := &sessionOwnerStoreStub{}
	key := isolatedAPIKey(40, true)
	require.NoError(t, ensureSessionIsolation(ctx, store, key, 12, SessionIsolationSourceOpenAI, "hash", time.Hour))

	replacement := int64(41)
	store.replaceOwnerOnRefresh = &replacement
	err := ensureSessionIsolation(ctx, store, key, 12, SessionIsolationSourceOpenAI, "hash", time.Hour)
	require.ErrorIs(t, err, ErrSessionIsolationConflict)
}
