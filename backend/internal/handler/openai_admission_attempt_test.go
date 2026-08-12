package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type admissionAttemptHealthProbeCache struct {
	cancelCalls   atomic.Int32
	completeCalls atomic.Int32
	sawNilContext atomic.Bool
}

func (c *admissionAttemptHealthProbeCache) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	return 0, service.ErrStickySessionNotFound
}

func (c *admissionAttemptHealthProbeCache) SetSessionAccountID(context.Context, int64, string, int64, time.Duration) error {
	return nil
}

func (c *admissionAttemptHealthProbeCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (c *admissionAttemptHealthProbeCache) DeleteSessionAccountID(context.Context, int64, string) error {
	return nil
}

func (c *admissionAttemptHealthProbeCache) GetOpenAIAccountHealthCircuit(
	context.Context,
	int64,
	string,
) (service.OpenAIAccountHealthCircuitState, error) {
	return service.OpenAIAccountHealthCircuitState{}, nil
}

func (c *admissionAttemptHealthProbeCache) TripOpenAIAccountHealthCircuit(
	context.Context,
	int64,
	string,
	int64,
	time.Duration,
	time.Duration,
	time.Duration,
) (service.OpenAIAccountHealthCircuitState, error) {
	return service.OpenAIAccountHealthCircuitState{}, nil
}

func (c *admissionAttemptHealthProbeCache) TryAcquireOpenAIAccountHealthProbe(
	context.Context,
	int64,
	string,
	string,
	time.Duration,
	time.Duration,
) (service.OpenAIAccountHealthCircuitState, bool, error) {
	return service.OpenAIAccountHealthCircuitState{}, false, nil
}

func (c *admissionAttemptHealthProbeCache) CompleteOpenAIAccountHealthProbe(
	ctx context.Context,
	_ service.OpenAIAccountHealthProbe,
	_ bool,
	_ time.Duration,
	_ time.Duration,
	_ time.Duration,
) (service.OpenAIAccountHealthCircuitState, bool, error) {
	c.sawNilContext.Store(c.sawNilContext.Load() || ctx == nil)
	c.completeCalls.Add(1)
	return service.OpenAIAccountHealthCircuitState{}, false, nil
}

func (c *admissionAttemptHealthProbeCache) CancelOpenAIAccountHealthProbe(
	ctx context.Context,
	_ service.OpenAIAccountHealthProbe,
	_ time.Duration,
) (bool, error) {
	c.sawNilContext.Store(c.sawNilContext.Load() || ctx == nil)
	c.cancelCalls.Add(1)
	return true, nil
}

func TestOpenAIAdmissionAttemptFinishOnlyFallsBackToFirstTokenAfterSemanticWrite(t *testing.T) {
	firstTokenMS := 42
	newLifecycle := func(callbacks *atomic.Int32) *openAIAdmissionAttemptLifecycle {
		lifecycle := &openAIAdmissionAttemptLifecycle{
			startedAt: time.Now(),
			onStop:    func() {},
		}
		lifecycle.ctx = service.WithOpenAIFirstSemanticOutputCallback(context.Background(), func(service.OpenAIFirstSemanticOutput) {
			callbacks.Add(1)
		})
		return lifecycle
	}

	var callbacks atomic.Int32
	lifecycle := newLifecycle(&callbacks)
	lifecycle.FinishWithDeliveryEvidence(&service.OpenAIForwardResult{FirstTokenMs: &firstTokenMS}, nil, false)
	require.Zero(t, callbacks.Load(), "an upstream first token is not a delivered semantic response")

	lifecycle = newLifecycle(&callbacks)
	lifecycle.FinishWithDeliveryEvidence(&service.OpenAIForwardResult{FirstTokenMs: &firstTokenMS}, nil, true)
	require.Equal(t, int32(1), callbacks.Load())
	lifecycle.FinishWithDeliveryEvidence(&service.OpenAIForwardResult{FirstTokenMs: &firstTokenMS}, nil, true)
	require.Equal(t, int32(1), callbacks.Load(), "finish must be idempotent")
}

func TestOpenAIAdmissionAttemptFinishWaitsForSemanticPublication(t *testing.T) {
	lifecycle := &openAIAdmissionAttemptLifecycle{
		startedAt:  time.Now(),
		leaseState: service.NewOpenAIAttemptLeaseState(),
		onStop:     func() {},
	}
	semanticEntered := make(chan struct{})
	allowSemanticReturn := make(chan struct{})
	lifecycle.onSemantic = func(output service.OpenAIFirstSemanticOutput) {
		lifecycle.leaseState.MarkSemanticOutputDelivered()
		lifecycle.semanticMu.Lock()
		defer lifecycle.semanticMu.Unlock()
		close(semanticEntered)
		<-allowSemanticReturn
		lifecycle.semanticTTFT.Store(int64(output.TTFT))
		lifecycle.semanticOutput.Store(true)
	}
	terminalObserved := make(chan struct{})
	lifecycle.onTerminal = func(*service.OpenAIForwardResult, error) {
		close(terminalObserved)
	}
	lifecycle.ctx = service.WithOpenAIFirstSemanticOutputState(
		context.Background(),
		lifecycle.leaseState,
		lifecycle.onSemantic,
	)

	finishSemantic, allowed := service.TryBeginOpenAIFirstSemanticOutputDelivery(lifecycle.ctx, 12*time.Millisecond)
	require.True(t, allowed)
	semanticDone := make(chan struct{})
	go func() {
		finishSemantic(true)
		close(semanticDone)
	}()
	select {
	case <-semanticEntered:
	case <-time.After(time.Second):
		t.Fatal("semantic publication did not start")
	}

	finishDone := make(chan struct{})
	go func() {
		lifecycle.Finish(&service.OpenAIForwardResult{}, nil)
		close(finishDone)
	}()
	select {
	case <-terminalObserved:
		t.Fatal("terminal callback ran before semantic publication completed")
	case <-time.After(50 * time.Millisecond):
	}

	close(allowSemanticReturn)
	select {
	case <-semanticDone:
	case <-time.After(time.Second):
		t.Fatal("semantic publication did not complete")
	}
	select {
	case <-finishDone:
	case <-time.After(time.Second):
		t.Fatal("Finish did not resume after semantic publication")
	}
	require.True(t, lifecycle.semanticOutput.Load())
	require.Equal(t, int64(12*time.Millisecond), lifecycle.semanticTTFT.Load())

	var lateWrites atomic.Int32
	finishLate, allowed := service.TryBeginOpenAIFirstSemanticOutputDelivery(lifecycle.ctx, time.Millisecond)
	if allowed {
		lateWrites.Add(1)
		finishLate(true)
	}
	require.False(t, allowed)
	require.Zero(t, lateWrites.Load())
}

func TestOpenAIAdmissionAttemptSucceededUsesTerminalOutcome(t *testing.T) {
	require.False(t, openAIAdmissionAttemptSucceeded(nil, nil))
	require.True(t, openAIAdmissionAttemptSucceeded(&service.OpenAIForwardResult{}, nil))
	require.False(t, openAIAdmissionAttemptSucceeded(
		&service.OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.failed"},
		nil,
	))
	require.False(t, openAIAdmissionAttemptSucceeded(
		&service.OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.completed"},
		errors.New("stream failed after first semantic output"),
	))
}

func TestOpenAIAdmissionAttemptOutcomeDoesNotBlameDownstreamWriteFailure(t *testing.T) {
	ctx, _ := service.WithOpenAIUpstreamAttemptOutcomeTracker(context.Background())
	downstreamErr := service.WrapOpenAIDownstreamWriteError("write_client", io.ErrClosedPipe)

	outcome := openAIAdmissionAttemptOutcome(ctx, nil, downstreamErr)
	require.False(t, outcome.Known)
	require.False(t, outcome.Success)

	service.MarkOpenAIUpstreamAttemptSucceeded(ctx)
	outcome = openAIAdmissionAttemptOutcome(ctx, nil, downstreamErr)
	require.True(t, outcome.Known)
	require.True(t, outcome.Success)
}

func TestOpenAIAdmissionProbeUsesObservedTTFTBeforeColdSampleFiltering(t *testing.T) {
	fast := 500 * time.Millisecond
	slow := 9 * time.Second
	require.True(t, openAIAdmissionProbeSucceeded(true, &fast, 8_000))
	require.False(t, openAIAdmissionProbeSucceeded(true, &slow, 8_000))
	require.False(t, openAIAdmissionProbeSucceeded(false, &fast, 8_000))
	require.False(t, openAIAdmissionProbeSucceeded(true, nil, 8_000))
}

func TestOpenAIAdmissionStickyCacheTelemetryModes(t *testing.T) {
	result := &service.OpenAIForwardResult{}
	result.Usage.InputTokens = 4_096
	result.Usage.CacheReadInputTokensPresent = true

	require.False(t, openAIAdmissionShouldRecordStickyCacheUsage(
		service.OpenAIAdmissionPolicyModeShadow,
		true,
		result,
	), "shadow has no authoritative binding revision and must not write active telemetry")
	require.True(t, openAIAdmissionShouldRecordStickyCacheUsage(
		service.OpenAIAdmissionPolicyModeActive,
		true,
		result,
	))
	require.False(t, openAIAdmissionShouldRecordStickyCacheUsage(
		service.OpenAIAdmissionPolicyModeOff,
		true,
		result,
	))
	require.False(t, openAIAdmissionShouldRecordStickyCacheUsage(
		service.OpenAIAdmissionPolicyModeShadow,
		false,
		result,
	))
	require.False(t, openAIAdmissionShouldRecordStickyCacheUsage(
		service.OpenAIAdmissionPolicyModeShadow,
		true,
		&service.OpenAIForwardResult{},
	))

	missingTelemetry := &service.OpenAIForwardResult{}
	missingTelemetry.Usage.InputTokens = 4_096
	require.False(t, openAIAdmissionShouldRecordStickyCacheUsage(
		service.OpenAIAdmissionPolicyModeActive,
		true,
		missingTelemetry,
	), "an endpoint without a cache field must remain unknown")

	explicitZero := &service.OpenAIForwardResult{}
	explicitZero.Usage.InputTokens = 4_096
	explicitZero.Usage.CacheReadInputTokensPresent = true
	require.True(t, openAIAdmissionShouldRecordStickyCacheUsage(
		service.OpenAIAdmissionPolicyModeActive,
		true,
		explicitZero,
	), "an explicit upstream zero is authoritative cold-cache telemetry")
}

func TestOpenAIAdmissionTerminalBindingRevisionRequiresSemanticOutputAndCompletedCAS(t *testing.T) {
	intent := &service.OpenAIStickyBindingIntent{
		Kind:        service.OpenAIStickyBindingMigrate,
		GroupID:     1,
		SessionHash: "session",
		HealthCohort: "openai:responses:gpt-test",
		Expected:    service.StickySessionBinding{AccountID: 10, Revision: 1},
		TargetID:    20,
	}

	revision, eligible := openAIAdmissionTerminalBindingRevision(context.Background(), intent, nil, false)
	require.False(t, eligible)
	require.Zero(t, revision)

	conflict := make(chan openAIStickyCommitOutcome, 1)
	conflict <- openAIStickyCommitOutcome{mutation: service.StickySessionBindingMutation{
		Applied: false,
		Current: service.StickySessionBinding{AccountID: 20, Revision: 2},
	}}
	close(conflict)
	revision, eligible = openAIAdmissionTerminalBindingRevision(context.Background(), intent, conflict, true)
	require.True(t, eligible, "the immediate same-target CAS loser shares the winning migration generation")
	require.Equal(t, int64(2), revision)

	staleSameTarget := make(chan openAIStickyCommitOutcome, 1)
	staleSameTarget <- openAIStickyCommitOutcome{mutation: service.StickySessionBindingMutation{
		Applied: false,
		Current: service.StickySessionBinding{AccountID: 20, Revision: 3},
	}}
	close(staleSameTarget)
	revision, eligible = openAIAdmissionTerminalBindingRevision(context.Background(), intent, staleSameTarget, true)
	require.False(t, eligible, "a later ABA generation must not consume this migration's budget")
	require.Zero(t, revision)

	applied := make(chan openAIStickyCommitOutcome, 1)
	applied <- openAIStickyCommitOutcome{mutation: service.StickySessionBindingMutation{
		Applied: true,
		Current: service.StickySessionBinding{AccountID: 20, Revision: 2},
	}}
	close(applied)
	revision, eligible = openAIAdmissionTerminalBindingRevision(context.Background(), intent, applied, true)
	require.True(t, eligible)
	require.Equal(t, int64(2), revision)
}

func TestOpenAIColdMigrationRefreshUsesSelectionGeneration(t *testing.T) {
	intent := &service.OpenAIStickyBindingIntent{
		Kind:        service.OpenAIStickyBindingRefresh,
		GroupID:     1,
		SessionHash: "session",
		HealthCohort: "openai:responses:gpt-test",
		Expected:    service.StickySessionBinding{AccountID: 20, Revision: 7},
		TargetID:    20,
	}
	revision, eligible := openAIAdmissionTerminalBindingRevision(context.Background(), intent, nil, false)
	require.False(t, eligible, "selection alone is not semantic TTFT evidence")
	require.Zero(t, revision)

	refreshed := make(chan openAIStickyCommitOutcome, 1)
	refreshed <- openAIStickyCommitOutcome{mutation: service.StickySessionBindingMutation{
		Applied:  true,
		Previous: intent.Expected,
		Current:  intent.Expected,
	}}
	close(refreshed)
	revision, eligible = openAIAdmissionTerminalBindingRevision(context.Background(), intent, refreshed, true)
	require.True(t, eligible)
	require.Equal(t, int64(7), revision)
}

func TestOpenAIAdmissionTerminalBindingRevisionInitializeRequiresCASWinner(t *testing.T) {
	intent := &service.OpenAIStickyBindingIntent{
		Kind:        service.OpenAIStickyBindingInitialize,
		GroupID:     1,
		SessionHash: "session",
		HealthCohort: "openai:responses:gpt-test",
		TargetID:    20,
	}

	applied := make(chan openAIStickyCommitOutcome, 1)
	applied <- openAIStickyCommitOutcome{mutation: service.StickySessionBindingMutation{
		Applied: true,
		Current: service.StickySessionBinding{AccountID: 20, Revision: 9},
	}}
	close(applied)
	revision, eligible := openAIAdmissionTerminalBindingRevision(context.Background(), intent, applied, true)
	require.True(t, eligible)
	require.Equal(t, int64(9), revision)

	loser := make(chan openAIStickyCommitOutcome, 1)
	loser <- openAIStickyCommitOutcome{mutation: service.StickySessionBindingMutation{
		Applied: false,
		Current: service.StickySessionBinding{AccountID: 20, Revision: 10},
	}}
	close(loser)
	revision, eligible = openAIAdmissionTerminalBindingRevision(context.Background(), intent, loser, true)
	require.False(t, eligible, "an initialize loser cannot distinguish a same-target race from ABA")
	require.Zero(t, revision)
}

func TestOpenAIAdmissionAttemptCredentialAbandonReturnsHealthProbeWithoutRecordingFailure(t *testing.T) {
	cache := &admissionAttemptHealthProbeCache{}
	gateway := service.NewOpenAIGatewayService(
		nil, nil, nil, nil, nil, nil, cache, nil, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	h := &OpenAIGatewayHandler{gatewayService: gateway}
	policy := *service.DefaultOpenAIAdmissionPolicySettings()
	policy.Mode = service.OpenAIAdmissionPolicyModeActive
	parent := service.WithOpenAIAdmissionPolicySnapshot(context.Background(), policy)
	account := &service.Account{
		ID:          94001,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
	}
	selection := &service.AccountSelectionResult{
		Account: account,
		Admission: &service.OpenAIAdmissionRequirements{
			Platform: service.PlatformOpenAI,
		},
	}
	selection.HealthProbe = &service.OpenAIAccountHealthProbe{
		AccountID: account.ID,
		Cohort:    service.OpenAIAccountHealthCohort(selection, account),
		Token:     "credential-owner",
	}

	lifecycle := h.prepareOpenAIAdmissionAttempt(parent, selection, account, nil)
	lifecycle.Abandon(errors.New("credential unavailable"))
	lifecycle.Abandon(errors.New("duplicate abandon"))

	require.Equal(t, int32(1), cache.cancelCalls.Load())
	require.Zero(t, cache.completeCalls.Load())
	require.False(t, cache.sawNilContext.Load())
}

func TestOpenAIAdmissionAttemptHTTPRecoversCapacityCauseAndAbandonsBeforeOutput(t *testing.T) {
	tests := []struct {
		name  string
		cause error
	}{
		{name: "upstream account lease", cause: service.ErrUpstreamAccountSlotLeaseLost},
		{name: "user lease", cause: service.ErrUserSlotLeaseLost},
		{name: "health probe ownership", cause: service.ErrOpenAIAccountHealthProbeOwnershipLost},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
			leaseState := service.NewOpenAIAttemptLeaseState()

			var terminalCalls atomic.Int32
			var abandonCalls atomic.Int32
			var abandonedCause error
			lifecycle := &openAIAdmissionAttemptLifecycle{
				ctx:        attemptCtx,
				startedAt:  time.Now(),
				leaseState: leaseState,
				onStop:     func() {},
				onTerminal: func(*service.OpenAIForwardResult, error) { terminalCalls.Add(1) },
				onAbandon: func(cause error) {
					abandonCalls.Add(1)
					abandonedCause = cause
				},
			}
			leaseState.CancelIfSemanticOutputMissing(func() { cancelAttempt(test.cause) })

			gotErr := lifecycle.FinishHTTPWithDeliveryEvidence(nil, context.Canceled, false)
			var failoverErr *service.UpstreamFailoverError
			require.ErrorAs(t, gotErr, &failoverErr)
			require.ErrorIs(t, gotErr, test.cause)
			require.True(t, failoverErr.IsOpenAIAdmissionCapacityLoss())
			require.False(t, failoverErr.ShouldReportAccountScheduleFailure())
			require.Equal(t, int32(1), abandonCalls.Load())
			require.Zero(t, terminalCalls.Load())
			require.ErrorIs(t, abandonedCause, test.cause)
		})
	}
}

func TestOpenAIAdmissionAttemptHTTPTerminalSealWinsBeforeCapacityLossCommit(t *testing.T) {
	attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
	leaseState := service.NewOpenAIAttemptLeaseState()
	terminalEntered := make(chan struct{})
	allowTerminalReturn := make(chan struct{})
	var terminalCalls atomic.Int32
	var abandonCalls atomic.Int32
	lifecycle := &openAIAdmissionAttemptLifecycle{
		ctx:        attemptCtx,
		startedAt:  time.Now(),
		leaseState: leaseState,
		onStop:     func() {},
		onTerminal: func(*service.OpenAIForwardResult, error) {
			terminalCalls.Add(1)
			close(terminalEntered)
			<-allowTerminalReturn
		},
		onAbandon: func(error) { abandonCalls.Add(1) },
	}

	finishDone := make(chan error, 1)
	go func() {
		finishDone <- lifecycle.FinishHTTPWithDeliveryEvidence(nil, context.Canceled, false)
	}()
	select {
	case <-terminalEntered:
	case <-time.After(time.Second):
		t.Fatal("HTTP terminal did not seal the attempt")
	}

	var lossCancelCalls atomic.Int32
	leaseState.CancelIfSemanticOutputMissing(func() {
		lossCancelCalls.Add(1)
		cancelAttempt(service.ErrUpstreamAccountSlotLeaseLost)
	})
	require.Zero(t, lossCancelCalls.Load(), "a terminal-sealed attempt must reject a later lease-loss commit")
	require.NoError(t, context.Cause(attemptCtx))

	close(allowTerminalReturn)
	select {
	case gotErr := <-finishDone:
		require.ErrorIs(t, gotErr, context.Canceled)
		var failoverErr *service.UpstreamFailoverError
		require.False(t, errors.As(gotErr, &failoverErr))
	case <-time.After(time.Second):
		t.Fatal("HTTP terminal did not finish")
	}
	require.Equal(t, int32(1), terminalCalls.Load())
	require.Zero(t, abandonCalls.Load())
}

func TestOpenAIAdmissionAttemptHTTPKeepsTerminalPathAfterSemanticOutput(t *testing.T) {
	leaseState := service.NewOpenAIAttemptLeaseState()
	var terminalCalls atomic.Int32
	var abandonCalls atomic.Int32
	lifecycle := &openAIAdmissionAttemptLifecycle{
		startedAt:  time.Now(),
		leaseState: leaseState,
		onStop:     func() {},
		onTerminal: func(*service.OpenAIForwardResult, error) { terminalCalls.Add(1) },
		onAbandon:  func(error) { abandonCalls.Add(1) },
	}
	lifecycle.onSemantic = func(output service.OpenAIFirstSemanticOutput) {
		lifecycle.semanticMu.Lock()
		defer lifecycle.semanticMu.Unlock()
		lifecycle.semanticTTFT.Store(int64(output.TTFT))
		lifecycle.semanticOutput.Store(true)
	}
	lifecycle.ctx = service.WithOpenAIFirstSemanticOutputState(context.Background(), leaseState, lifecycle.onSemantic)

	finishSemantic, allowed := service.TryBeginOpenAIFirstSemanticOutputDelivery(lifecycle.ctx, 15*time.Millisecond)
	require.True(t, allowed)
	finishSemantic(true)

	gotErr := lifecycle.FinishHTTPWithDeliveryEvidence(nil, service.ErrUpstreamAccountSlotLeaseLost, false)
	var failoverErr *service.UpstreamFailoverError
	require.False(t, errors.As(gotErr, &failoverErr))
	require.ErrorIs(t, gotErr, service.ErrUpstreamAccountSlotLeaseLost)
	require.Equal(t, int32(1), terminalCalls.Load())
	require.Zero(t, abandonCalls.Load())
}

func TestOpenAIAdmissionAttemptHTTPFinalOutputWinsPendingLossWithoutSemanticPromotion(t *testing.T) {
	attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
	leaseState := service.NewOpenAIAttemptLeaseState()
	var semanticCalls atomic.Int32
	var terminalCalls atomic.Int32
	var abandonCalls atomic.Int32
	lifecycle := &openAIAdmissionAttemptLifecycle{
		startedAt:  time.Now(),
		leaseState: leaseState,
		onStop:     func() {},
		onTerminal: func(*service.OpenAIForwardResult, error) { terminalCalls.Add(1) },
		onAbandon:  func(error) { abandonCalls.Add(1) },
	}
	lifecycle.ctx = service.WithOpenAIFirstSemanticOutputState(attemptCtx, leaseState, func(service.OpenAIFirstSemanticOutput) {
		semanticCalls.Add(1)
		lifecycle.semanticOutput.Store(true)
	})

	finishFinal, allowed := service.TryBeginOpenAIFinalOutputDelivery(lifecycle.ctx)
	require.True(t, allowed)
	lossDone := make(chan struct{})
	go func() {
		leaseState.RequestCancelIfOutputMissing(func() { cancelAttempt(service.ErrUpstreamAccountSlotLeaseLost) })
		close(lossDone)
	}()
	select {
	case <-lossDone:
	case <-time.After(time.Second):
		t.Fatal("capacity-loss request blocked on an in-flight final write")
	}
	require.NoError(t, context.Cause(attemptCtx))

	finishFinal(true)
	gotErr := lifecycle.FinishHTTPWithDeliveryEvidence(nil, service.ErrUpstreamAccountSlotLeaseLost, false)
	require.ErrorIs(t, gotErr, service.ErrUpstreamAccountSlotLeaseLost)
	require.Equal(t, int32(1), terminalCalls.Load())
	require.Zero(t, abandonCalls.Load())
	require.Zero(t, semanticCalls.Load())
	require.False(t, lifecycle.semanticOutput.Load())
	require.True(t, leaseState.DownstreamOutputDelivered())
	require.False(t, leaseState.SemanticOutputDelivered())
}

func TestOpenAIAdmissionAttemptHTTPFailedFinalWriteCommitsExactPendingLoss(t *testing.T) {
	attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
	leaseState := service.NewOpenAIAttemptLeaseState()
	var terminalCalls atomic.Int32
	var abandonCalls atomic.Int32
	var abandonedCause error
	lifecycle := &openAIAdmissionAttemptLifecycle{
		ctx:        attemptCtx,
		startedAt:  time.Now(),
		leaseState: leaseState,
		onStop:     func() {},
		onTerminal: func(*service.OpenAIForwardResult, error) { terminalCalls.Add(1) },
		onAbandon: func(cause error) {
			abandonCalls.Add(1)
			abandonedCause = cause
		},
	}
	lifecycle.ctx = service.WithOpenAIFirstSemanticOutputState(attemptCtx, leaseState, func(service.OpenAIFirstSemanticOutput) {})

	finishFinal, allowed := service.TryBeginOpenAIFinalOutputDelivery(lifecycle.ctx)
	require.True(t, allowed)
	leaseState.RequestCancelIfOutputMissing(func() { cancelAttempt(service.ErrUserSlotLeaseLost) })
	require.NoError(t, context.Cause(attemptCtx))
	finishFinal(false)
	require.ErrorIs(t, context.Cause(attemptCtx), service.ErrUserSlotLeaseLost)

	gotErr := lifecycle.FinishHTTPWithDeliveryEvidence(nil, errors.New("downstream write failed"), false)
	var failoverErr *service.UpstreamFailoverError
	require.ErrorAs(t, gotErr, &failoverErr)
	require.ErrorIs(t, gotErr, service.ErrUserSlotLeaseLost)
	require.Equal(t, int32(1), abandonCalls.Load())
	require.Zero(t, terminalCalls.Load())
	require.ErrorIs(t, abandonedCause, service.ErrUserSlotLeaseLost)
}

func TestOpenAIAdmissionCapacityFailoverUsesRetryable503WithoutFirstOutputBudget(t *testing.T) {
	failoverErr := service.NewOpenAIAdmissionCapacityFailoverError(service.ErrUpstreamAccountSlotLeaseLost)
	require.NotNil(t, failoverErr)
	require.True(t, openAIForwardMayFailoverAtSize(10, 0, failoverErr), "pre-semantic bytes must not block safe reselection")

	firstOutputSwitches := 0
	require.False(t, openAIFirstOutputFailoverExhausted(failoverErr, &firstOutputSwitches))
	require.Zero(t, firstOutputSwitches, "capacity ownership loss uses the ordinary bounded account-switch budget")

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	h := &OpenAIGatewayHandler{}
	h.handleFailoverExhausted(c, failoverErr, false)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Contains(t, recorder.Body.String(), service.OpenAIAdmissionCapacityLostClientMessage)

	anthropicRecorder := httptest.NewRecorder()
	anthropicContext, _ := gin.CreateTestContext(anthropicRecorder)
	anthropicContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	h.handleAnthropicFailoverExhausted(anthropicContext, failoverErr, false)
	require.Equal(t, http.StatusServiceUnavailable, anthropicRecorder.Code)
	require.Contains(t, anthropicRecorder.Body.String(), service.OpenAIAdmissionCapacityLostClientMessage)
}

var _ service.GatewayCache = (*admissionAttemptHealthProbeCache)(nil)
var _ service.OpenAIAccountHealthCircuitStore = (*admissionAttemptHealthProbeCache)(nil)
