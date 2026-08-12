package service

import (
	"context"
	"errors"
	"time"
)

const (
	OpenAIAccountHealthCircuitClosed   = "closed"
	OpenAIAccountHealthCircuitOpen     = "open"
	OpenAIAccountHealthCircuitHalfOpen = "half_open"
)

var (
	ErrOpenAIAccountHealthCircuitInvalid = errors.New("openai account health circuit input invalid")
	ErrOpenAIAccountHealthCircuitCorrupt = errors.New("openai account health circuit state corrupt")
)

// OpenAIAccountHealthCircuitState is the authoritative cross-process circuit
// for one account/cohort pair. TrippedRevision prevents concurrent requests
// evaluating the same sample window from repeatedly increasing the backoff.
type OpenAIAccountHealthCircuitState struct {
	AccountID               int64
	Cohort                  string
	Phase                   string
	OpenCount               int
	TrippedRevision         int64
	CooldownUntilUnixMilli  int64
	ProbeToken              string
	ProbeStartedAtUnixMilli int64
	ProbeExpiresAtUnixMilli int64
}

func (s OpenAIAccountHealthCircuitState) Valid() bool {
	if s.AccountID <= 0 || s.Cohort == "" || s.OpenCount < 0 || s.TrippedRevision < 0 {
		return false
	}
	switch s.Phase {
	case OpenAIAccountHealthCircuitClosed:
		return s.OpenCount == 0 && s.ProbeToken == ""
	case OpenAIAccountHealthCircuitOpen:
		return s.OpenCount > 0 && s.CooldownUntilUnixMilli > 0 && s.ProbeToken == ""
	case OpenAIAccountHealthCircuitHalfOpen:
		return s.OpenCount > 0 && s.ProbeToken != "" && s.ProbeStartedAtUnixMilli > 0 && s.ProbeExpiresAtUnixMilli >= s.ProbeStartedAtUnixMilli
	default:
		return false
	}
}

// OpenAIAccountHealthProbe is an ownership token for the single request
// admitted while a circuit is half open.
type OpenAIAccountHealthProbe struct {
	AccountID int64
	Cohort    string
	Token     string
}

func (p *OpenAIAccountHealthProbe) Valid() bool {
	return p != nil && p.AccountID > 0 && p.Cohort != "" && p.Token != ""
}

// OpenAIAccountHealthCircuitStore is optional. Implementations must make every
// transition atomic across application instances.
type OpenAIAccountHealthCircuitStore interface {
	GetOpenAIAccountHealthCircuit(ctx context.Context, accountID int64, cohort string) (OpenAIAccountHealthCircuitState, error)
	TripOpenAIAccountHealthCircuit(ctx context.Context, accountID int64, cohort string, healthRevision int64, baseCooldown, maxCooldown, ttl time.Duration) (OpenAIAccountHealthCircuitState, error)
	TryAcquireOpenAIAccountHealthProbe(ctx context.Context, accountID int64, cohort, token string, probeTTL, stateTTL time.Duration) (OpenAIAccountHealthCircuitState, bool, error)
	CompleteOpenAIAccountHealthProbe(ctx context.Context, probe OpenAIAccountHealthProbe, success bool, baseCooldown, maxCooldown, stateTTL time.Duration) (OpenAIAccountHealthCircuitState, bool, error)
	CancelOpenAIAccountHealthProbe(ctx context.Context, probe OpenAIAccountHealthProbe, stateTTL time.Duration) (bool, error)
}

// OpenAIAccountHealthProbeRenewalStore is optional so alternate health stores
// keep their existing contract. Renewal must be owner checked and must never
// revive a probe after its token has expired or been replaced.
type OpenAIAccountHealthProbeRenewalStore interface {
	RenewOpenAIAccountHealthProbe(ctx context.Context, probe OpenAIAccountHealthProbe, probeTTL, stateTTL time.Duration) (bool, error)
}
