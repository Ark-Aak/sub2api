package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

type openAIStickyMutationDeferredContextKey struct{}

type OpenAIStickyBindingIntentKind string

const (
	OpenAIStickyBindingInitialize OpenAIStickyBindingIntentKind = "initialize"
	OpenAIStickyBindingRefresh    OpenAIStickyBindingIntentKind = "refresh"
	OpenAIStickyBindingMigrate    OpenAIStickyBindingIntentKind = "migrate"
)

// OpenAIStickyBindingIntent is an immutable optimistic mutation token captured
// before account selection. It is committed only after the first semantic
// output is successfully flushed to the client.
type OpenAIStickyBindingIntent struct {
	Kind              OpenAIStickyBindingIntentKind
	GroupID           int64
	SessionHash       string
	LegacySessionHash string
	HealthCohort      string
	Expected          StickySessionBinding
	TargetID          int64
}

func (i *OpenAIStickyBindingIntent) Valid() bool {
	if i == nil || i.GroupID < 0 || strings.TrimSpace(i.SessionHash) == "" ||
		strings.TrimSpace(i.HealthCohort) == "" || i.TargetID <= 0 {
		return false
	}
	switch i.Kind {
	case OpenAIStickyBindingInitialize:
		return !i.Expected.Valid()
	case OpenAIStickyBindingRefresh:
		return i.Expected.Valid() && i.Expected.AccountID == i.TargetID
	case OpenAIStickyBindingMigrate:
		return i.Expected.Valid() && i.Expected.AccountID != i.TargetID
	default:
		return false
	}
}

// OpenAIStickyBindingAtomicCommit describes the narrow Redis transaction used
// by the gateway cache to update the authoritative binding, its old-hash alias,
// and migration generation together.
type OpenAIStickyBindingAtomicCommit struct {
	Kind                       OpenAIStickyBindingIntentKind
	GroupID                    int64
	SessionCacheKey            string
	LegacySessionCacheKey      string
	Expected                   StickySessionBinding
	TargetID                   int64
	BindingTTL                 time.Duration
	LegacyBindingTTL           time.Duration
	ColdMigrationSamplesToSkip int
	MinimumResidence           time.Duration
	MigrationCooldown          time.Duration
	StableBackupTTL            time.Duration
	CacheTelemetryPending      time.Duration
	MigrationStateTTL          time.Duration
	HealthCohort               string
}

type OpenAIStickyBindingAtomicCommitStore interface {
	CommitOpenAIStickyBindingAtomic(ctx context.Context, commit OpenAIStickyBindingAtomicCommit) (StickySessionBindingMutation, error)
}

// OpenAIStickyBindingMutationReachedMigrationTarget accepts the actual CAS
// winner and the immediate same-target loser. Requiring exactly the next
// revision prevents a delayed A -> B -> ... -> B ABA generation from consuming
// the original migration's cold-sample budget.
func OpenAIStickyBindingMutationReachedMigrationTarget(intent *OpenAIStickyBindingIntent, mutation StickySessionBindingMutation) bool {
	if intent == nil || intent.Kind != OpenAIStickyBindingMigrate || !intent.Valid() ||
		!mutation.Current.Valid() || mutation.Current.AccountID != intent.TargetID {
		return false
	}
	if mutation.Applied {
		return true
	}
	return mutation.Current.Revision == intent.Expected.Revision+1
}

func withOpenAIStickyMutationDeferred(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIStickyMutationDeferredContextKey{}, true)
}

func openAIStickyMutationDeferred(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	deferred, _ := ctx.Value(openAIStickyMutationDeferredContextKey{}).(bool)
	return deferred
}

func (s *OpenAIGatewayService) supportsRevisionedOpenAIStickyBindings() bool {
	if s == nil || s.cache == nil {
		return false
	}
	_, ok := s.cache.(StickySessionBindingCache)
	return ok
}

func (s *OpenAIGatewayService) getRevisionedOpenAIStickyBinding(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
) (StickySessionBinding, bool, error) {
	if !s.supportsRevisionedOpenAIStickyBindings() || strings.TrimSpace(sessionHash) == "" {
		return StickySessionBinding{}, false, nil
	}
	store := s.cache.(StickySessionBindingCache)
	binding, err := store.GetSessionBinding(ctx, derefGroupID(groupID), s.openAISessionCacheKey(sessionHash))
	if errors.Is(err, ErrStickySessionNotFound) {
		return StickySessionBinding{}, false, nil
	}
	if err != nil {
		return StickySessionBinding{}, false, err
	}
	return binding, true, nil
}

func setRevisionedStickySessionAccountID(
	ctx context.Context,
	store StickySessionBindingCache,
	groupID int64,
	cacheKey string,
	accountID int64,
	ttl time.Duration,
) error {
	binding, err := store.GetSessionBinding(ctx, groupID, cacheKey)
	if errors.Is(err, ErrStickySessionNotFound) {
		_, err = store.InitializeSessionBinding(ctx, groupID, cacheKey, accountID, ttl)
		return err
	}
	if err != nil {
		return err
	}
	if binding.AccountID == accountID {
		_, err = store.CompareAndRefreshSessionBinding(ctx, groupID, cacheKey, binding, ttl)
		return err
	}
	_, err = store.CompareAndSwapSessionBinding(ctx, groupID, cacheKey, binding, accountID, ttl)
	return err
}

func setAuthoritativeRevisionedStickySessionAccountID(
	ctx context.Context,
	store StickySessionBindingCache,
	groupID int64,
	cacheKey string,
	accountID int64,
	ttl time.Duration,
) error {
	for attempt := 0; attempt < 4; attempt++ {
		binding, err := store.GetSessionBinding(ctx, groupID, cacheKey)
		var mutation StickySessionBindingMutation
		switch {
		case errors.Is(err, ErrStickySessionNotFound):
			mutation, err = store.InitializeSessionBinding(ctx, groupID, cacheKey, accountID, ttl)
		case err != nil:
			return err
		case binding.AccountID == accountID:
			mutation, err = store.CompareAndRefreshSessionBinding(ctx, groupID, cacheKey, binding, ttl)
		default:
			mutation, err = store.CompareAndSwapSessionBinding(ctx, groupID, cacheKey, binding, accountID, ttl)
		}
		if err != nil {
			return err
		}
		if mutation.Applied && mutation.Current.Valid() && mutation.Current.AccountID == accountID {
			return nil
		}
	}
	return fmt.Errorf("sticky session alias did not converge to account %d", accountID)
}

func refreshRevisionedStickySessionTTL(
	ctx context.Context,
	cache GatewayCache,
	groupID int64,
	cacheKey string,
	ttl time.Duration,
) error {
	store, ok := cache.(StickySessionBindingCache)
	if !ok {
		return cache.RefreshSessionTTL(ctx, groupID, cacheKey, ttl)
	}
	binding, err := store.GetSessionBinding(ctx, groupID, cacheKey)
	if err != nil {
		return err
	}
	_, err = store.CompareAndRefreshSessionBinding(ctx, groupID, cacheKey, binding, ttl)
	return err
}

func deleteRevisionedStickySessionAccountID(
	ctx context.Context,
	cache GatewayCache,
	groupID int64,
	cacheKey string,
) error {
	store, ok := cache.(StickySessionBindingCache)
	if !ok {
		return cache.DeleteSessionAccountID(ctx, groupID, cacheKey)
	}
	binding, err := store.GetSessionBinding(ctx, groupID, cacheKey)
	if errors.Is(err, ErrStickySessionNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = store.CompareAndDeleteSessionBinding(ctx, groupID, cacheKey, binding)
	return err
}

func newOpenAIStickyBindingIntent(
	groupID *int64,
	sessionHash string,
	legacySessionHash string,
	binding StickySessionBinding,
	found bool,
	targetAccountID int64,
	healthCohort string,
) *OpenAIStickyBindingIntent {
	if strings.TrimSpace(sessionHash) == "" || targetAccountID <= 0 {
		return nil
	}
	intent := &OpenAIStickyBindingIntent{
		GroupID:           derefGroupID(groupID),
		SessionHash:       sessionHash,
		LegacySessionHash: strings.TrimSpace(legacySessionHash),
		HealthCohort:      strings.TrimSpace(healthCohort),
		Expected:          binding,
		TargetID:          targetAccountID,
	}
	switch {
	case !found:
		intent.Kind = OpenAIStickyBindingInitialize
	case binding.AccountID == targetAccountID:
		intent.Kind = OpenAIStickyBindingRefresh
	default:
		intent.Kind = OpenAIStickyBindingMigrate
	}
	if !intent.Valid() {
		return nil
	}
	return intent
}

// CommitOpenAIStickyBindingIntent applies a conditional mutation. CAS
// conflicts are normal: another concurrent request won the binding race, so
// the current response continues without overwriting it.
func (s *OpenAIGatewayService) CommitOpenAIStickyBindingIntent(
	ctx context.Context,
	intent *OpenAIStickyBindingIntent,
) (StickySessionBindingMutation, error) {
	if !intent.Valid() || !s.supportsRevisionedOpenAIStickyBindings() {
		return StickySessionBindingMutation{}, nil
	}
	store := s.cache.(StickySessionBindingCache)
	ttl := s.openAIWSSessionStickyTTL()
	cacheKey := s.openAISessionCacheKey(intent.SessionHash)
	policy := s.OpenAIAdmissionPolicySnapshot(ctx)
	legacyCacheKey := ""
	if s.openAISessionHashDualWriteOldEnabled() {
		legacyCacheKey = s.openAILegacySessionCacheKeyFromHash(intent.LegacySessionHash, intent.SessionHash)
	}
	var (
		mutation StickySessionBindingMutation
		err      error
		atomic   bool
	)
	if atomicStore, ok := s.cache.(OpenAIStickyBindingAtomicCommitStore); ok {
		coldMigrationSamplesToSkip := 0
		if intent.Kind == OpenAIStickyBindingMigrate && policy.CacheProtection.Enabled {
			coldMigrationSamplesToSkip = policy.CacheProtection.ColdMigrationSamplesToSkip
		}
		mutation, err = atomicStore.CommitOpenAIStickyBindingAtomic(ctx, OpenAIStickyBindingAtomicCommit{
			Kind:                       intent.Kind,
			GroupID:                    intent.GroupID,
			SessionCacheKey:            cacheKey,
			LegacySessionCacheKey:      legacyCacheKey,
			Expected:                   intent.Expected,
			TargetID:                   intent.TargetID,
			BindingTTL:                 ttl,
			LegacyBindingTTL:           s.openAIStickyLegacyTTL(ttl),
			ColdMigrationSamplesToSkip: coldMigrationSamplesToSkip,
			MinimumResidence:           time.Duration(policy.Migration.MinimumBackupResidenceSeconds) * time.Second,
			MigrationCooldown:          time.Duration(policy.Migration.MigrationCooldownSeconds) * time.Second,
			StableBackupTTL:            time.Duration(policy.Migration.StableBackupTTLSeconds) * time.Second,
			CacheTelemetryPending:      time.Duration(policy.CacheProtection.CacheTelemetryPendingSeconds) * time.Second,
			MigrationStateTTL:          openAIStickyMigrationStateTTL(policy, ttl),
			HealthCohort:               intent.HealthCohort,
		})
		atomic = true
	} else {
		switch intent.Kind {
		case OpenAIStickyBindingInitialize:
			mutation, err = store.InitializeSessionBinding(ctx, intent.GroupID, cacheKey, intent.TargetID, ttl)
		case OpenAIStickyBindingRefresh:
			mutation, err = store.CompareAndRefreshSessionBinding(ctx, intent.GroupID, cacheKey, intent.Expected, ttl)
		case OpenAIStickyBindingMigrate:
			mutation, err = store.CompareAndSwapSessionBinding(ctx, intent.GroupID, cacheKey, intent.Expected, intent.TargetID, ttl)
		default:
			return StickySessionBindingMutation{}, nil
		}
	}
	if err != nil {
		return mutation, err
	}
	if !atomic {
		transitionMutation := mutation
		if !transitionMutation.Applied && OpenAIStickyBindingMutationReachedMigrationTarget(intent, transitionMutation) {
			transitionMutation.Applied = true
			transitionMutation.Previous = intent.Expected
		}
		if transitionMutation.Applied {
			if transitionErr := s.recordOpenAIStickyBindingTransition(ctx, intent, transitionMutation, policy); transitionErr != nil {
				slog.Warn("openai sticky migration state update failed",
					"group_id", intent.GroupID,
					"account_id", intent.TargetID,
					"error", transitionErr)
			}
		}
		if legacyCacheKey != "" && mutation.Current.Valid() && mutation.Current.AccountID == intent.TargetID {
			if mirrorErr := setAuthoritativeRevisionedStickySessionAccountID(ctx, store, intent.GroupID, legacyCacheKey, intent.TargetID, s.openAIStickyLegacyTTL(ttl)); mirrorErr != nil {
				return mutation, mirrorErr
			}
		}
	}
	return mutation, nil
}

// RefreshOpenAIStickyTelemetryPending refreshes the same binding generation at
// first semantic output so cache telemetry remains pending until that attempt's
// terminal usage arrives. The atomic commit path updates the binding TTL,
// cohort, and pending deadline together; CAS loss leaves the newer generation
// untouched.
func (s *OpenAIGatewayService) RefreshOpenAIStickyTelemetryPending(
	ctx context.Context,
	intent *OpenAIStickyBindingIntent,
) (StickySessionBindingMutation, error) {
	if intent == nil || intent.Kind != OpenAIStickyBindingRefresh || !intent.Valid() {
		return StickySessionBindingMutation{}, nil
	}
	return s.CommitOpenAIStickyBindingIntent(ctx, intent)
}

func openAIStickyCommitTimeout(policy OpenAIAdmissionPolicySettings) time.Duration {
	timeout := time.Duration(policy.Lease.OperationTimeoutMS) * time.Millisecond
	if timeout <= 0 || timeout > time.Second {
		return 100 * time.Millisecond
	}
	return timeout
}
