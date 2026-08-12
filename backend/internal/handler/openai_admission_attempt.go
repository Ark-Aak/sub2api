package handler

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
)

type openAIAdmissionAttemptLifecycle struct {
	ctx            context.Context
	startedAt      time.Time
	terminalMu     sync.Mutex
	semanticMu     sync.Mutex
	semanticOutput atomic.Bool
	semanticTTFT   atomic.Int64
	leaseState     *service.OpenAIAttemptLeaseState
	finished       atomic.Bool
	onStop         func()
	onSemantic     func(service.OpenAIFirstSemanticOutput)
	onTerminal     func(*service.OpenAIForwardResult, error)
	onAbandon      func(error)
}

type openAIStickyCommitOutcome struct {
	mutation service.StickySessionBindingMutation
}

type openAIAdmissionTerminalOutcome struct {
	Known   bool
	Success bool
}

func openAIAdmissionAttemptOutcome(
	ctx context.Context,
	result *service.OpenAIForwardResult,
	forwardErr error,
) openAIAdmissionTerminalOutcome {
	success, known := service.OpenAIAccountScheduleOutcome(ctx, result, forwardErr)
	return openAIAdmissionTerminalOutcome{Known: known, Success: success}
}

func openAIAdmissionAttemptSucceeded(result *service.OpenAIForwardResult, forwardErr error) bool {
	// This helper is used only to synthesize missing downstream-delivery
	// evidence for buffered HTTP responses. A terminal upstream result may still
	// be authoritative for account health when the client write fails, but that
	// failed write must never be treated as semantic output delivered.
	return forwardErr == nil && result != nil && result.SucceededForScheduling()
}

func openAIAdmissionProbeSucceeded(success bool, ttft *time.Duration, absoluteTTFTMS int) bool {
	if !success || ttft == nil {
		return false
	}
	return absoluteTTFTMS <= 0 || ttft.Milliseconds() < int64(absoluteTTFTMS)
}

func openAIAdmissionShouldRecordStickyCacheUsage(
	mode string,
	success bool,
	result *service.OpenAIForwardResult,
) bool {
	return mode == service.OpenAIAdmissionPolicyModeActive &&
		success && result != nil && result.Usage.InputTokens > 0 &&
		result.Usage.HasCacheReadInputTelemetry()
}

func openAIAdmissionHealthSampleAfterColdFilter(
	success bool,
	observedTTFT *time.Duration,
	coldSampleConsumed bool,
) (record bool, ttft *time.Duration) {
	if !coldSampleConsumed {
		return true, observedTTFT
	}
	if success {
		return false, nil
	}
	return true, nil
}

func openAIAdmissionTerminalBindingRevision(
	ctx context.Context,
	intent *service.OpenAIStickyBindingIntent,
	commitDone <-chan openAIStickyCommitOutcome,
	semanticOutput bool,
) (int64, bool) {
	if intent == nil || !semanticOutput {
		return 0, false
	}
	switch intent.Kind {
	case service.OpenAIStickyBindingRefresh, service.OpenAIStickyBindingInitialize, service.OpenAIStickyBindingMigrate:
		if commitDone == nil {
			return 0, false
		}
		if ctx == nil {
			ctx = context.Background()
		}
		select {
		case outcome, ok := <-commitDone:
			if !ok {
				return 0, false
			}
			if intent.Kind == service.OpenAIStickyBindingRefresh {
				if !outcome.mutation.Applied || outcome.mutation.Current != intent.Expected {
					return 0, false
				}
			} else if intent.Kind == service.OpenAIStickyBindingInitialize {
				if !outcome.mutation.Applied || !outcome.mutation.Current.Valid() ||
					outcome.mutation.Current.AccountID != intent.TargetID {
					return 0, false
				}
			} else if !service.OpenAIStickyBindingMutationReachedMigrationTarget(intent, outcome.mutation) {
				return 0, false
			}
			return outcome.mutation.Current.Revision, true
		case <-ctx.Done():
			return 0, false
		}
	default:
		return 0, false
	}
}

func (h *OpenAIGatewayHandler) prepareOpenAIAdmissionAttempt(
	parent context.Context,
	selection *service.AccountSelectionResult,
	account *service.Account,
	reqLog *zap.Logger,
) *openAIAdmissionAttemptLifecycle {
	if parent == nil {
		parent = context.Background()
	}
	lifecycle := &openAIAdmissionAttemptLifecycle{
		ctx:        parent,
		startedAt:  time.Now(),
		leaseState: service.NewOpenAIAttemptLeaseState(),
		onStop:     func() {},
		onTerminal: func(*service.OpenAIForwardResult, error) {},
		onAbandon:  func(error) {},
	}
	lifecycle.ctx, _ = service.WithOpenAIUpstreamAttemptOutcomeTracker(lifecycle.ctx)
	if h == nil || h.gatewayService == nil || selection == nil || account == nil {
		return lifecycle
	}

	var groupID *int64
	stableKey := ""
	if selection.Admission != nil {
		if selection.Admission.HasGroupID {
			value := selection.Admission.GroupID
			groupID = &value
		}
		stableKey = selection.Admission.SessionHash
	}
	policy := h.gatewayService.EffectiveOpenAIAdmissionPolicy(parent, groupID, stableKey)
	if policy.Mode == service.OpenAIAdmissionPolicyModeOff {
		return lifecycle
	}
	active := policy.Mode == service.OpenAIAdmissionPolicyModeActive
	policyFingerprint := service.OpenAIAdmissionPolicyFingerprint(policy)
	cohort := service.OpenAIAccountHealthCohort(selection, account)
	var stickyCommitDone chan openAIStickyCommitOutcome
	if active && selection.StickyMutationDeferred && selection.StickyIntent != nil {
		stickyCommitDone = make(chan openAIStickyCommitOutcome, 1)
	}
	stopProbeRenewal := func() {}
	var lease *service.ManagedUpstreamAccountSlotLease
	var userLease *service.ManagedUserSlotLease
	if active {
		// Active admission owns the upstream attempt after routing. Strip only the
		// downstream request cancellation here, then layer renewable lease loss on
		// top so a lost slot can still fail closed before semantic output.
		lifecycle.ctx = service.WithOpenAIAdmissionUpstreamContext(context.WithoutCancel(parent))
		if selection.HealthProbe != nil {
			lifecycle.ctx, stopProbeRenewal = h.gatewayService.BindOpenAIAccountHealthProbeRenewal(
				lifecycle.ctx,
				selection.HealthProbe,
				policy,
				lifecycle.leaseState,
			)
		}
		lease = selection.UpstreamLease
		userLease = service.ManagedUserSlotLeaseFromContext(parent)
	}
	stopCallbacks := make([]func(), 0, 2)
	bindLease := func(bind func(context.Context) (context.Context, func())) {
		var stop func()
		lifecycle.ctx, stop = bind(lifecycle.ctx)
		if stop != nil {
			stopCallbacks = append(stopCallbacks, stop)
		}
	}
	if userLease != nil {
		bindLease(func(parent context.Context) (context.Context, func()) {
			return userLease.BindAttemptContextWithState(parent, lifecycle.leaseState)
		})
	}
	if lease != nil {
		bindLease(func(parent context.Context) (context.Context, func()) {
			return lease.BindAttemptContextWithState(parent, lifecycle.leaseState)
		})
	}
	lifecycle.onStop = func() {
		for index := len(stopCallbacks) - 1; index >= 0; index-- {
			stopCallbacks[index]()
		}
	}

	lifecycle.onSemantic = func(output service.OpenAIFirstSemanticOutput) {
		lifecycle.leaseState.MarkSemanticOutputDelivered()
		if !lifecycle.leaseState.SemanticOutputDelivered() {
			return
		}
		// Serialize the complete semantic transition with terminal claiming. A
		// published boolean before TTFT/terminal-hold setup lets Finish observe a
		// partial state and release the account lease underneath the sticky CAS.
		lifecycle.semanticMu.Lock()
		defer lifecycle.semanticMu.Unlock()
		if lifecycle.finished.Load() || lifecycle.semanticOutput.Load() {
			return
		}
		ttft := output.TTFT
		if ttft < 0 {
			ttft = 0
		}
		lifecycle.semanticTTFT.Store(int64(ttft))
		lifecycle.semanticOutput.Store(true)
		if !active {
			return
		}
		if userLease != nil {
			userLease.MarkSemanticOutputDelivered()
		}
		if lease != nil {
			lease.MarkSemanticOutputDelivered()
		}
		done := func() {}
		if lease != nil {
			var held bool
			done, held = lease.HoldForTerminalWork()
			if !held {
				if stickyCommitDone != nil {
					stickyCommitDone <- openAIStickyCommitOutcome{}
					close(stickyCommitDone)
				}
				return
			}
		}
		openAIAdmissionBookkeeping.submit(func() {
			defer done()
			outcome := openAIStickyCommitOutcome{}
			if stickyCommitDone != nil {
				defer func() {
					stickyCommitDone <- outcome
					close(stickyCommitDone)
				}()
			}
			timeout := time.Duration(policy.Lease.OperationTimeoutMS) * time.Millisecond
			if timeout <= 0 {
				timeout = 500 * time.Millisecond
			}
			opCtx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()

			if !selection.StickyMutationDeferred || selection.StickyIntent == nil {
				return
			}
			if !h.gatewayService.OpenAIAdmissionPolicyMatches(opCtx, policyFingerprint) {
				if reqLog != nil {
					reqLog.Debug("openai.sticky_commit_policy_changed", zap.Int64("account_id", account.ID))
				}
				return
			}
			currentPolicy := h.gatewayService.OpenAIAdmissionPolicySnapshot(opCtx)
			if currentPolicy.Mode != service.OpenAIAdmissionPolicyModeEnforce {
				return
			}
			if account.Concurrency > 0 {
				if lease == nil || !lease.ValidForHeldTerminalWork(account.ID) {
					if reqLog != nil {
						reqLog.Warn("openai.sticky_commit_missing_account_lease", zap.Int64("account_id", account.ID))
					}
					return
				}
				owned, err := lease.ConfirmOwnership(opCtx)
				if err != nil || !owned {
					if reqLog != nil {
						reqLog.Warn("openai.sticky_commit_account_lease_unconfirmed", zap.Int64("account_id", account.ID), zap.Error(err))
					}
					return
				}
			}
			mutation, err := h.gatewayService.CommitOpenAIStickyBindingIntent(opCtx, selection.StickyIntent)
			outcome.mutation = mutation
			if err != nil {
				if reqLog != nil {
					reqLog.Warn("openai.sticky_commit_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
				return
			}
			if reqLog != nil && !mutation.Applied {
				reqLog.Debug("openai.sticky_commit_cas_conflict", zap.Int64("account_id", account.ID))
			}
		})
	}
	lifecycle.onTerminal = func(result *service.OpenAIForwardResult, forwardErr error) {
		stopProbeRenewal()
		outcome := openAIAdmissionAttemptOutcome(lifecycle.ctx, result, forwardErr)
		success := outcome.Known && outcome.Success
		var observedTTFT *time.Duration
		if lifecycle.semanticOutput.Load() {
			value := time.Duration(lifecycle.semanticTTFT.Load())
			observedTTFT = &value
		}
		probeSuccess := openAIAdmissionProbeSucceeded(success, observedTTFT, policy.Sticky.AbsoluteTTFTMS)
		healthProbe := selection.HealthProbe
		recordStickyCacheUsage := openAIAdmissionShouldRecordStickyCacheUsage(policy.Mode, success, result)
		openAIAdmissionBookkeeping.submit(func() {
			timeout := time.Duration(policy.Lease.OperationTimeoutMS) * time.Millisecond
			if timeout <= 0 {
				timeout = 500 * time.Millisecond
			}
			opCtx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			// Half-open recovery is independent of cold-cache sample filtering. Complete
			// it first with the observed TTFT so migration bookkeeping cannot turn a
			// healthy probe into a timeout or false failure.
			if outcome.Known {
				if err := h.gatewayService.CompleteOpenAIAccountHealthProbe(opCtx, healthProbe, probeSuccess, policy); err != nil && reqLog != nil {
					reqLog.Debug("openai.account_health_probe_complete_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			} else if healthProbe != nil {
				h.gatewayService.CancelOpenAIAccountHealthProbe(opCtx, healthProbe, policy)
			}
			recordHealthSample, healthTTFT := openAIAdmissionHealthSampleAfterColdFilter(success, observedTTFT, false)
			recordHealthSample = recordHealthSample && outcome.Known
			bindingRevision := int64(0)
			bindingReached := false
			intent := selection.StickyIntent
			needsBindingRevision := intent != nil && lifecycle.semanticOutput.Load() &&
				(intent.Kind != service.OpenAIStickyBindingInitialize || recordStickyCacheUsage)
			if needsBindingRevision {
				bindingRevision, bindingReached = openAIAdmissionTerminalBindingRevision(opCtx, intent, stickyCommitDone, true)
			}
			if bindingReached && intent.Kind != service.OpenAIStickyBindingInitialize {
				consumed, err := h.gatewayService.ConsumeOpenAIStickyColdMigrationSample(opCtx, selection, bindingRevision, policy)
				if err != nil {
					if reqLog != nil {
						reqLog.Debug("openai.sticky_cold_sample_consume_failed", zap.Int64("account_id", account.ID), zap.Error(err))
					}
				} else if consumed {
					recordHealthSample, healthTTFT = openAIAdmissionHealthSampleAfterColdFilter(success, observedTTFT, true)
				}
			}
			if recordHealthSample {
				if err := h.gatewayService.RecordOpenAIAccountHealth(opCtx, account.ID, cohort, success, healthTTFT, policy); err != nil && reqLog != nil {
					reqLog.Debug("openai.account_health_record_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}
			// Cache telemetry belongs to the active revisioned binding generation.
			// Shadow deliberately does not write this state: it has no authoritative
			// binding revision and could otherwise pollute a later active ABA generation.
			if recordStickyCacheUsage && bindingReached {
				if err := h.gatewayService.RecordOpenAIStickyCacheUsage(opCtx, selection, bindingRevision, result.Usage.InputTokens, result.Usage.CacheReadInputTokens, policy); err != nil && reqLog != nil {
					reqLog.Debug("openai.sticky_cache_usage_record_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}
		})
	}
	lifecycle.onAbandon = func(error) {
		stopProbeRenewal()
		if active && selection.HealthProbe != nil {
			h.gatewayService.CancelOpenAIAccountHealthProbe(parent, selection.HealthProbe, policy)
		}
	}
	lifecycle.ctx = service.WithOpenAIFirstSemanticOutputState(lifecycle.ctx, lifecycle.leaseState, lifecycle.onSemantic)
	return lifecycle
}

func (l *openAIAdmissionAttemptLifecycle) Context() context.Context {
	if l == nil || l.ctx == nil {
		return context.Background()
	}
	return l.ctx
}

func (l *openAIAdmissionAttemptLifecycle) SemanticDelivered(ttft time.Duration) {
	if l == nil {
		return
	}
	service.NotifyOpenAIFirstSemanticOutput(l.Context(), ttft)
}

func (l *openAIAdmissionAttemptLifecycle) finishClaimed(result *service.OpenAIForwardResult, forwardErr error) {
	if l.onStop != nil {
		defer l.onStop()
	}
	if l.onTerminal != nil {
		l.onTerminal(result, forwardErr)
	}
}

func (l *openAIAdmissionAttemptLifecycle) abandonClaimed(cause error) {
	if l.onStop != nil {
		defer l.onStop()
	}
	if l.onAbandon != nil {
		l.onAbandon(cause)
	}
}

// claimTerminal serializes Finish/Abandon and waits for any semantic callback
// that already started to finish publishing TTFT and acquiring terminal work.
// prepare runs before the terminal seal so HTTP-only delivery evidence can
// synchronously enter the same semantic callback.
func (l *openAIAdmissionAttemptLifecycle) claimTerminalState(prepare func()) (claimed bool, downstreamOutputDelivered bool) {
	if l == nil {
		return false, false
	}
	l.terminalMu.Lock()
	defer l.terminalMu.Unlock()
	if l.finished.Load() {
		return false, false
	}
	if prepare != nil {
		prepare()
	}
	if l.leaseState != nil {
		l.leaseState.SealSemanticOutputDelivery()
	}
	l.semanticMu.Lock()
	downstreamOutputDelivered = l.semanticOutput.Load()
	if !downstreamOutputDelivered && l.leaseState != nil {
		downstreamOutputDelivered = l.leaseState.DownstreamOutputDelivered()
	}
	l.finished.Store(true)
	l.semanticMu.Unlock()
	return true, downstreamOutputDelivered
}

func (l *openAIAdmissionAttemptLifecycle) claimTerminal(prepare func()) bool {
	claimed, _ := l.claimTerminalState(prepare)
	return claimed
}

// Finish is the WebSocket turn terminal. WS adapters provide downstream
// delivery evidence through SemanticDelivered when the semantic frame write
// succeeds, so terminal metadata alone must never synthesize that evidence.
func (l *openAIAdmissionAttemptLifecycle) Finish(result *service.OpenAIForwardResult, forwardErr error) {
	if !l.claimTerminal(nil) {
		return
	}
	l.finishClaimed(result, forwardErr)
}

// FinishWithDeliveryEvidence preserves the HTTP forwarding contract. Some
// adapters only expose first-token timing at terminal, so the handler may use
// its downstream write result as the missing delivery proof.
func (l *openAIAdmissionAttemptLifecycle) FinishWithDeliveryEvidence(
	result *service.OpenAIForwardResult,
	forwardErr error,
	wroteSemanticResponse bool,
) {
	if !l.claimTerminal(l.deliveryEvidencePrepare(result, forwardErr, wroteSemanticResponse)) {
		return
	}
	l.finishClaimed(result, forwardErr)
}

func (l *openAIAdmissionAttemptLifecycle) deliveryEvidencePrepare(
	result *service.OpenAIForwardResult,
	forwardErr error,
	wroteSemanticResponse bool,
) func() {
	terminalSucceeded := openAIAdmissionAttemptSucceeded(result, forwardErr)
	allowTerminalDeliveryFallback := result != nil && !result.Stream
	return func() {
		if !l.semanticOutput.Load() && terminalSucceeded && wroteSemanticResponse && allowTerminalDeliveryFallback && result.FirstTokenMs != nil {
			service.NotifyOpenAIFirstSemanticOutput(l.ctx, time.Duration(*result.FirstTokenMs)*time.Millisecond)
		}
		if !l.semanticOutput.Load() && terminalSucceeded && wroteSemanticResponse && allowTerminalDeliveryFallback {
			service.NotifyOpenAIFirstSemanticOutput(l.ctx, time.Since(l.startedAt))
		}
	}
}

func (l *openAIAdmissionAttemptLifecycle) admissionCapacityLossCause(forwardErr error) error {
	if l != nil {
		if cause := context.Cause(l.Context()); service.IsOpenAIAdmissionCapacityLoss(cause) {
			return cause
		}
	}
	if service.IsOpenAIAdmissionCapacityLoss(forwardErr) {
		return forwardErr
	}
	return nil
}

// FinishHTTPWithDeliveryEvidence is the HTTP/SSE terminal boundary for one
// admission attempt. A managed ownership loss that wins before the first
// semantic downstream write abandons health/sticky terminal work and is
// converted into bounded failover. Once semantic output is delivered, the
// ordinary terminal path remains authoritative so upstream drain and billing
// semantics are unchanged.
func (l *openAIAdmissionAttemptLifecycle) FinishHTTPWithDeliveryEvidence(
	result *service.OpenAIForwardResult,
	forwardErr error,
	wroteSemanticResponse bool,
) error {
	claimed, downstreamOutputDelivered := l.claimTerminalState(l.deliveryEvidencePrepare(result, forwardErr, wroteSemanticResponse))
	if !claimed {
		return forwardErr
	}
	capacityCause := l.admissionCapacityLossCause(forwardErr)
	if capacityCause != nil && !downstreamOutputDelivered {
		l.abandonClaimed(capacityCause)
		if failoverErr := service.NewOpenAIAdmissionCapacityFailoverError(capacityCause); failoverErr != nil {
			return failoverErr
		}
	}
	l.finishClaimed(result, forwardErr)
	return forwardErr
}

// Abandon ends a locally rejected or never-started attempt without recording
// an account failure. It still stops lease/probe watchers and returns any
// half-open health permit to the circuit.
func (l *openAIAdmissionAttemptLifecycle) Abandon(cause error) {
	if !l.claimTerminal(nil) {
		return
	}
	l.abandonClaimed(cause)
}
