package service

import (
	"context"
	"errors"
	"time"
)

var (
	ErrOpenAIAccountHealthInvalid     = errors.New("openai account health input invalid")
	ErrOpenAIAccountHealthNotFound    = errors.New("openai account health not found")
	ErrOpenAIAccountHealthCorrupt     = errors.New("openai account health state corrupt")
	ErrOpenAIAccountHealthCohortLimit = errors.New("openai account health cohort limit reached")
)

// OpenAIAccountHealthSample is one terminal upstream outcome. TTFTMS is nil
// when no semantic output was observed, which keeps failures before first
// output distinct from a measured zero-millisecond response.
type OpenAIAccountHealthSample struct {
	ObservedAtUnixMilli int64  `json:"observed_at_unix_ms"`
	Success             bool   `json:"success"`
	TTFTMS              *int64 `json:"ttft_ms,omitempty"`
}

func (s OpenAIAccountHealthSample) Valid() bool {
	return s.ObservedAtUnixMilli > 0 && (s.TTFTMS == nil || *s.TTFTMS >= 0)
}

// OpenAIAccountHealthState versions the bounded sample window. Revision and
// UpdatedAtUnixMilli change atomically with every appended sample.
type OpenAIAccountHealthState struct {
	Revision           int64 `json:"revision"`
	UpdatedAtUnixMilli int64 `json:"updated_at_unix_ms"`
}

// OpenAIAccountHealthWindow is scoped by account and a scheduler-defined
// cohort (for example a model family plus endpoint class). Samples are ordered
// oldest to newest.
type OpenAIAccountHealthWindow struct {
	AccountID int64
	Cohort    string
	State     OpenAIAccountHealthState
	Samples   []OpenAIAccountHealthSample
}

// OpenAIAccountHealthStore is an optional narrow Redis capability. Recording
// a sample, trimming the window, advancing state, refreshing TTL, and reading
// the resulting snapshot are one atomic operation.
type OpenAIAccountHealthStore interface {
	RecordOpenAIAccountHealthSample(ctx context.Context, accountID int64, cohort string, sample OpenAIAccountHealthSample, maxSamples int, ttl time.Duration) (OpenAIAccountHealthWindow, error)
	GetOpenAIAccountHealthWindow(ctx context.Context, accountID int64, cohort string) (OpenAIAccountHealthWindow, error)
	DeleteOpenAIAccountHealthWindow(ctx context.Context, accountID int64, cohort string) error
}

// OpenAIAccountHealthBatchStore collapses peer-health reads into one Redis
// round-trip. Missing windows are omitted from the returned map.
type OpenAIAccountHealthBatchStore interface {
	GetOpenAIAccountHealthWindows(ctx context.Context, accountIDs []int64, cohort string) (map[int64]OpenAIAccountHealthWindow, error)
}
