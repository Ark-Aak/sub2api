package service

import (
	"context"
	"errors"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	SessionIsolationSourceOpenAI                 = "openai"
	SessionIsolationSourceOpenAIPreviousResponse = "openai_previous_response"
	SessionIsolationSourceGateway                = "gateway"
	SessionIsolationSourceGemini                 = "gemini"

	SessionIsolationConflictMessage = "This session already belongs to another group and cannot switch to the current session-isolated group"
)

var (
	ErrSessionIsolationConflict = infraerrors.Forbidden("SESSION_ISOLATION_CONFLICT", SessionIsolationConflictMessage)
	ErrSessionOwnerNotFound     = errors.New("session owner not found")
)

// SessionOwnerStore is deliberately separate from GatewayCache. Session
// isolation is optional for test doubles and does not widen the sticky-session
// contract used throughout account scheduling.
type SessionOwnerStore interface {
	SetSessionOwnerGroupID(ctx context.Context, userID int64, source, sessionHash string, groupID int64, ttl time.Duration) (bool, error)
	GetSessionOwnerGroupID(ctx context.Context, userID int64, source, sessionHash string) (int64, error)
	RefreshSessionOwnerTTL(ctx context.Context, userID int64, source, sessionHash string, groupID int64, ttl time.Duration) (bool, error)
}

func sessionOwnerStoreFromCache(cache GatewayCache) SessionOwnerStore {
	store, _ := cache.(SessionOwnerStore)
	return store
}

func (s *GatewayService) EnsureSessionIsolation(ctx context.Context, apiKey *APIKey, userID int64, source, sessionHash string) error {
	if s == nil {
		return nil
	}
	return ensureSessionIsolation(ctx, s.sessionOwnerStore, apiKey, userID, source, sessionHash, stickySessionTTL)
}

func (s *OpenAIGatewayService) EnsureSessionIsolation(ctx context.Context, apiKey *APIKey, userID int64, source, sessionHash string) error {
	if s == nil {
		return nil
	}
	return ensureSessionIsolation(ctx, s.sessionOwnerStore, apiKey, userID, source, sessionHash, openaiStickySessionTTL)
}

func ensureSessionIsolation(ctx context.Context, store SessionOwnerStore, apiKey *APIKey, userID int64, source, sessionHash string, ttl time.Duration) error {
	source = strings.TrimSpace(source)
	sessionHash = strings.TrimSpace(sessionHash)
	if store == nil || apiKey == nil || userID <= 0 || source == "" || sessionHash == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = time.Hour
	}

	targetGroupID := derefGroupID(apiKey.GroupID)
	targetIsolationEnabled := apiKey.Group != nil && apiKey.Group.SessionIsolationEnabled

	// Every explicit session records its first owner, including sessions that
	// begin in a non-isolated group. This allows a later isolated target to make
	// a meaningful decision.
	written, err := store.SetSessionOwnerGroupID(ctx, userID, source, sessionHash, targetGroupID, ttl)
	if err != nil {
		return err
	}
	if written {
		return nil
	}

	ownerGroupID, err := store.GetSessionOwnerGroupID(ctx, userID, source, sessionHash)
	if err != nil {
		// The owner can expire between SET NX and GET. Retry one atomic first-bind.
		written, setErr := store.SetSessionOwnerGroupID(ctx, userID, source, sessionHash, targetGroupID, ttl)
		if setErr != nil {
			return setErr
		}
		if written {
			return nil
		}
		ownerGroupID, err = store.GetSessionOwnerGroupID(ctx, userID, source, sessionHash)
		if err != nil {
			return err
		}
	}

	if ownerGroupID == targetGroupID {
		refreshed, refreshErr := store.RefreshSessionOwnerTTL(ctx, userID, source, sessionHash, targetGroupID, ttl)
		if refreshErr != nil {
			return refreshErr
		}
		if refreshed {
			return nil
		}

		// The key expired or changed owner between GET and refresh. Re-run the
		// atomic claim once and decide against the current owner.
		written, err = store.SetSessionOwnerGroupID(ctx, userID, source, sessionHash, targetGroupID, ttl)
		if err != nil {
			return err
		}
		if written {
			return nil
		}
		ownerGroupID, err = store.GetSessionOwnerGroupID(ctx, userID, source, sessionHash)
		if err != nil {
			return err
		}
		if ownerGroupID == targetGroupID {
			return nil
		}
	}
	if !targetIsolationEnabled {
		return nil
	}
	return ErrSessionIsolationConflict
}
