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

const userSlotLeaseOperationTimeout = 2 * time.Second

var ErrUserSlotLeaseLost = errors.New("user concurrency slot lease lost")

func releaseUserSlotBounded(
	cache ConcurrencyCache,
	userID int64,
	requestID string,
	operationTO time.Duration,
) error {
	if cache == nil || userID <= 0 || requestID == "" {
		return errors.New("user slot lease release input invalid")
	}
	if operationTO <= 0 {
		operationTO = userSlotLeaseOperationTimeout
	}
	var lastErr error
	for attempt := 0; attempt < managedSlotLeaseReleaseAttempts; attempt++ {
		releaseCtx, cancel := context.WithTimeout(context.Background(), operationTO)
		err := cache.ReleaseUserSlot(releaseCtx, userID, requestID)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt+1 < managedSlotLeaseReleaseAttempts {
			waitManagedSlotLeaseReleaseRetry(attempt)
		}
	}
	return lastErr
}

// UserSlotLeaseCache is an optional extension implemented by Redis-backed
// concurrency caches. Renewal only refreshes the exact existing request member;
// it must never recreate a member that expired or was explicitly released.
type UserSlotLeaseCache interface {
	RenewUserSlotLease(ctx context.Context, userID int64, requestID string) (bool, error)
	UserSlotLeaseTTL() time.Duration
}

// ManagedUserSlotLease keeps a user request counted until its explicit
// terminal release. This is important for long streams and detached upstream
// drains, which may legitimately outlive the ordinary slot TTL.
type ManagedUserSlotLease struct {
	cache       ConcurrencyCache
	renewer     UserSlotLeaseCache
	userID      int64
	requestID   string
	renewEvery  time.Duration
	operationTO time.Duration
	ttl         time.Duration
	failClosed  time.Duration

	semanticOutput atomic.Bool
	lost           atomic.Bool
	lastConfirmed  atomic.Int64
	lossNotifier   leaseLossNotifier
	renewCtx       context.Context
	stopRenew      context.CancelFunc

	stopOnce  sync.Once
	renewDone chan struct{}
	doneOnce  sync.Once
	doneCh    chan struct{}
}

type managedUserSlotLeaseContextKey struct{}

func WithManagedUserSlotLease(ctx context.Context, lease *ManagedUserSlotLease) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if lease == nil {
		return ctx
	}
	return context.WithValue(ctx, managedUserSlotLeaseContextKey{}, lease)
}

func ManagedUserSlotLeaseFromContext(ctx context.Context) *ManagedUserSlotLease {
	if ctx == nil {
		return nil
	}
	lease, _ := ctx.Value(managedUserSlotLeaseContextKey{}).(*ManagedUserSlotLease)
	return lease
}

func userSlotLeaseRenewInterval(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	interval := ttl / 3
	if interval > 20*time.Second {
		interval = 20 * time.Second
	}
	if interval < time.Second {
		interval = time.Second
	}
	return interval
}

func newManagedUserSlotLease(
	cache ConcurrencyCache,
	renewer UserSlotLeaseCache,
	userID int64,
	requestID string,
	renewEvery time.Duration,
	operationTO time.Duration,
) *ManagedUserSlotLease {
	return newManagedUserSlotLeaseConfigured(cache, renewer, userID, requestID, renewEvery, operationTO, 0)
}

func newManagedUserSlotLeaseConfigured(
	cache ConcurrencyCache,
	renewer UserSlotLeaseCache,
	userID int64,
	requestID string,
	renewEvery time.Duration,
	operationTO time.Duration,
	failClosed time.Duration,
) *ManagedUserSlotLease {
	ttl := renewer.UserSlotLeaseTTL()
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	if renewEvery <= 0 {
		renewEvery = userSlotLeaseRenewInterval(ttl)
	}
	if operationTO <= 0 {
		operationTO = userSlotLeaseOperationTimeout
	}
	renewEvery, operationTO, failClosed = constrainLeaseDurationsToTTL(renewEvery, operationTO, failClosed, ttl)
	renewCtx, stopRenew := context.WithCancel(context.Background())
	lease := &ManagedUserSlotLease{
		cache:       cache,
		renewer:     renewer,
		userID:      userID,
		requestID:   requestID,
		renewEvery:  renewEvery,
		operationTO: operationTO,
		ttl:         ttl,
		failClosed:  failClosed,
		renewCtx:    renewCtx,
		stopRenew:   stopRenew,
		renewDone:   make(chan struct{}),
		doneCh:      make(chan struct{}),
	}
	lease.lastConfirmed.Store(time.Now().UnixNano())
	go lease.renewLoop()
	return lease
}

func (l *ManagedUserSlotLease) MarkSemanticOutputDelivered() {
	if l != nil {
		l.semanticOutput.Store(true)
	}
}

func (l *ManagedUserSlotLease) SemanticOutputDelivered() bool {
	return l != nil && l.semanticOutput.Load()
}

func (l *ManagedUserSlotLease) Lost() bool {
	return l == nil || l.lost.Load()
}

func (l *ManagedUserSlotLease) Done() <-chan struct{} {
	if l == nil || l.doneCh == nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	return l.doneCh
}

// BindAttemptContext fails closed when ownership is lost before any semantic
// output. After output begins, callers keep draining so usage can be billed.
func (l *ManagedUserSlotLease) BindAttemptContext(parent context.Context) (context.Context, func()) {
	return l.BindAttemptContextWithState(parent, nil)
}

func (l *ManagedUserSlotLease) BindAttemptContextWithState(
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

func (l *ManagedUserSlotLease) setLost(cause error) {
	if l == nil {
		return
	}
	if cause == nil {
		cause = ErrUserSlotLeaseLost
	}
	l.lossNotifier.notify(cause, func() {
		l.lost.Store(true)
		if l.doneCh != nil {
			l.doneOnce.Do(func() { close(l.doneCh) })
		}
	})
}

func (l *ManagedUserSlotLease) renewLoop() {
	defer close(l.renewDone)
	ticker := time.NewTicker(l.renewEvery)
	defer ticker.Stop()
	for {
		select {
		case <-l.renewCtx.Done():
			return
		case <-ticker.C:
			opCtx, cancel := context.WithTimeout(l.renewCtx, l.operationTO)
			owned, err := l.renewer.RenewUserSlotLease(opCtx, l.userID, l.requestID)
			cancel()
			if l.renewCtx.Err() != nil {
				return
			}
			if err != nil {
				unconfirmedFor := time.Since(time.Unix(0, l.lastConfirmed.Load()))
				logger.L().Warn("user_slot_lease_renew_failed",
					zap.Int64("user_id", l.userID),
					zap.Duration("unconfirmed_for", unconfirmedFor),
					zap.Error(err),
				)
				if unconfirmedFor >= l.failClosed {
					l.setLost(ErrUserSlotLeaseLost)
					return
				}
				continue
			}
			if !owned {
				logger.L().Warn("user_slot_lease_lost", zap.Int64("user_id", l.userID))
				l.setLost(ErrUserSlotLeaseLost)
				return
			}
			l.lastConfirmed.Store(time.Now().UnixNano())
		}
	}
}

func (l *ManagedUserSlotLease) Release() {
	if l == nil {
		return
	}
	// The lifecycle owns one bounded deletion batch. Concurrent callers wait on
	// this Once, and a later call cannot amplify Redis failures beyond the fixed
	// attempt budget; an unconfirmed exact member is left to expire by TTL.
	l.stopOnce.Do(func() {
		if l.stopRenew != nil {
			l.stopRenew()
		}
		<-l.renewDone
		l.doneOnce.Do(func() { close(l.doneCh) })
		if err := releaseUserSlotBounded(l.cache, l.userID, l.requestID, l.operationTO); err != nil {
			logger.L().Warn("user_slot_lease_release_failed",
				zap.Int64("user_id", l.userID),
				zap.Error(err),
			)
		}
	})
}
