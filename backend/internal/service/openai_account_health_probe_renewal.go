package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

var ErrOpenAIAccountHealthProbeOwnershipLost = errors.New("openai account health probe ownership lost")

func openAIAccountHealthProbeTTL(policy OpenAIAdmissionPolicySettings) time.Duration {
	ttl := time.Duration(policy.Lease.FailClosedAfterSeconds) * time.Second
	if ttl < 30*time.Second {
		ttl = 30 * time.Second
	}
	return ttl
}

func openAIAccountHealthProbeFailClosedAfter(probeTTL, operationTO time.Duration) time.Duration {
	if probeTTL <= 0 {
		probeTTL = 30 * time.Second
	}
	if operationTO <= 0 {
		operationTO = 500 * time.Millisecond
	}
	// A local confirmation arrives after Redis set the remote expiry. Reserve
	// at least one operation timeout and 10% scheduling/round-trip headroom so
	// persistent errors cancel before another probe can legally take ownership.
	headroom := operationTO
	if minimum := probeTTL / 10; headroom < minimum {
		headroom = minimum
	}
	if headroom >= probeTTL {
		failClosedAfter := probeTTL / 2
		if failClosedAfter <= 0 {
			return probeTTL
		}
		return failClosedAfter
	}
	return probeTTL - headroom
}

// StartOpenAIAccountHealthProbeRenewal keeps the sole half-open permit owned by
// a long upstream attempt. The returned stop function waits for any in-flight
// renewal to finish so completion/cancellation cannot race a stale renewal.
func (s *OpenAIGatewayService) StartOpenAIAccountHealthProbeRenewal(
	probe *OpenAIAccountHealthProbe,
	policy OpenAIAdmissionPolicySettings,
) func() {
	stop, _ := s.startOpenAIAccountHealthProbeRenewal(probe, policy, nil)
	return stop
}

// BindOpenAIAccountHealthProbeRenewal adds half-open ownership loss to an
// attempt context. Loss cancels the attempt only while semantic output is
// still absent; once a complete semantic write reaches the client, the caller
// keeps draining the upstream terminal for billing and health bookkeeping.
func (s *OpenAIGatewayService) BindOpenAIAccountHealthProbeRenewal(
	parent context.Context,
	probe *OpenAIAccountHealthProbe,
	policy OpenAIAdmissionPolicySettings,
	state *OpenAIAttemptLeaseState,
) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	if policy.Mode != OpenAIAdmissionPolicyModeActive || !probe.Valid() {
		return parent, func() {}
	}
	ctx, cancel := context.WithCancelCause(parent)
	stopRenewal, started := s.startOpenAIAccountHealthProbeRenewal(probe, policy, func() {
		if state != nil {
			state.CancelIfSemanticOutputMissing(func() { cancel(ErrOpenAIAccountHealthProbeOwnershipLost) })
			return
		}
		cancel(ErrOpenAIAccountHealthProbeOwnershipLost)
	})
	if !started {
		// Once a selection owns the sole half-open permit, lack of renewable
		// storage support is a safety failure rather than optional telemetry.
		cancel(ErrOpenAIAccountHealthProbeOwnershipLost)
		return ctx, func() { cancel(nil) }
	}

	var stopOnce sync.Once
	return ctx, func() {
		stopOnce.Do(func() {
			stopRenewal()
			cancel(nil)
		})
	}
}

func (s *OpenAIGatewayService) startOpenAIAccountHealthProbeRenewal(
	probe *OpenAIAccountHealthProbe,
	policy OpenAIAdmissionPolicySettings,
	onOwnershipLost func(),
) (func(), bool) {
	if s == nil || s.cache == nil || policy.Mode != OpenAIAdmissionPolicyModeActive || !probe.Valid() {
		return func() {}, false
	}
	store, ok := s.cache.(OpenAIAccountHealthProbeRenewalStore)
	if !ok {
		return func() {}, false
	}

	probeValue := *probe
	probeTTL := openAIAccountHealthProbeTTL(policy)
	renewEvery := probeTTL / 3
	if renewEvery > 10*time.Second {
		renewEvery = 10 * time.Second
	}
	if renewEvery < time.Second {
		renewEvery = time.Second
	}
	operationTO := time.Duration(policy.Lease.OperationTimeoutMS) * time.Millisecond
	if operationTO <= 0 {
		operationTO = 500 * time.Millisecond
	}
	stateTTL := openAIAccountHealthStateTTL(policy)
	return startOpenAIAccountHealthProbeRenewalLoop(
		store,
		probeValue,
		probeTTL,
		stateTTL,
		operationTO,
		renewEvery,
		onOwnershipLost,
	), true
}

func startOpenAIAccountHealthProbeRenewalLoop(
	store OpenAIAccountHealthProbeRenewalStore,
	probeValue OpenAIAccountHealthProbe,
	probeTTL time.Duration,
	stateTTL time.Duration,
	operationTO time.Duration,
	renewEvery time.Duration,
	onOwnershipLost func(),
) func() {
	if store == nil || !probeValue.Valid() {
		return func() {}
	}
	if probeTTL <= 0 {
		probeTTL = 30 * time.Second
	}
	if operationTO <= 0 {
		operationTO = 500 * time.Millisecond
	}
	if renewEvery <= 0 {
		renewEvery = time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		lastConfirmedAt := time.Now()
		failClosedAfter := openAIAccountHealthProbeFailClosedAfter(probeTTL, operationTO)
		failClosedAt := lastConfirmedAt.Add(failClosedAfter)
		ticker := time.NewTicker(renewEvery)
		defer ticker.Stop()
		for {
			remaining := time.Until(failClosedAt)
			if remaining <= 0 {
				logger.L().Error("openai_account_health_probe_renewal_unconfirmed",
					zap.Int64("account_id", probeValue.AccountID),
					zap.String("cohort", probeValue.Cohort),
					zap.Duration("unconfirmed_for", time.Since(lastConfirmedAt)),
				)
				if onOwnershipLost != nil {
					onOwnershipLost()
				}
				return
			}
			failClosedTimer := time.NewTimer(remaining)
			select {
			case <-ctx.Done():
				if !failClosedTimer.Stop() {
					select {
					case <-failClosedTimer.C:
					default:
					}
				}
				return
			case <-failClosedTimer.C:
				logger.L().Error("openai_account_health_probe_renewal_unconfirmed",
					zap.Int64("account_id", probeValue.AccountID),
					zap.String("cohort", probeValue.Cohort),
					zap.Duration("unconfirmed_for", time.Since(lastConfirmedAt)),
				)
				if onOwnershipLost != nil {
					onOwnershipLost()
				}
				return
			case <-ticker.C:
				if !failClosedTimer.Stop() {
					select {
					case <-failClosedTimer.C:
					default:
					}
				}
				opDeadline := time.Now().Add(operationTO)
				if failClosedAt.Before(opDeadline) {
					opDeadline = failClosedAt
				}
				opCtx, opCancel := context.WithDeadline(ctx, opDeadline)
				owned, err := store.RenewOpenAIAccountHealthProbe(opCtx, probeValue, probeTTL, stateTTL)
				opCancel()
				if ctx.Err() != nil {
					return
				}
				if !time.Now().Before(failClosedAt) {
					logger.L().Error("openai_account_health_probe_renewal_unconfirmed",
						zap.Int64("account_id", probeValue.AccountID),
						zap.String("cohort", probeValue.Cohort),
						zap.Duration("unconfirmed_for", time.Since(lastConfirmedAt)),
						zap.Error(err),
					)
					if onOwnershipLost != nil {
						onOwnershipLost()
					}
					return
				}
				if err != nil {
					unconfirmedFor := time.Since(lastConfirmedAt)
					logger.L().Warn("openai_account_health_probe_renew_failed",
						zap.Int64("account_id", probeValue.AccountID),
						zap.String("cohort", probeValue.Cohort),
						zap.Duration("unconfirmed_for", unconfirmedFor),
						zap.Error(err),
					)
					continue
				}
				if !owned {
					logger.L().Warn("openai_account_health_probe_ownership_lost",
						zap.Int64("account_id", probeValue.AccountID),
						zap.String("cohort", probeValue.Cohort),
					)
					if onOwnershipLost != nil {
						onOwnershipLost()
					}
					return
				}
				lastConfirmedAt = time.Now()
				failClosedAt = lastConfirmedAt.Add(failClosedAfter)
			}
		}
	}()

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancel()
			<-done
		})
	}
}
