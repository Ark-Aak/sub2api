package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
)

// OpenAIUpstreamAttemptOutcome is deliberately tri-state. A downstream/client
// transport failure must not be converted into an upstream account failure
// merely because Forward returned an error after the upstream had already
// reached (or was still draining toward) its terminal state.
type OpenAIUpstreamAttemptOutcome uint32

const (
	OpenAIUpstreamAttemptOutcomeUnknown OpenAIUpstreamAttemptOutcome = iota
	OpenAIUpstreamAttemptOutcomeSucceeded
	OpenAIUpstreamAttemptOutcomeFailed
)

type openAIUpstreamAttemptOutcomeContextKey struct{}

// OpenAIUpstreamAttemptOutcomeTracker is attempt-local and safe for the HTTP
// drain goroutine and the handler terminal callback to access concurrently.
// The first explicit terminal observation wins; later local/downstream errors
// cannot overwrite it.
type OpenAIUpstreamAttemptOutcomeTracker struct {
	value atomic.Uint32
}

func WithOpenAIUpstreamAttemptOutcomeTracker(ctx context.Context) (context.Context, *OpenAIUpstreamAttemptOutcomeTracker) {
	if ctx == nil {
		ctx = context.Background()
	}
	tracker := &OpenAIUpstreamAttemptOutcomeTracker{}
	return context.WithValue(ctx, openAIUpstreamAttemptOutcomeContextKey{}, tracker), tracker
}

func OpenAIUpstreamAttemptOutcomeFromContext(ctx context.Context) OpenAIUpstreamAttemptOutcome {
	if ctx == nil {
		return OpenAIUpstreamAttemptOutcomeUnknown
	}
	tracker, _ := ctx.Value(openAIUpstreamAttemptOutcomeContextKey{}).(*OpenAIUpstreamAttemptOutcomeTracker)
	if tracker == nil {
		return OpenAIUpstreamAttemptOutcomeUnknown
	}
	return tracker.Outcome()
}

func (t *OpenAIUpstreamAttemptOutcomeTracker) Outcome() OpenAIUpstreamAttemptOutcome {
	if t == nil {
		return OpenAIUpstreamAttemptOutcomeUnknown
	}
	return OpenAIUpstreamAttemptOutcome(t.value.Load())
}

func (t *OpenAIUpstreamAttemptOutcomeTracker) mark(outcome OpenAIUpstreamAttemptOutcome) bool {
	if t == nil || outcome == OpenAIUpstreamAttemptOutcomeUnknown {
		return false
	}
	return t.value.CompareAndSwap(uint32(OpenAIUpstreamAttemptOutcomeUnknown), uint32(outcome))
}

func MarkOpenAIUpstreamAttemptSucceeded(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	tracker, _ := ctx.Value(openAIUpstreamAttemptOutcomeContextKey{}).(*OpenAIUpstreamAttemptOutcomeTracker)
	return tracker.mark(OpenAIUpstreamAttemptOutcomeSucceeded)
}

func MarkOpenAIUpstreamAttemptFailed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	tracker, _ := ctx.Value(openAIUpstreamAttemptOutcomeContextKey{}).(*OpenAIUpstreamAttemptOutcomeTracker)
	return tracker.mark(OpenAIUpstreamAttemptOutcomeFailed)
}

// OpenAIDownstreamWriteError attributes a completed output operation to the
// client/downstream side. It is intentionally not a scheduler-health failure.
// Upstream terminal state, when known, is carried independently by the outcome
// tracker above.
type OpenAIDownstreamWriteError struct {
	Stage string
	Cause error
}

func (e *OpenAIDownstreamWriteError) Error() string {
	if e == nil {
		return ""
	}
	stage := strings.TrimSpace(e.Stage)
	if stage == "" {
		stage = "write_client"
	}
	if e.Cause == nil {
		return fmt.Sprintf("openai downstream %s failed", stage)
	}
	return fmt.Sprintf("openai downstream %s failed: %v", stage, e.Cause)
}

func (e *OpenAIDownstreamWriteError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *OpenAIDownstreamWriteError) ShouldReportAccountScheduleFailure() bool { return false }

func WrapOpenAIDownstreamWriteError(stage string, err error) error {
	if err == nil {
		return nil
	}
	var existing *OpenAIDownstreamWriteError
	if errors.As(err, &existing) {
		return err
	}
	return &OpenAIDownstreamWriteError{Stage: strings.TrimSpace(stage), Cause: err}
}

// ShouldReportOpenAIAccountScheduleFailure centralizes attribution for HTTP
// and WebSocket paths. Errors without explicit attribution retain the legacy
// behavior and are treated as upstream/account failures.
func ShouldReportOpenAIAccountScheduleFailure(err error) bool {
	if err == nil {
		return false
	}
	var attributed interface {
		ShouldReportAccountScheduleFailure() bool
	}
	if errors.As(err, &attributed) {
		return attributed.ShouldReportAccountScheduleFailure()
	}
	return true
}

// OpenAIAccountScheduleOutcome returns whether a handler has authoritative
// upstream evidence and, when it does, whether that evidence is successful.
// A downstream-only exit without a terminal upstream observation is unknown,
// so callers must skip both success and failure feedback for that attempt.
func OpenAIAccountScheduleOutcome(
	ctx context.Context,
	result *OpenAIForwardResult,
	forwardErr error,
) (success bool, known bool) {
	switch OpenAIUpstreamAttemptOutcomeFromContext(ctx) {
	case OpenAIUpstreamAttemptOutcomeSucceeded:
		return true, true
	case OpenAIUpstreamAttemptOutcomeFailed:
		return false, true
	}
	if result != nil && result.OpenAIWSMode && result.UpstreamTerminalEvent != "" {
		return result.SucceededForScheduling(), true
	}
	if forwardErr != nil {
		if !ShouldReportOpenAIAccountScheduleFailure(forwardErr) {
			return false, false
		}
		return false, true
	}
	if result == nil {
		return false, false
	}
	return result.SucceededForScheduling(), true
}

// ResolveOpenAIForwardAttemptOutcome is called at the service boundary after
// an adapter has finished. It records only authoritative evidence: a result,
// an attributable upstream error, or an explicit WS terminal event. A
// downstream-only write error with no result stays unknown.
func ResolveOpenAIForwardAttemptOutcome(ctx context.Context, result *OpenAIForwardResult, forwardErr error) {
	if OpenAIUpstreamAttemptOutcomeFromContext(ctx) != OpenAIUpstreamAttemptOutcomeUnknown {
		return
	}
	if result != nil {
		if result.SucceededForScheduling() {
			MarkOpenAIUpstreamAttemptSucceeded(ctx)
		} else {
			MarkOpenAIUpstreamAttemptFailed(ctx)
		}
		return
	}
	if forwardErr != nil && ShouldReportOpenAIAccountScheduleFailure(forwardErr) {
		MarkOpenAIUpstreamAttemptFailed(ctx)
	}
}
