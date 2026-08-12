package service

import (
	"context"
	"errors"
	"time"
)

var (
	ErrOpenAIStickyMigrationInvalid       = errors.New("openai sticky migration input invalid")
	ErrOpenAIStickyMigrationNotFound      = errors.New("openai sticky migration state not found")
	ErrOpenAIStickyMigrationCorrupt       = errors.New("openai sticky migration state corrupt")
	ErrOpenAIStickyMigrationSourceChanged = errors.New("openai sticky migration source changed")
)

type OpenAIStickyPreferredBackupClaim struct {
	WinnerID      int64
	StateRevision int64
}

// OpenAIStickyMigrationState keeps the small amount of per-session routing
// memory that cannot be reconstructed from the current sticky scalar alone.
type OpenAIStickyMigrationState struct {
	Revision                      int64
	BindingRevision               int64
	CurrentAccountID              int64
	HealthCohort                  string
	PreviousAccountID             int64
	PreferredSourceAccountID      int64
	PreferredBackupAccountID      int64
	MigratedAtUnixMilli           int64
	ResidenceUntilUnixMilli       int64
	MigrationCooldownUntilMilli   int64
	PreferredBackupUntilMilli     int64
	LastInputTokens               int64
	LastCachedTokens              int64
	CacheObservedAtUnixMilli      int64
	CacheTelemetryPendingUntilMS  int64
	ColdMigrationSamplesRemaining int64
}

func (s OpenAIStickyMigrationState) Valid() bool {
	return s.Revision > 0 && s.BindingRevision > 0 && s.CurrentAccountID > 0 && s.PreviousAccountID >= 0 &&
		s.PreferredSourceAccountID >= 0 && s.PreferredBackupAccountID >= 0 &&
		s.MigratedAtUnixMilli >= 0 && s.ResidenceUntilUnixMilli >= 0 &&
		s.MigrationCooldownUntilMilli >= 0 && s.PreferredBackupUntilMilli >= 0 &&
		s.LastInputTokens >= 0 && s.LastCachedTokens >= 0 && s.CacheObservedAtUnixMilli >= 0 &&
		s.CacheTelemetryPendingUntilMS >= 0 &&
		s.ColdMigrationSamplesRemaining >= 0
}

func (s OpenAIStickyMigrationState) CacheHitRate() float64 {
	if s.LastInputTokens <= 0 || s.LastCachedTokens <= 0 {
		return 0
	}
	cached := s.LastCachedTokens
	if cached > s.LastInputTokens {
		cached = s.LastInputTokens
	}
	return float64(cached) / float64(s.LastInputTokens)
}

type OpenAIStickyMigrationStore interface {
	GetOpenAIStickyMigrationState(ctx context.Context, groupID int64, sessionHash string) (OpenAIStickyMigrationState, error)
	RecordOpenAIStickyBindingTransition(ctx context.Context, groupID int64, sessionHash string, previousAccountID, currentAccountID, bindingRevision int64, healthCohort string, coldMigrationSamplesToSkip int, cacheTelemetryPending, residence, cooldown, stableBackupTTL, stateTTL time.Duration) (OpenAIStickyMigrationState, error)
	ConsumeOpenAIStickyColdMigrationSample(ctx context.Context, groupID int64, sessionHash string, currentAccountID, bindingRevision int64, healthCohort string, stateTTL time.Duration) (bool, error)
	RecordOpenAIStickyCacheUsage(ctx context.Context, groupID int64, sessionHash string, currentAccountID, bindingRevision int64, healthCohort string, inputTokens, cachedTokens int64, stateTTL time.Duration) (OpenAIStickyMigrationState, error)
	ClaimOpenAIStickyPreferredBackup(ctx context.Context, groupID int64, sessionHash string, sourceAccountID, proposedBackupAccountID int64, stableBackupTTL, stateTTL time.Duration) (int64, error)
}

// OpenAIStickyMigrationClaimStore exposes the revisioned claim operations used
// by the scheduler to coordinate one stable backup before any account slot is
// acquired. Replacement is a CAS reserved for a hard-invalid winner; ordinary
// capacity pressure must keep waiting on the existing winner. A positive
// expectedSourceBindingRevision rejects stale/ABA source generations; zero is
// reserved for compatibility with legacy stores that have no revision token.
type OpenAIStickyMigrationClaimStore interface {
	ClaimOpenAIStickyPreferredBackupState(ctx context.Context, groupID int64, sessionHash string, sourceAccountID, expectedSourceBindingRevision, proposedBackupAccountID int64, stableBackupTTL, stateTTL time.Duration) (OpenAIStickyPreferredBackupClaim, error)
	ReplaceOpenAIStickyPreferredBackup(ctx context.Context, groupID int64, sessionHash string, sourceAccountID, expectedSourceBindingRevision, expectedBackupAccountID, expectedStateRevision, proposedBackupAccountID int64, stableBackupTTL, stateTTL time.Duration) (OpenAIStickyPreferredBackupClaim, bool, error)
}
