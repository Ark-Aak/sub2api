package service

import (
	"context"
	"fmt"
	"sync"
	"time"
)

var ErrOpenAIFirstSemanticOutputDeliveryRejected = fmt.Errorf("openai semantic output delivery rejected: %w", context.Canceled)

type openAIFirstSemanticOutputContextKey struct{}

// OpenAIAttemptLeaseState is the shared linearization point used by every
// renewable lease owned by one upstream attempt. Lease loss synchronously arms
// a fence but never waits for an in-flight downstream write: the last writer to
// finish decides whether visible output won or the precise loss cancellation
// must be committed.
type OpenAIAttemptLeaseState struct {
	mu               sync.Mutex
	cond             *sync.Cond
	downstreamOutput bool
	semanticOutput   bool
	semanticInFlight int
	lossRequested    bool
	lossCommitted    bool
	lossCancel       func()
	terminalSealed   bool
}

func NewOpenAIAttemptLeaseState() *OpenAIAttemptLeaseState {
	state := &OpenAIAttemptLeaseState{}
	state.cond = sync.NewCond(&state.mu)
	return state
}

func (s *OpenAIAttemptLeaseState) MarkSemanticOutputDelivered() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	if (s.lossRequested || s.terminalSealed) && !s.downstreamOutput {
		s.mu.Unlock()
		return false
	}
	changed := !s.semanticOutput
	s.downstreamOutput = true
	s.semanticOutput = true
	s.lossCancel = nil
	if s.cond != nil {
		s.cond.Broadcast()
	}
	s.mu.Unlock()
	return changed
}

func (s *OpenAIAttemptLeaseState) SemanticOutputDelivered() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	delivered := s.semanticOutput
	s.mu.Unlock()
	return delivered
}

// DownstreamOutputDelivered reports whether any final-response header/body or
// semantic event has reached the client. Partial and error responses participate
// in the lease-loss fence without being promoted to semantic TTFT/sticky evidence.
func (s *OpenAIAttemptLeaseState) DownstreamOutputDelivered() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	delivered := s.downstreamOutput
	s.mu.Unlock()
	return delivered
}

func (s *OpenAIAttemptLeaseState) beginOutputDelivery(semantic bool) (func(bool, func()), bool) {
	if s == nil {
		return func(bool, func()) {}, false
	}
	s.mu.Lock()
	// A lease-loss watcher already waiting on an armed first write has not won
	// yet. New writers must wait for that write to decide the attempt: success
	// opens the drain path, while failure commits cancellation with its precise
	// cause before this gate rejects them.
	for s.lossRequested && !s.downstreamOutput && !s.lossCommitted && !s.terminalSealed {
		if s.cond == nil {
			s.cond = sync.NewCond(&s.mu)
		}
		s.cond.Wait()
	}
	if s.terminalSealed || s.lossCommitted {
		s.mu.Unlock()
		return func(bool, func()) {}, false
	}
	s.semanticInFlight++
	s.mu.Unlock()
	var once sync.Once
	return func(delivered bool, notify func()) {
		once.Do(func() {
			s.mu.Lock()
			if delivered {
				s.downstreamOutput = true
				s.lossCancel = nil
				if semantic {
					s.semanticOutput = true
				}
				if s.cond != nil {
					s.cond.Broadcast()
				}
			}
			s.mu.Unlock()

			// Keep semanticInFlight set until the observer has completed its
			// attempt-local publication (TTFT, lease marks, terminal hold). This
			// lets terminal sealing wait for the complete transition, not merely
			// the downstream write result.
			defer func() {
				s.mu.Lock()
				if s.semanticInFlight > 0 {
					s.semanticInFlight--
				}
				s.commitPendingLossLocked()
				if s.cond != nil {
					s.cond.Broadcast()
				}
				s.mu.Unlock()
			}()
			if delivered && semantic && notify != nil {
				notify()
			}
		})
	}, true
}

// commitPendingLossLocked resolves an armed loss after the final in-flight
// output gate fails. The callback runs before the mutex is released so every
// rejected late writer observes the exact context cancellation cause.
func (s *OpenAIAttemptLeaseState) commitPendingLossLocked() {
	if s == nil || !s.lossRequested || s.lossCommitted || s.terminalSealed || s.downstreamOutput || s.semanticInFlight > 0 {
		return
	}
	s.lossCommitted = true
	cancel := s.lossCancel
	s.lossCancel = nil
	if cancel != nil {
		cancel()
	}
}

// SealSemanticOutputDelivery prevents new downstream writes from starting and
// waits for every already-armed final/semantic write and observer callback to
// resolve. Terminal handlers use this before publishing their final snapshot.
func (s *OpenAIAttemptLeaseState) SealSemanticOutputDelivery() {
	if s == nil {
		return
	}
	s.mu.Lock()
	// A loss request that already fenced semantic writers must finish its
	// in-flight-write decision before terminal sealing can claim the attempt.
	// Otherwise the seal could overtake a waiting loss after the first write
	// eventually fails and incorrectly publish an upstream terminal outcome.
	for s.lossRequested && !s.downstreamOutput && !s.lossCommitted {
		if s.cond == nil {
			s.cond = sync.NewCond(&s.mu)
		}
		s.cond.Wait()
	}
	s.terminalSealed = true
	if s.cond != nil {
		s.cond.Broadcast()
	}
	for s.semanticInFlight > 0 {
		if s.cond == nil {
			break
		}
		s.cond.Wait()
	}
	s.mu.Unlock()
}

// RequestCancelIfOutputMissing synchronously arms lease loss without waiting
// for an in-flight downstream write. If no write is armed, cancellation is
// committed before this method returns. Otherwise the last writer's finish
// closure either publishes downstream output or invokes cancel while holding
// the same linearization mutex.
func (s *OpenAIAttemptLeaseState) RequestCancelIfOutputMissing(cancel func()) {
	if cancel == nil {
		return
	}
	if s == nil {
		cancel()
		return
	}
	s.mu.Lock()
	if s.terminalSealed || s.downstreamOutput || s.lossRequested {
		s.mu.Unlock()
		return
	}
	// Fence out downstream writes that have not started yet. Writes already in
	// flight retain priority without blocking the lease notifier: a successful
	// one publishes output; the last failed one commits this stored cancellation.
	s.lossRequested = true
	s.lossCancel = cancel
	s.commitPendingLossLocked()
	if s.cond != nil {
		s.cond.Broadcast()
	}
	s.mu.Unlock()
}

// CancelIfSemanticOutputMissing is retained for existing lease adapters. Its
// behavior is intentionally non-blocking while an output write is in flight.
func (s *OpenAIAttemptLeaseState) CancelIfSemanticOutputMissing(cancel func()) {
	s.RequestCancelIfOutputMissing(cancel)
}

// OpenAIFirstSemanticOutput records the first complete semantic event that was
// successfully flushed to the downstream client. Keepalives and lifecycle-only
// events do not trigger it.
type OpenAIFirstSemanticOutput struct {
	TTFT        time.Duration
	DeliveredAt time.Time
}

type openAIFirstSemanticOutputObserver struct {
	once  sync.Once
	fn    func(OpenAIFirstSemanticOutput)
	state *OpenAIAttemptLeaseState
}

// WithOpenAIFirstSemanticOutputCallback installs one attempt-local callback.
// The observer is retained by context.WithoutCancel when Forward detaches the
// upstream request after a client disconnect.
func WithOpenAIFirstSemanticOutputCallback(ctx context.Context, fn func(OpenAIFirstSemanticOutput)) context.Context {
	return WithOpenAIFirstSemanticOutputState(ctx, NewOpenAIAttemptLeaseState(), fn)
}

// WithOpenAIFirstSemanticOutputState installs a callback backed by the same
// attempt state observed by user and account lease-loss watchers.
func WithOpenAIFirstSemanticOutputState(
	ctx context.Context,
	state *OpenAIAttemptLeaseState,
	fn func(OpenAIFirstSemanticOutput),
) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	if state == nil {
		state = NewOpenAIAttemptLeaseState()
	}
	return context.WithValue(ctx, openAIFirstSemanticOutputContextKey{}, &openAIFirstSemanticOutputObserver{fn: fn, state: state})
}

// TryBeginOpenAIFirstSemanticOutputDelivery atomically gates a semantic write
// against lease-loss/terminal sealing. Callers must skip the actual downstream
// write when allowed is false. When allowed is true, finish must be called
// exactly once with the complete write/flush result.
func TryBeginOpenAIFirstSemanticOutputDelivery(ctx context.Context, ttft time.Duration) (finish func(delivered bool), allowed bool) {
	return tryBeginOpenAIOutputDelivery(ctx, ttft, true)
}

// TryBeginOpenAIFinalOutputDelivery gates a complete non-streaming response
// against lease loss without treating an error response as semantic model
// output. A successful upstream result may promote the delivery to semantic
// evidence later at the HTTP terminal boundary.
func TryBeginOpenAIFinalOutputDelivery(ctx context.Context) (finish func(delivered bool), allowed bool) {
	return tryBeginOpenAIOutputDelivery(ctx, 0, false)
}

func tryBeginOpenAIOutputDelivery(ctx context.Context, ttft time.Duration, semantic bool) (finish func(delivered bool), allowed bool) {
	if ctx != nil && ctx.Err() != nil {
		return func(bool) {}, false
	}
	if ctx == nil {
		return func(bool) {}, true
	}
	observer, _ := ctx.Value(openAIFirstSemanticOutputContextKey{}).(*openAIFirstSemanticOutputObserver)
	if observer == nil || observer.fn == nil {
		return func(bool) {}, true
	}
	finishState, started := observer.state.beginOutputDelivery(semantic)
	if !started {
		return func(bool) {}, false
	}
	// A non-lease parent cancellation can race the state transition. Roll back
	// the in-flight marker before returning so a watcher cannot wait forever.
	if ctx.Err() != nil {
		finishState(false, nil)
		return func(bool) {}, false
	}
	var once sync.Once
	return func(delivered bool) {
		once.Do(func() {
			if !delivered {
				finishState(false, nil)
				return
			}
			if !semantic {
				finishState(true, nil)
				return
			}
			if ttft < 0 {
				ttft = 0
			}
			finishState(true, func() {
				observer.once.Do(func() {
					observer.fn(OpenAIFirstSemanticOutput{TTFT: ttft, DeliveredAt: time.Now()})
				})
			})
		})
	}, true
}

// BeginOpenAIFirstSemanticOutputDelivery is retained for notification-only
// callers. Code that performs downstream I/O must use TryBegin and honor its
// allowed result before writing.
func BeginOpenAIFirstSemanticOutputDelivery(ctx context.Context, ttft time.Duration) func(delivered bool) {
	finish, _ := TryBeginOpenAIFirstSemanticOutputDelivery(ctx, ttft)
	return finish
}

func openAIFirstSemanticOutputDeliveryRejectedError(ctx context.Context) error {
	if ctx != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return ErrOpenAIFirstSemanticOutputDeliveryRejected
}

// writeOpenAISemantic serializes lease-loss cancellation with one downstream
// semantic write. The write is considered delivered only when the entire
// caller-supplied write/flush operation succeeds.
func writeOpenAISemantic(ctx context.Context, ttft time.Duration, write func() error) error {
	finish, allowed := TryBeginOpenAIFirstSemanticOutputDelivery(ctx, ttft)
	return writeOpenAIOutput(ctx, finish, allowed, write)
}

// writeOpenAIFinalOutput serializes a complete non-streaming response write
// with lease loss. It fences retries after any delivered final response while
// leaving semantic TTFT/sticky publication to the successful HTTP terminal.
func writeOpenAIFinalOutput(ctx context.Context, write func() error) error {
	finish, allowed := TryBeginOpenAIFinalOutputDelivery(ctx)
	return writeOpenAIOutput(ctx, finish, allowed, write)
}

func writeOpenAIOutput(ctx context.Context, finish func(bool), allowed bool, write func() error) error {
	if !allowed {
		return openAIFirstSemanticOutputDeliveryRejectedError(ctx)
	}
	delivered := false
	defer func() { finish(delivered) }()
	if write == nil {
		return nil
	}
	if err := write(); err != nil {
		return WrapOpenAIDownstreamWriteError("write_client", err)
	}
	delivered = true
	return nil
}

func notifyOpenAIFirstSemanticOutput(ctx context.Context, ttft time.Duration) {
	finish, allowed := TryBeginOpenAIFirstSemanticOutputDelivery(ctx, ttft)
	if allowed {
		finish(true)
	}
}

// NotifyOpenAIFirstSemanticOutput lets protocol adapters that only expose
// their first-token timing at Forward completion participate in the same
// once-only semantic-output lifecycle.
func NotifyOpenAIFirstSemanticOutput(ctx context.Context, ttft time.Duration) {
	notifyOpenAIFirstSemanticOutput(ctx, ttft)
}
