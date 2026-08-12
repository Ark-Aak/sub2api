//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type renewableUserSlotCacheForTest struct {
	stubConcurrencyCacheForTest
	mu                 sync.Mutex
	renewOwned         bool
	renewCalls         int
	releaseCalls       int
	releaseErrors      []error
	renewSignal        chan struct{}
	renewWaitForCancel bool
}

func (c *renewableUserSlotCacheForTest) RenewUserSlotLease(ctx context.Context, _ int64, _ string) (bool, error) {
	c.mu.Lock()
	c.renewCalls++
	owned := c.renewOwned
	waitForCancel := c.renewWaitForCancel
	c.mu.Unlock()
	select {
	case c.renewSignal <- struct{}{}:
	default:
	}
	if waitForCancel {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return owned, nil
}

func (c *renewableUserSlotCacheForTest) UserSlotLeaseTTL() time.Duration {
	return time.Minute
}

func (c *renewableUserSlotCacheForTest) ReleaseUserSlot(_ context.Context, _ int64, _ string) error {
	c.mu.Lock()
	call := c.releaseCalls
	c.releaseCalls++
	defer c.mu.Unlock()
	if call < len(c.releaseErrors) {
		return c.releaseErrors[call]
	}
	return nil
}

func (c *renewableUserSlotCacheForTest) counts() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.renewCalls, c.releaseCalls
}

var _ UserSlotLeaseCache = (*renewableUserSlotCacheForTest)(nil)

type reconcilingUserSlotCacheForTest struct {
	stubConcurrencyCacheForTest

	mu sync.Mutex

	acquireResult   bool
	acquireErr      error
	acquireUserID   int64
	acquireRequest  string
	releaseErrors   []error
	releaseUserIDs  []int64
	releaseRequests []string
}

type legacyUserSlotCacheForTest struct {
	stubConcurrencyCacheForTest

	acquireCtx      context.Context
	acquireResult   bool
	acquireErr      error
	releaseCalls    int
	releaseDeadline bool
}

func (c *legacyUserSlotCacheForTest) AcquireUserSlot(
	ctx context.Context,
	_ int64,
	_ int,
	_ string,
) (bool, error) {
	c.acquireCtx = ctx
	return c.acquireResult, c.acquireErr
}

func (c *legacyUserSlotCacheForTest) ReleaseUserSlot(ctx context.Context, _ int64, _ string) error {
	c.releaseCalls++
	_, c.releaseDeadline = ctx.Deadline()
	return errors.New("legacy release failure")
}

func (c *reconcilingUserSlotCacheForTest) AcquireUserSlot(
	_ context.Context,
	userID int64,
	_ int,
	requestID string,
) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acquireUserID = userID
	c.acquireRequest = requestID
	return c.acquireResult, c.acquireErr
}

func (c *reconcilingUserSlotCacheForTest) ReleaseUserSlot(
	_ context.Context,
	userID int64,
	requestID string,
) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseUserIDs = append(c.releaseUserIDs, userID)
	c.releaseRequests = append(c.releaseRequests, requestID)
	call := len(c.releaseRequests) - 1
	if call < len(c.releaseErrors) {
		return c.releaseErrors[call]
	}
	return nil
}

func (c *reconcilingUserSlotCacheForTest) snapshot() (int64, string, []int64, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acquireUserID,
		c.acquireRequest,
		append([]int64(nil), c.releaseUserIDs...),
		append([]string(nil), c.releaseRequests...)
}

func TestManagedUserSlotLeaseRenewsUntilRelease(t *testing.T) {
	cache := &renewableUserSlotCacheForTest{
		renewOwned:  true,
		renewSignal: make(chan struct{}, 8),
	}
	lease := newManagedUserSlotLease(cache, cache, 42, "request-42", 5*time.Millisecond, 100*time.Millisecond)

	select {
	case <-cache.renewSignal:
	case <-time.After(time.Second):
		t.Fatal("user slot was not renewed")
	}
	lease.Release()
	renewAtRelease, releases := cache.counts()
	require.Equal(t, 1, releases)
	time.Sleep(20 * time.Millisecond)
	renewAfterWait, releases := cache.counts()
	require.Equal(t, renewAtRelease, renewAfterWait, "renewal must stop before release returns")
	require.Equal(t, 1, releases)

	lease.Release()
	_, releases = cache.counts()
	require.Equal(t, 1, releases, "release must be idempotent")
}

func TestManagedUserSlotLeaseDoesNotRenewAfterOwnershipLoss(t *testing.T) {
	cache := &renewableUserSlotCacheForTest{
		renewOwned:  false,
		renewSignal: make(chan struct{}, 8),
	}
	lease := newManagedUserSlotLease(cache, cache, 43, "request-43", 5*time.Millisecond, 100*time.Millisecond)

	select {
	case <-cache.renewSignal:
	case <-time.After(time.Second):
		t.Fatal("user slot ownership was not checked")
	}
	time.Sleep(20 * time.Millisecond)
	renews, _ := cache.counts()
	require.Equal(t, 1, renews, "a lost member must not be recreated or retried")
	lease.Release()
	_, releases := cache.counts()
	require.Equal(t, 1, releases)
}

func TestAcquireUserSlotPreservesGenericLeaseSemanticsWhenRenewalSupported(t *testing.T) {
	cache := &renewableUserSlotCacheForTest{
		stubConcurrencyCacheForTest: stubConcurrencyCacheForTest{acquireResult: true},
		renewOwned:                  true,
		renewSignal:                 make(chan struct{}, 1),
	}
	svc := NewConcurrencyService(cache)
	result, err := svc.AcquireUserSlot(context.Background(), 44, 2)
	require.NoError(t, err)
	require.True(t, result.Acquired)
	require.Nil(t, result.UserLease)

	result.ReleaseFunc()
	renews, releases := cache.counts()
	require.Zero(t, renews)
	require.Equal(t, 1, releases)
}

func TestAcquireUserSlotPreservesLegacyContextAndSingleRelease(t *testing.T) {
	cache := &legacyUserSlotCacheForTest{acquireResult: true}
	svc := NewConcurrencyService(cache)
	type contextKey struct{}
	ctx := context.WithValue(context.Background(), contextKey{}, "legacy")

	result, err := svc.AcquireUserSlot(ctx, 44, 2)
	require.NoError(t, err)
	require.True(t, result.Acquired)
	require.Equal(t, "legacy", cache.acquireCtx.Value(contextKey{}))
	require.Nil(t, result.UserLease)

	result.ReleaseFunc()
	require.Equal(t, 1, cache.releaseCalls, "legacy release must not use managed retry semantics")
	require.True(t, cache.releaseDeadline, "legacy release keeps the original bounded background cleanup")
}

func TestAcquireUserSlotPreservesLegacyAcquireErrorWithoutReconcile(t *testing.T) {
	cache := &legacyUserSlotCacheForTest{acquireResult: true, acquireErr: context.DeadlineExceeded}

	result, err := NewConcurrencyService(cache).AcquireUserSlot(context.Background(), 44, 2)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, result)
	require.Zero(t, cache.releaseCalls, "legacy acquire errors must not trigger managed reconciliation")
}

func TestAcquireUserSlotWithLeaseSettingsUsesManagedLeaseWhenSupported(t *testing.T) {
	cache := &renewableUserSlotCacheForTest{
		stubConcurrencyCacheForTest: stubConcurrencyCacheForTest{acquireResult: true},
		renewOwned:                  true,
		renewSignal:                 make(chan struct{}, 1),
	}
	svc := NewConcurrencyService(cache)
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	result, err := svc.AcquireUserSlotWithLeaseSettings(context.Background(), 45, 2, settings)
	require.NoError(t, err)
	require.True(t, result.Acquired)
	require.NotNil(t, result.UserLease)

	result.ReleaseFunc()
	_, releases := cache.counts()
	require.Equal(t, 1, releases)
}

func TestAcquireUserSlotWithLeaseSettingsFailsClosedWithoutRenewalSupport(t *testing.T) {
	cache := &reconcilingUserSlotCacheForTest{acquireResult: true}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease

	result, err := NewConcurrencyService(cache).AcquireUserSlotWithLeaseSettings(context.Background(), 46, 2, settings)

	require.ErrorContains(t, err, "unsupported")
	require.Nil(t, result)
	userID, requestID, releasedUserIDs, releasedRequests := cache.snapshot()
	require.Equal(t, int64(46), userID)
	require.NotEmpty(t, requestID)
	require.Equal(t, []int64{46}, releasedUserIDs)
	require.Equal(t, []string{requestID}, releasedRequests)
}

func TestAcquireUserSlotWithLeaseSettingsReconcilesAmbiguousAcquireError(t *testing.T) {
	cache := &reconcilingUserSlotCacheForTest{
		acquireResult: true,
		acquireErr:    context.DeadlineExceeded,
	}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease

	result, err := NewConcurrencyService(cache).AcquireUserSlotWithLeaseSettings(context.Background(), 81, 2, settings)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, result)
	userID, requestID, releasedUserIDs, releasedRequests := cache.snapshot()
	require.Equal(t, int64(81), userID)
	require.NotEmpty(t, requestID)
	require.Equal(t, []int64{81}, releasedUserIDs)
	require.Equal(t, []string{requestID}, releasedRequests)
}

func TestReleaseUserSlotBoundedRetriesExactRequest(t *testing.T) {
	cache := &reconcilingUserSlotCacheForTest{
		releaseErrors: []error{
			errors.New("redis unavailable"),
			errors.New("redis still unavailable"),
			nil,
		},
	}

	err := releaseUserSlotBounded(cache, 82, "request-82", 20*time.Millisecond)

	require.NoError(t, err)
	_, _, releasedUserIDs, releasedRequests := cache.snapshot()
	require.Equal(t, []int64{82, 82, 82}, releasedUserIDs)
	require.Equal(t, []string{"request-82", "request-82", "request-82"}, releasedRequests)
}

func TestManagedUserSlotLeaseConcurrentReleaseIsExactlyOnce(t *testing.T) {
	cache := &renewableUserSlotCacheForTest{
		renewOwned:  true,
		renewSignal: make(chan struct{}, 1),
	}
	lease := newManagedUserSlotLease(cache, cache, 83, "request-83", time.Minute, 100*time.Millisecond)

	var callers sync.WaitGroup
	for range 32 {
		callers.Add(1)
		go func() {
			defer callers.Done()
			lease.Release()
		}()
	}
	callers.Wait()

	_, releases := cache.counts()
	require.Equal(t, 1, releases)
}

func TestManagedUserSlotLeaseReleaseDoesNotRestartBoundedFailure(t *testing.T) {
	cache := &renewableUserSlotCacheForTest{
		renewOwned:  true,
		renewSignal: make(chan struct{}, 1),
		releaseErrors: []error{
			errors.New("redis unavailable 1"),
			errors.New("redis unavailable 2"),
			errors.New("redis unavailable 3"),
			nil,
		},
	}
	lease := newManagedUserSlotLease(cache, cache, 84, "request-84", time.Minute, 20*time.Millisecond)

	lease.Release()
	_, releases := cache.counts()
	require.Equal(t, managedSlotLeaseReleaseAttempts, releases)

	lease.Release()
	_, releases = cache.counts()
	require.Equal(t, managedSlotLeaseReleaseAttempts, releases)
}

func TestManagedUserSlotLeaseConcurrentReleaseSharesFailedBatch(t *testing.T) {
	releaseErrors := make([]error, 32*managedSlotLeaseReleaseAttempts)
	for index := range releaseErrors {
		releaseErrors[index] = errors.New("redis unavailable")
	}
	cache := &renewableUserSlotCacheForTest{
		renewOwned:    true,
		renewSignal:   make(chan struct{}, 1),
		releaseErrors: releaseErrors,
	}
	lease := newManagedUserSlotLease(cache, cache, 86, "request-86", time.Minute, 20*time.Millisecond)

	var callers sync.WaitGroup
	for range 32 {
		callers.Add(1)
		go func() {
			defer callers.Done()
			lease.Release()
		}()
	}
	callers.Wait()

	_, releases := cache.counts()
	require.Equal(t, managedSlotLeaseReleaseAttempts, releases)
}

func TestManagedUserSlotLeaseReleaseCancelsInFlightRenewal(t *testing.T) {
	cache := &renewableUserSlotCacheForTest{
		renewOwned:         true,
		renewSignal:        make(chan struct{}, 1),
		renewWaitForCancel: true,
	}
	lease := newManagedUserSlotLease(cache, cache, 85, "request-85", 5*time.Millisecond, time.Second)
	select {
	case <-cache.renewSignal:
	case <-time.After(time.Second):
		t.Fatal("user lease renewal did not start")
	}

	released := make(chan struct{})
	go func() {
		lease.Release()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("release did not cancel the in-flight renewal")
	}
}

func TestManagedUserSlotLeaseLossListenerMovesAcrossFailoverAttempts(t *testing.T) {
	lease := &ManagedUserSlotLease{doneCh: make(chan struct{})}
	firstState := NewOpenAIAttemptLeaseState()
	firstCtx, stopFirst := lease.BindAttemptContextWithState(context.Background(), firstState)
	stopFirst()
	require.ErrorIs(t, context.Cause(firstCtx), context.Canceled)

	secondState := NewOpenAIAttemptLeaseState()
	secondCtx, stopSecond := lease.BindAttemptContextWithState(context.Background(), secondState)
	defer stopSecond()
	finishWrite, started := secondState.beginOutputDelivery(true)
	require.True(t, started)
	lostDone := make(chan struct{})
	go func() {
		lease.setLost(ErrUserSlotLeaseLost)
		close(lostDone)
	}()
	select {
	case <-lostDone:
	case <-time.After(time.Second):
		t.Fatal("user lease loss blocked on the active failover writer")
	}
	require.NoError(t, context.Cause(secondCtx), "cancellation waits for the active writer decision")
	secondState.mu.Lock()
	require.True(t, secondState.lossRequested)
	require.False(t, secondState.lossCommitted)
	secondState.mu.Unlock()
	finishWrite(false, nil)
	require.ErrorIs(t, context.Cause(secondCtx), ErrUserSlotLeaseLost)

	firstState.mu.Lock()
	require.False(t, firstState.lossRequested, "stopped failover attempts must be unregistered")
	firstState.mu.Unlock()

	lateState := NewOpenAIAttemptLeaseState()
	lateCtx, stopLate := lease.BindAttemptContextWithState(context.Background(), lateState)
	defer stopLate()
	// A bind that races after ownership was already lost must linearize the loss
	// before returning, so terminal sealing cannot claim a successful attempt.
	lateState.SealSemanticOutputDelivery()
	require.ErrorIs(t, context.Cause(lateCtx), ErrUserSlotLeaseLost)
	lateState.mu.Lock()
	require.True(t, lateState.lossCommitted)
	require.True(t, lateState.terminalSealed)
	lateState.mu.Unlock()
}
