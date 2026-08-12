package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

var ErrUpstreamAccountSlotLeaseLost = errors.New("upstream account slot lease lost")

// ManagedUpstreamAccountSlotLease keeps one account slot owned for the whole
// upstream attempt. Client cancellation does not stop renewal; Release is tied
// to the upstream drain terminal instead.
type ManagedUpstreamAccountSlotLease struct {
	cache UpstreamAccountSlotLeaseCache
	lease UpstreamAccountSlotLease

	renewInterval   time.Duration
	operationTO     time.Duration
	failClosedAfter time.Duration

	semanticOutput atomic.Bool
	lost           atomic.Bool
	lastConfirmed  atomic.Int64

	lossNotifier       leaseLossNotifier
	renewCtx           context.Context
	stopRenew          context.CancelFunc
	stopOnce           sync.Once
	renewDone          chan struct{}
	terminalMu         sync.Mutex
	terminalSealed     bool
	terminalPending    int
	terminalDone       chan struct{}
	releaseStarted     atomic.Bool
	released           atomic.Bool
	terminalWorkMu     sync.RWMutex
	confirmationMu     sync.RWMutex
	confirmationSealed atomic.Bool
	cleanupDeferred    atomic.Bool
	cleanupOnce        sync.Once
}

const managedSlotLeaseReleaseAttempts = 3

func managedSlotLeaseReleaseBackoff(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	return time.Duration(attempt+1) * 25 * time.Millisecond
}

func waitManagedSlotLeaseReleaseRetry(attempt int) {
	timer := time.NewTimer(managedSlotLeaseReleaseBackoff(attempt))
	defer timer.Stop()
	<-timer.C
}

func releaseUpstreamAccountSlotLeaseBounded(
	cache UpstreamAccountSlotLeaseCache,
	lease UpstreamAccountSlotLease,
	operationTO time.Duration,
) error {
	if cache == nil || !lease.Valid() {
		return ErrUpstreamAccountSlotLeaseInvalid
	}
	if operationTO <= 0 {
		operationTO = 500 * time.Millisecond
	}
	var lastErr error
	for attempt := 0; attempt < managedSlotLeaseReleaseAttempts; attempt++ {
		releaseCtx, cancel := context.WithTimeout(context.Background(), operationTO)
		_, err := cache.ReleaseUpstreamAccountSlotLease(releaseCtx, lease)
		cancel()
		if err == nil {
			// removed=false is also authoritative: the exact owner token no
			// longer exists and must not be recreated by a stale renewal.
			return nil
		}
		lastErr = err
		if attempt+1 < managedSlotLeaseReleaseAttempts {
			waitManagedSlotLeaseReleaseRetry(attempt)
		}
	}
	return lastErr
}

func normalizeUpstreamAccountLeaseDurations(settings OpenAIAdmissionLeaseSettings) (time.Duration, time.Duration, time.Duration) {
	renewInterval := time.Duration(settings.RenewIntervalSeconds) * time.Second
	if renewInterval <= 0 {
		renewInterval = 10 * time.Second
	}
	operationTO := time.Duration(settings.OperationTimeoutMS) * time.Millisecond
	if operationTO <= 0 {
		operationTO = 500 * time.Millisecond
	}
	failClosedAfter := time.Duration(settings.FailClosedAfterSeconds) * time.Second
	if failClosedAfter <= renewInterval {
		failClosedAfter = 3 * renewInterval
	}
	return renewInterval, operationTO, failClosedAfter
}

func constrainLeaseDurationsToTTL(
	renewInterval time.Duration,
	operationTO time.Duration,
	failClosedAfter time.Duration,
	ttl time.Duration,
) (time.Duration, time.Duration, time.Duration) {
	if ttl <= 0 {
		return renewInterval, operationTO, failClosedAfter
	}

	// Leave explicit headroom for scheduler jitter and Redis round trips. A
	// renewal that starts before the member TTL but completes after it cannot
	// prove ownership and must not be treated as a healthy lease.
	headroom := ttl / 10
	if headroom > 5*time.Second {
		headroom = 5 * time.Second
	}
	if headroom < 100*time.Millisecond {
		headroom = ttl / 10
	}
	usable := ttl - headroom
	if usable <= 0 {
		usable = ttl
	}

	maxOperationTO := usable / 4
	if maxOperationTO <= 0 {
		maxOperationTO = usable
	}
	if operationTO <= 0 || operationTO > maxOperationTO {
		operationTO = maxOperationTO
	}

	maxRenewInterval := (usable - operationTO) / 3
	if maxRenewInterval <= 0 {
		maxRenewInterval = usable - operationTO
	}
	if maxRenewInterval <= 0 {
		maxRenewInterval = usable
	}
	if renewInterval <= 0 || renewInterval > maxRenewInterval {
		renewInterval = maxRenewInterval
	}

	// The failure window is checked after a renewal attempt finishes. Reserve
	// one complete renewal interval plus its operation timeout before expiry so
	// fail-closed cancellation happens while Redis ownership is still valid.
	maxFailClosed := usable - renewInterval - operationTO
	if maxFailClosed <= 0 {
		maxFailClosed = renewInterval
	}
	if failClosedAfter <= 0 || failClosedAfter > maxFailClosed {
		failClosedAfter = maxFailClosed
	}
	return renewInterval, operationTO, failClosedAfter
}

func (s *ConcurrencyService) AcquireUpstreamAccountSlotLease(
	ctx context.Context,
	accountID int64,
	maxConcurrency int,
	settings OpenAIAdmissionLeaseSettings,
) (*AcquireResult, error) {
	if maxConcurrency <= 0 {
		return &AcquireResult{Acquired: true, ReleaseFunc: func() {}}, nil
	}
	if s == nil || s.cache == nil {
		return nil, errors.New("upstream account slot lease cache is unavailable")
	}
	cache, ok := s.cache.(UpstreamAccountSlotLeaseCache)
	if !ok {
		return nil, errors.New("upstream account slot lease cache is unsupported")
	}
	renewInterval, operationTO, failClosedAfter := normalizeUpstreamAccountLeaseDurations(settings)
	if ttlProvider, ok := cache.(UpstreamAccountSlotLeaseTTLProvider); ok {
		renewInterval, operationTO, failClosedAfter = constrainLeaseDurationsToTTL(
			renewInterval,
			operationTO,
			failClosedAfter,
			ttlProvider.UpstreamAccountSlotLeaseTTL(),
		)
	}
	ownerToken := generateRequestID()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	// Once Redis acquisition starts, detach it from downstream cancellation so
	// a client timeout cannot discard an owner token whose script already ran.
	// The operation remains strictly bounded by the lease operation timeout.
	acquireCtx, cancel := context.WithTimeout(context.Background(), operationTO)
	lease, acquired, err := cache.TryAcquireUpstreamAccountSlotLease(acquireCtx, accountID, maxConcurrency, ownerToken)
	cancel()
	requestedLease := UpstreamAccountSlotLease{AccountID: accountID, OwnerToken: ownerToken}
	if err != nil {
		if cleanupErr := releaseUpstreamAccountSlotLeaseBounded(cache, requestedLease, operationTO); cleanupErr != nil {
			logger.L().Warn("openai_upstream_account_slot_lease_acquire_reconcile_failed",
				zap.Int64("account_id", accountID),
				zap.Error(cleanupErr),
			)
		}
		return &AcquireResult{Acquired: false}, err
	}
	if !acquired {
		return &AcquireResult{Acquired: false}, nil
	}
	// The request token is the sole capability minted by this process. Never
	// trust a cache implementation to substitute another valid-looking owner;
	// doing so could leak the token that the acquire script actually inserted.
	lease = requestedLease
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if cleanupErr := releaseUpstreamAccountSlotLeaseBounded(cache, lease, operationTO); cleanupErr != nil {
				logger.L().Warn("openai_upstream_account_slot_lease_canceled_reconcile_failed",
					zap.Int64("account_id", accountID),
					zap.Error(cleanupErr),
				)
			}
			return nil, ctxErr
		}
	}

	renewCtx, stopRenew := context.WithCancel(context.Background())
	managed := &ManagedUpstreamAccountSlotLease{
		cache:           cache,
		lease:           lease,
		renewInterval:   renewInterval,
		operationTO:     operationTO,
		failClosedAfter: failClosedAfter,
		renewCtx:        renewCtx,
		stopRenew:       stopRenew,
		renewDone:       make(chan struct{}),
	}
	managed.lastConfirmed.Store(time.Now().UnixNano())
	go managed.renewLoop()
	return &AcquireResult{
		Acquired:      true,
		ReleaseFunc:   managed.Release,
		UpstreamLease: managed,
	}, nil
}

func (l *ManagedUpstreamAccountSlotLease) ValidForAccount(accountID int64) bool {
	return l != nil && l.lease.Valid() && l.lease.AccountID == accountID &&
		!l.lost.Load() && !l.releaseStarted.Load() && !l.released.Load()
}

// ValidForHeldTerminalWork is used only by work that successfully acquired a
// HoldForTerminalWork capability before Release sealed the lease. Release waits
// for that capability, so releaseStarted must not invalidate the held task.
func (l *ManagedUpstreamAccountSlotLease) ValidForHeldTerminalWork(accountID int64) bool {
	return l != nil && l.lease.Valid() && l.lease.AccountID == accountID &&
		!l.lost.Load() && !l.released.Load()
}

func (l *ManagedUpstreamAccountSlotLease) MarkSemanticOutputDelivered() {
	if l != nil {
		l.semanticOutput.Store(true)
	}
}

func (l *ManagedUpstreamAccountSlotLease) SemanticOutputDelivered() bool {
	return l != nil && l.semanticOutput.Load()
}

// HoldForTerminalWork keeps renewal active while a short owner-confirmation
// and sticky CAS run after the first semantic flush.
func (l *ManagedUpstreamAccountSlotLease) HoldForTerminalWork() (func(), bool) {
	if l == nil {
		return func() {}, false
	}
	l.terminalMu.Lock()
	if l.terminalSealed {
		l.terminalMu.Unlock()
		return func() {}, false
	}
	if l.terminalPending == 0 {
		l.terminalDone = make(chan struct{})
	}
	// This read lock spans the whole held callback, not only owner renewal. If
	// Release exhausts its wait budget while the callback is still running, it
	// defers Redis deletion until the callback exits so sticky CAS cannot race a
	// successfully confirmed owner with ZREM.
	l.terminalWorkMu.RLock()
	l.terminalPending++
	l.terminalMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.terminalWorkMu.RUnlock()
			l.terminalMu.Lock()
			if l.terminalPending > 0 {
				l.terminalPending--
			}
			if l.terminalSealed && l.terminalPending == 0 && l.terminalDone != nil {
				close(l.terminalDone)
			}
			l.terminalMu.Unlock()
			if l.cleanupDeferred.Load() {
				l.tryFinishReleaseCleanup()
			}
		})
	}, true
}

func (l *ManagedUpstreamAccountSlotLease) Lost() bool {
	return l == nil || l.lost.Load()
}

// BindAttemptContext cancels the attempt on lease loss only before semantic
// output. Once output has reached the client, the caller must keep draining.
func (l *ManagedUpstreamAccountSlotLease) BindAttemptContext(parent context.Context) (context.Context, func()) {
	return l.BindAttemptContextWithState(parent, nil)
}

func (l *ManagedUpstreamAccountSlotLease) BindAttemptContextWithState(
	parent context.Context,
	state *OpenAIAttemptLeaseState,
) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	if l == nil {
		return parent, func() {}
	}
	ctx, cancel := context.WithCancelCause(parent)
	stopLossListener := l.lossNotifier.register(func(cause error) {
		if state != nil {
			state.RequestCancelIfOutputMissing(func() { cancel(cause) })
			return
		}
		if !l.SemanticOutputDelivered() {
			cancel(cause)
		}
	})
	var stopOnce sync.Once
	return ctx, func() {
		stopOnce.Do(func() {
			stopLossListener()
			cancel(nil)
		})
	}
}

// ConfirmOwnership performs an owner-checked renewal. A Redis error is not
// proof of ownership, so callers must not commit sticky state on error.
func (l *ManagedUpstreamAccountSlotLease) ConfirmOwnership(ctx context.Context) (bool, error) {
	if l == nil || l.cache == nil || !l.lease.Valid() || l.lost.Load() {
		return false, ErrUpstreamAccountSlotLeaseLost
	}
	l.confirmationMu.RLock()
	defer func() {
		l.confirmationMu.RUnlock()
		if l.cleanupDeferred.Load() {
			l.tryFinishReleaseCleanup()
		}
	}()
	if l.confirmationSealed.Load() || l.released.Load() {
		return false, ErrUpstreamAccountSlotLeaseLost
	}
	opCtx := context.Background()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		opCtx = ctx
	}
	opCtx, cancel := context.WithTimeout(opCtx, l.operationTO)
	owned, err := l.cache.RenewUpstreamAccountSlotLease(opCtx, l.lease)
	cancel()
	if err == nil && owned {
		l.lastConfirmed.Store(time.Now().UnixNano())
		return true, nil
	}
	if err == nil {
		l.setLost(ErrUpstreamAccountSlotLeaseLost)
		return false, ErrUpstreamAccountSlotLeaseLost
	}
	// Caller cancellation (including Release stopping the renewal loop) is not
	// evidence that Redis ownership was lost. The regular renewal loop remains
	// responsible for applying the fail-closed window to storage failures.
	if ctx != nil && ctx.Err() != nil {
		return false, err
	}
	lastConfirmed := time.Unix(0, l.lastConfirmed.Load())
	if time.Since(lastConfirmed) >= l.failClosedAfter {
		l.setLost(ErrUpstreamAccountSlotLeaseLost)
	}
	return false, err
}

func (l *ManagedUpstreamAccountSlotLease) tryFinishReleaseCleanup() {
	if l == nil || !l.confirmationSealed.Load() || !l.released.Load() {
		return
	}
	// TryLock keeps Release bounded even if a terminal callback or a cache
	// implementation ignores cancellation. In that case the exact owner remains
	// protected by Redis TTL; the callback/confirmation exit retries this cleanup.
	if !l.terminalWorkMu.TryLock() {
		return
	}
	defer l.terminalWorkMu.Unlock()
	if !l.confirmationMu.TryLock() {
		return
	}
	defer l.confirmationMu.Unlock()

	l.cleanupDeferred.Store(false)
	l.cleanupOnce.Do(func() {
		if err := releaseUpstreamAccountSlotLeaseBounded(l.cache, l.lease, l.operationTO); err != nil {
			logger.L().Warn("openai_upstream_account_slot_lease_release_failed",
				zap.Int64("account_id", l.lease.AccountID),
				zap.Error(err),
			)
		}
	})
}

func (l *ManagedUpstreamAccountSlotLease) setLost(cause error) {
	if l == nil {
		return
	}
	if cause == nil {
		cause = ErrUpstreamAccountSlotLeaseLost
	}
	l.lossNotifier.notify(cause, func() { l.lost.Store(true) })
}

func (l *ManagedUpstreamAccountSlotLease) renewLoop() {
	defer close(l.renewDone)
	ticker := time.NewTicker(l.renewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-l.renewCtx.Done():
			return
		case <-ticker.C:
			owned, err := l.ConfirmOwnership(l.renewCtx)
			if owned {
				continue
			}
			if l.renewCtx.Err() != nil {
				return
			}
			if l.Lost() {
				logger.L().Error("openai_upstream_account_slot_lease_lost",
					zap.Int64("account_id", l.lease.AccountID),
					zap.Error(err),
				)
				return
			}
			logger.L().Warn("openai_upstream_account_slot_lease_renew_failed",
				zap.Int64("account_id", l.lease.AccountID),
				zap.Error(err),
			)
		}
	}
}

func (l *ManagedUpstreamAccountSlotLease) Release() {
	if l == nil {
		return
	}
	// One Once covers local shutdown and schedules exactly one Redis deletion
	// batch. If held terminal work outlives the wait budget, Release returns and
	// that callback performs the batch on exit; a stuck callback leaves the exact
	// owner to expire by TTL instead of blocking request teardown indefinitely.
	l.stopOnce.Do(func() {
		l.terminalMu.Lock()
		l.terminalSealed = true
		l.releaseStarted.Store(true)
		terminalDone := l.terminalDone
		terminalPending := l.terminalPending
		l.terminalMu.Unlock()
		if terminalPending > 0 && terminalDone != nil {
			waitTimeout := 2 * l.operationTO
			if waitTimeout < 250*time.Millisecond {
				waitTimeout = 250 * time.Millisecond
			}
			timer := time.NewTimer(waitTimeout)
			select {
			case <-terminalDone:
				if !timer.Stop() {
					<-timer.C
				}
			case <-timer.C:
				logger.L().Warn("openai_upstream_account_slot_lease_terminal_work_timeout",
					zap.Int64("account_id", l.lease.AccountID),
					zap.Int("pending", terminalPending),
				)
			}
		}
		if l.stopRenew != nil {
			l.stopRenew()
		}
		<-l.renewDone
		// Fence confirmations that did not begin before the terminal wait expired.
		// Existing held work keeps terminalWorkMu read-locked across both renewal
		// and sticky CAS, so cleanup either observes the whole callback finished or
		// is deferred to that callback's exit.
		l.confirmationSealed.Store(true)
		l.released.Store(true)
		l.cleanupDeferred.Store(true)
		l.tryFinishReleaseCleanup()
	})
}
