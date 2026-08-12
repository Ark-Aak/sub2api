package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/gin-gonic/gin"
)

type openAILegacySessionHashContextKey struct{}

var openAILegacySessionHashKey = openAILegacySessionHashContextKey{}

var (
	openAIStickyLegacyReadFallbackTotal atomic.Int64
	openAIStickyLegacyReadFallbackHit   atomic.Int64
	openAIStickyLegacyDualWriteTotal    atomic.Int64
)

func openAIStickyCompatStats() (legacyReadFallbackTotal, legacyReadFallbackHit, legacyDualWriteTotal int64) {
	return openAIStickyLegacyReadFallbackTotal.Load(),
		openAIStickyLegacyReadFallbackHit.Load(),
		openAIStickyLegacyDualWriteTotal.Load()
}

// DeriveSessionHashFromSeed computes the current-format sticky-session hash
// from an arbitrary seed string.
func DeriveSessionHashFromSeed(seed string) string {
	currentHash, _ := deriveOpenAISessionHashes(seed)
	return currentHash
}

func deriveOpenAISessionHashes(sessionID string) (currentHash string, legacyHash string) {
	normalized := strings.TrimSpace(sessionID)
	if normalized == "" {
		return "", ""
	}

	currentHash = fmt.Sprintf("%016x", xxhash.Sum64String(normalized))
	sum := sha256.Sum256([]byte(normalized))
	legacyHash = hex.EncodeToString(sum[:])
	return currentHash, legacyHash
}

func withOpenAILegacySessionHash(ctx context.Context, legacyHash string) context.Context {
	if ctx == nil {
		return nil
	}
	trimmed := strings.TrimSpace(legacyHash)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, openAILegacySessionHashKey, trimmed)
}

func openAILegacySessionHashFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(openAILegacySessionHashKey).(string)
	return strings.TrimSpace(value)
}

func attachOpenAILegacySessionHashToGin(c *gin.Context, legacyHash string) {
	if c == nil || c.Request == nil {
		return
	}
	c.Request = c.Request.WithContext(withOpenAILegacySessionHash(c.Request.Context(), legacyHash))
}

func (s *OpenAIGatewayService) openAISessionHashReadOldFallbackEnabled() bool {
	if s == nil || s.cfg == nil {
		return true
	}
	return s.cfg.Gateway.OpenAIWS.SessionHashReadOldFallback
}

func (s *OpenAIGatewayService) openAISessionHashDualWriteOldEnabled() bool {
	if s == nil || s.cfg == nil {
		return true
	}
	return s.cfg.Gateway.OpenAIWS.SessionHashDualWriteOld
}

func (s *OpenAIGatewayService) openAISessionCacheKey(sessionHash string) string {
	normalized := strings.TrimSpace(sessionHash)
	if normalized == "" {
		return ""
	}
	return "openai:" + normalized
}

func (s *OpenAIGatewayService) openAILegacySessionCacheKey(ctx context.Context, sessionHash string) string {
	return s.openAILegacySessionCacheKeyFromHash(openAILegacySessionHashFromContext(ctx), sessionHash)
}

func (s *OpenAIGatewayService) openAILegacySessionCacheKeyFromHash(legacyHash string, sessionHash string) string {
	legacyHash = strings.TrimSpace(legacyHash)
	if legacyHash == "" {
		return ""
	}
	legacyKey := "openai:" + legacyHash
	if legacyKey == s.openAISessionCacheKey(sessionHash) {
		return ""
	}
	return legacyKey
}

func (s *OpenAIGatewayService) openAIStickyLegacyTTL(ttl time.Duration) time.Duration {
	legacyTTL := ttl
	if legacyTTL <= 0 {
		legacyTTL = openaiStickySessionTTL
	}
	if legacyTTL > 10*time.Minute {
		return 10 * time.Minute
	}
	return legacyTTL
}

// Revisioned bindings are part of active admission semantics. Requests in
// off/shadow (including rollout misses pinned as off) must keep using the
// legacy scalar cache contract even when the concrete Redis cache happens to
// implement the optional revisioned capability.
func (s *OpenAIGatewayService) useRevisionedOpenAIStickyBindings(ctx context.Context) bool {
	policy, pinned := openAIAdmissionPolicyFromContext(ctx)
	return s != nil && pinned &&
		policy.Mode == OpenAIAdmissionPolicyModeActive &&
		s.supportsRevisionedOpenAIStickyBindings()
}

func (s *OpenAIGatewayService) getStickySessionAccountID(ctx context.Context, groupID *int64, sessionHash string) (int64, error) {
	if s == nil || s.cache == nil {
		return 0, nil
	}

	primaryKey := s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return 0, nil
	}
	if s.useRevisionedOpenAIStickyBindings(ctx) {
		store := s.cache.(StickySessionBindingCache)
		binding, bindingErr := store.GetSessionBinding(ctx, derefGroupID(groupID), primaryKey)
		if bindingErr == nil && binding.Valid() {
			return binding.AccountID, nil
		}
		if bindingErr != nil && !errors.Is(bindingErr, ErrStickySessionNotFound) {
			return 0, bindingErr
		}
	}

	accountID, err := s.cache.GetSessionAccountID(ctx, derefGroupID(groupID), primaryKey)
	if err == nil && accountID > 0 {
		return accountID, nil
	}
	if !s.openAISessionHashReadOldFallbackEnabled() {
		return accountID, err
	}

	legacyKey := s.openAILegacySessionCacheKey(ctx, sessionHash)
	if legacyKey == "" {
		return accountID, err
	}

	openAIStickyLegacyReadFallbackTotal.Add(1)
	if s.useRevisionedOpenAIStickyBindings(ctx) {
		store := s.cache.(StickySessionBindingCache)
		legacyBinding, legacyBindingErr := store.GetSessionBinding(ctx, derefGroupID(groupID), legacyKey)
		if legacyBindingErr == nil && legacyBinding.Valid() {
			openAIStickyLegacyReadFallbackHit.Add(1)
			return legacyBinding.AccountID, nil
		}
		if legacyBindingErr != nil && !errors.Is(legacyBindingErr, ErrStickySessionNotFound) {
			return 0, legacyBindingErr
		}
	}
	legacyAccountID, legacyErr := s.cache.GetSessionAccountID(ctx, derefGroupID(groupID), legacyKey)
	if legacyErr == nil && legacyAccountID > 0 {
		openAIStickyLegacyReadFallbackHit.Add(1)
		return legacyAccountID, nil
	}
	return accountID, err
}

func (s *OpenAIGatewayService) setStickySessionAccountID(ctx context.Context, groupID *int64, sessionHash string, accountID int64, ttl time.Duration) error {
	if openAIStickyMutationDeferred(ctx) {
		return nil
	}
	if s == nil || s.cache == nil || accountID <= 0 {
		return nil
	}
	primaryKey := s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return nil
	}

	if s.useRevisionedOpenAIStickyBindings(ctx) {
		store := s.cache.(StickySessionBindingCache)
		if err := setRevisionedStickySessionAccountID(ctx, store, derefGroupID(groupID), primaryKey, accountID, ttl); err != nil {
			return err
		}
	} else {
		if err := s.cache.SetSessionAccountID(ctx, derefGroupID(groupID), primaryKey, accountID, ttl); err != nil {
			return err
		}
	}

	if !s.openAISessionHashDualWriteOldEnabled() {
		return nil
	}
	legacyKey := s.openAILegacySessionCacheKey(ctx, sessionHash)
	if legacyKey == "" {
		return nil
	}
	legacyTTL := s.openAIStickyLegacyTTL(ttl)
	if s.useRevisionedOpenAIStickyBindings(ctx) {
		store := s.cache.(StickySessionBindingCache)
		if err := setRevisionedStickySessionAccountID(ctx, store, derefGroupID(groupID), legacyKey, accountID, legacyTTL); err != nil {
			return err
		}
	} else if err := s.cache.SetSessionAccountID(ctx, derefGroupID(groupID), legacyKey, accountID, legacyTTL); err != nil {
		return err
	}
	openAIStickyLegacyDualWriteTotal.Add(1)
	return nil
}

func (s *OpenAIGatewayService) refreshStickySessionTTL(ctx context.Context, groupID *int64, sessionHash string, ttl time.Duration) error {
	if openAIStickyMutationDeferred(ctx) {
		return nil
	}
	if s == nil || s.cache == nil {
		return nil
	}
	primaryKey := s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return nil
	}

	var err error
	if s.useRevisionedOpenAIStickyBindings(ctx) {
		err = refreshRevisionedStickySessionTTL(ctx, s.cache, derefGroupID(groupID), primaryKey, ttl)
	} else {
		err = s.cache.RefreshSessionTTL(ctx, derefGroupID(groupID), primaryKey, ttl)
	}
	if !s.openAISessionHashReadOldFallbackEnabled() && !s.openAISessionHashDualWriteOldEnabled() {
		return err
	}

	legacyKey := s.openAILegacySessionCacheKey(ctx, sessionHash)
	if legacyKey != "" {
		if s.useRevisionedOpenAIStickyBindings(ctx) {
			_ = refreshRevisionedStickySessionTTL(ctx, s.cache, derefGroupID(groupID), legacyKey, s.openAIStickyLegacyTTL(ttl))
		} else {
			_ = s.cache.RefreshSessionTTL(ctx, derefGroupID(groupID), legacyKey, s.openAIStickyLegacyTTL(ttl))
		}
	}
	return err
}

func (s *OpenAIGatewayService) deleteStickySessionAccountID(ctx context.Context, groupID *int64, sessionHash string) error {
	if s == nil || s.cache == nil {
		return nil
	}
	if openAIStickyMutationDeferred(ctx) {
		return nil
	}
	primaryKey := s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return nil
	}

	var err error
	if s.useRevisionedOpenAIStickyBindings(ctx) {
		err = deleteRevisionedStickySessionAccountID(ctx, s.cache, derefGroupID(groupID), primaryKey)
	} else {
		err = s.cache.DeleteSessionAccountID(ctx, derefGroupID(groupID), primaryKey)
	}
	if !s.openAISessionHashReadOldFallbackEnabled() && !s.openAISessionHashDualWriteOldEnabled() {
		return err
	}

	legacyKey := s.openAILegacySessionCacheKey(ctx, sessionHash)
	if legacyKey != "" {
		if s.useRevisionedOpenAIStickyBindings(ctx) {
			_ = deleteRevisionedStickySessionAccountID(ctx, s.cache, derefGroupID(groupID), legacyKey)
		} else {
			_ = s.cache.DeleteSessionAccountID(ctx, derefGroupID(groupID), legacyKey)
		}
	}
	return err
}
