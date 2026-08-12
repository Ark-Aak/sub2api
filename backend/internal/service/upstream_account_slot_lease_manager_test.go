package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type upstreamAccountLeaseCacheForTest struct {
	ConcurrencyCache

	mu sync.Mutex

	acquireLease       UpstreamAccountSlotLease
	acquireResult      bool
	acquireErr         error
	acquireAccount     int64
	acquireOwner       string
	renewOwned         bool
	renewErr           error
	renewCalls         int
	renewWaitForCancel bool
	renewStarted       chan struct{}
	releaseErrors      []error
	releaseCalls       []UpstreamAccountSlotLease
}

func (c *upstreamAccountLeaseCacheForTest) TryAcquireUpstreamAccountSlotLease(
	_ context.Context,
	accountID int64,
	_ int,
	ownerToken string,
) (UpstreamAccountSlotLease, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acquireAccount = accountID
	c.acquireOwner = ownerToken
	lease := c.acquireLease
	if !lease.Valid() && c.acquireResult {
		lease = UpstreamAccountSlotLease{AccountID: accountID, OwnerToken: ownerToken}
	}
	return lease, c.acquireResult, c.acquireErr
}

func (c *upstreamAccountLeaseCacheForTest) RenewUpstreamAccountSlotLease(
	ctx context.Context,
	_ UpstreamAccountSlotLease,
) (bool, error) {
	c.mu.Lock()
	c.renewCalls++
	owned := c.renewOwned
	err := c.renewErr
	waitForCancel := c.renewWaitForCancel
	started := c.renewStarted
	c.mu.Unlock()
	if waitForCancel {
		if started != nil {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		<-ctx.Done()
		return false, ctx.Err()
	}
	return owned, err
}

func (c *upstreamAccountLeaseCacheForTest) ReleaseUpstreamAccountSlotLease(
	_ context.Context,
	lease UpstreamAccountSlotLease,
) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseCalls = append(c.releaseCalls, lease)
	call := len(c.releaseCalls) - 1
	if call < len(c.releaseErrors) && c.releaseErrors[call] != nil {
		return false, c.releaseErrors[call]
	}
	return true, nil
}

func (c *upstreamAccountLeaseCacheForTest) snapshot() (int64, string, []UpstreamAccountSlotLease) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acquireAccount, c.acquireOwner, append([]UpstreamAccountSlotLease(nil), c.releaseCalls...)
}

func (c *upstreamAccountLeaseCacheForTest) renewCallCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.renewCalls
}

var _ UpstreamAccountSlotLeaseCache = (*upstreamAccountLeaseCacheForTest)(nil)
var _ ConcurrencyCache = (*upstreamAccountLeaseCacheForTest)(nil)

func TestConstrainLeaseDurationsToTTLReservesRenewalOperationHeadroom(t *testing.T) {
	ttl := time.Minute
	renewEvery, operationTO, failClosed := constrainLeaseDurationsToTTL(
		40*time.Second,
		20*time.Second,
		50*time.Second,
		ttl,
	)

	require.Greater(t, renewEvery, time.Duration(0))
	require.Greater(t, operationTO, time.Duration(0))
	require.Greater(t, failClosed, time.Duration(0))
	require.Less(t, renewEvery+operationTO+failClosed, ttl)
}

func TestConstrainLeaseDurationsToTTLLeavesSafeSettingsUnchanged(t *testing.T) {
	renewEvery, operationTO, failClosed := constrainLeaseDurationsToTTL(
		10*time.Second,
		500*time.Millisecond,
		30*time.Second,
		30*time.Minute,
	)

	require.Equal(t, 10*time.Second, renewEvery)
	require.Equal(t, 500*time.Millisecond, operationTO)
	require.Equal(t, 30*time.Second, failClosed)
}

func TestAcquireUpstreamAccountSlotLeaseReconcilesAmbiguousAcquireError(t *testing.T) {
	cache := &upstreamAccountLeaseCacheForTest{
		acquireResult: true,
		acquireErr:    context.DeadlineExceeded,
	}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	settings.OperationTimeoutMS = 50

	result, err := NewConcurrencyService(cache).AcquireUpstreamAccountSlotLease(
		context.Background(),
		701,
		2,
		settings,
	)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotNil(t, result)
	require.False(t, result.Acquired)
	accountID, ownerToken, releases := cache.snapshot()
	require.Equal(t, int64(701), accountID)
	require.NotEmpty(t, ownerToken)
	require.Equal(t, []UpstreamAccountSlotLease{{AccountID: 701, OwnerToken: ownerToken}}, releases)
}

func TestReleaseUpstreamAccountSlotLeaseBoundedRetriesExactOwner(t *testing.T) {
	firstErr := errors.New("redis unavailable")
	secondErr := errors.New("redis still unavailable")
	cache := &upstreamAccountLeaseCacheForTest{
		releaseErrors: []error{firstErr, secondErr, nil},
	}
	lease := UpstreamAccountSlotLease{AccountID: 702, OwnerToken: "owner-702"}

	err := releaseUpstreamAccountSlotLeaseBounded(cache, lease, 20*time.Millisecond)

	require.NoError(t, err)
	_, _, releases := cache.snapshot()
	require.Equal(t, []UpstreamAccountSlotLease{lease, lease, lease}, releases)
}

func TestAcquireUpstreamAccountSlotLeaseUsesExactRequestedOwner(t *testing.T) {
	cache := &upstreamAccountLeaseCacheForTest{
		acquireResult: true,
		acquireLease:  UpstreamAccountSlotLease{AccountID: 999, OwnerToken: "foreign-owner"},
		renewOwned:    true,
	}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	result, err := NewConcurrencyService(cache).AcquireUpstreamAccountSlotLease(context.Background(), 705, 2, settings)
	require.NoError(t, err)
	require.True(t, result.Acquired)

	result.ReleaseFunc()
	_, requestedOwner, releases := cache.snapshot()
	require.NotEmpty(t, requestedOwner)
	require.Equal(t, []UpstreamAccountSlotLease{{AccountID: 705, OwnerToken: requestedOwner}}, releases)
}

func TestManagedUpstreamAccountSlotLeaseReleaseDoesNotRestartBoundedFailure(t *testing.T) {
	cache := &upstreamAccountLeaseCacheForTest{
		acquireResult: true,
		renewOwned:    true,
		releaseErrors: []error{
			errors.New("redis unavailable 1"),
			errors.New("redis unavailable 2"),
			errors.New("redis unavailable 3"),
			nil,
		},
	}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	settings.OperationTimeoutMS = 20
	result, err := NewConcurrencyService(cache).AcquireUpstreamAccountSlotLease(context.Background(), 706, 2, settings)
	require.NoError(t, err)

	result.ReleaseFunc()
	_, _, releases := cache.snapshot()
	require.Len(t, releases, managedSlotLeaseReleaseAttempts)

	result.ReleaseFunc()
	_, _, releases = cache.snapshot()
	require.Len(t, releases, managedSlotLeaseReleaseAttempts)
}

func TestManagedUpstreamAccountSlotLeaseConcurrentReleaseSharesFailedBatch(t *testing.T) {
	releaseErrors := make([]error, 32*managedSlotLeaseReleaseAttempts)
	for index := range releaseErrors {
		releaseErrors[index] = errors.New("redis unavailable")
	}
	cache := &upstreamAccountLeaseCacheForTest{
		acquireResult: true,
		renewOwned:    true,
		releaseErrors: releaseErrors,
	}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	settings.OperationTimeoutMS = 20
	result, err := NewConcurrencyService(cache).AcquireUpstreamAccountSlotLease(context.Background(), 708, 2, settings)
	require.NoError(t, err)

	var callers sync.WaitGroup
	for range 32 {
		callers.Add(1)
		go func() {
			defer callers.Done()
			result.ReleaseFunc()
		}()
	}
	callers.Wait()

	_, _, releases := cache.snapshot()
	require.Len(t, releases, managedSlotLeaseReleaseAttempts)
}

func TestManagedUpstreamAccountSlotLeaseConfirmOwnershipRespectsCallerCancellation(t *testing.T) {
	cache := &upstreamAccountLeaseCacheForTest{
		renewWaitForCancel: true,
		renewStarted:       make(chan struct{}, 1),
	}
	lease := &ManagedUpstreamAccountSlotLease{
		cache:           cache,
		lease:           UpstreamAccountSlotLease{AccountID: 707, OwnerToken: "owner-707"},
		operationTO:     time.Second,
		failClosedAfter: time.Hour,
	}
	lease.lastConfirmed.Store(time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	confirmed := make(chan error, 1)
	go func() {
		_, err := lease.ConfirmOwnership(ctx)
		confirmed <- err
	}()
	select {
	case <-cache.renewStarted:
	case <-time.After(time.Second):
		t.Fatal("owner confirmation did not start")
	}
	cancel()
	select {
	case err := <-confirmed:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("owner confirmation ignored caller cancellation")
	}
}

func TestManagedUpstreamAccountSlotLeaseSetLostArmsLossWithoutBlockingSemanticWriter(t *testing.T) {
	lease := &ManagedUpstreamAccountSlotLease{}
	state := NewOpenAIAttemptLeaseState()
	attemptCtx, stop := lease.BindAttemptContextWithState(context.Background(), state)
	defer stop()
	finishWrite, started := state.beginOutputDelivery(true)
	require.True(t, started)

	lostDone := make(chan struct{})
	go func() {
		lease.setLost(ErrUpstreamAccountSlotLeaseLost)
		close(lostDone)
	}()
	select {
	case <-lostDone:
	case <-time.After(time.Second):
		t.Fatal("setLost blocked on the in-flight semantic writer")
	}
	require.NoError(t, context.Cause(attemptCtx), "cancellation waits for the armed writer decision")
	state.mu.Lock()
	require.True(t, state.lossRequested)
	require.False(t, state.lossCommitted)
	state.mu.Unlock()

	finishWrite(false, nil)
	require.ErrorIs(t, context.Cause(attemptCtx), ErrUpstreamAccountSlotLeaseLost)

	writerCtx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {})
	_, allowed := TryBeginOpenAIFirstSemanticOutputDelivery(writerCtx, time.Millisecond)
	require.False(t, allowed, "loss committed by setLost must fence every later semantic writer")
}

func TestManagedUpstreamAccountSlotLeaseConcurrentReleaseIsExactlyOnce(t *testing.T) {
	cache := &upstreamAccountLeaseCacheForTest{acquireResult: true, renewOwned: true}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	result, err := NewConcurrencyService(cache).AcquireUpstreamAccountSlotLease(
		context.Background(),
		703,
		2,
		settings,
	)
	require.NoError(t, err)
	require.True(t, result.Acquired)

	var callers sync.WaitGroup
	for range 32 {
		callers.Add(1)
		go func() {
			defer callers.Done()
			result.ReleaseFunc()
		}()
	}
	callers.Wait()

	_, _, releases := cache.snapshot()
	require.Len(t, releases, 1)
}

func TestManagedUpstreamAccountSlotLeaseReleaseWaitsForHeldTerminalWork(t *testing.T) {
	cache := &upstreamAccountLeaseCacheForTest{acquireResult: true, renewOwned: true}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	settings.OperationTimeoutMS = 100
	result, err := NewConcurrencyService(cache).AcquireUpstreamAccountSlotLease(
		context.Background(),
		704,
		2,
		settings,
	)
	require.NoError(t, err)
	require.NotNil(t, result.UpstreamLease)

	done, held := result.UpstreamLease.HoldForTerminalWork()
	require.True(t, held)
	released := make(chan struct{})
	go func() {
		result.ReleaseFunc()
		close(released)
	}()
	require.Eventually(t, result.UpstreamLease.releaseStarted.Load, time.Second, time.Millisecond)
	require.True(t, result.UpstreamLease.ValidForHeldTerminalWork(704))
	select {
	case <-released:
		t.Fatal("release returned while terminal work was still held")
	default:
	}

	done()
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("release did not resume after terminal work completed")
	}
	require.False(t, result.UpstreamLease.ValidForHeldTerminalWork(704))
	_, _, releases := cache.snapshot()
	require.Len(t, releases, 1)
}

func TestManagedUpstreamAccountSlotLeaseReleaseFencesLateHeldConfirmation(t *testing.T) {
	cache := &upstreamAccountLeaseCacheForTest{
		acquireResult: true,
		renewOwned:    true,
		releaseErrors: []error{
			errors.New("redis unavailable 1"),
			errors.New("redis unavailable 2"),
			errors.New("redis unavailable 3"),
		},
	}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	settings.OperationTimeoutMS = 20
	result, err := NewConcurrencyService(cache).AcquireUpstreamAccountSlotLease(
		context.Background(),
		709,
		2,
		settings,
	)
	require.NoError(t, err)
	require.NotNil(t, result.UpstreamLease)

	done, held := result.UpstreamLease.HoldForTerminalWork()
	require.True(t, held)
	// Model a held callback that passed its validity check and then was not
	// scheduled again until Release exhausted the terminal wait and delete batch.
	require.True(t, result.UpstreamLease.ValidForHeldTerminalWork(709))
	result.ReleaseFunc()

	owned, confirmErr := result.UpstreamLease.ConfirmOwnership(context.Background())
	require.False(t, owned)
	require.ErrorIs(t, confirmErr, ErrUpstreamAccountSlotLeaseLost)
	require.Zero(t, cache.renewCallCount())
	done()
}

func TestManagedUpstreamAccountSlotLeaseReleaseDefersDeleteAcrossHeldCommitGap(t *testing.T) {
	cache := &upstreamAccountLeaseCacheForTest{acquireResult: true, renewOwned: true}
	settings := DefaultOpenAIAdmissionPolicySettings().Lease
	settings.OperationTimeoutMS = 20
	result, err := NewConcurrencyService(cache).AcquireUpstreamAccountSlotLease(
		context.Background(),
		710,
		2,
		settings,
	)
	require.NoError(t, err)
	require.NotNil(t, result.UpstreamLease)

	done, held := result.UpstreamLease.HoldForTerminalWork()
	require.True(t, held)
	confirmed := make(chan struct{})
	allowCommit := make(chan struct{})
	committed := make(chan struct{})
	go func() {
		owned, confirmErr := result.UpstreamLease.ConfirmOwnership(context.Background())
		require.NoError(t, confirmErr)
		require.True(t, owned)
		close(confirmed)
		<-allowCommit
		// This signal models the sticky CAS that follows a successful owner
		// confirmation inside the same held terminal callback.
		close(committed)
		done()
	}()
	select {
	case <-confirmed:
	case <-time.After(time.Second):
		t.Fatal("owner confirmation did not complete")
	}

	released := make(chan struct{})
	go func() {
		result.ReleaseFunc()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("release remained blocked after terminal wait timeout")
	}
	_, _, releases := cache.snapshot()
	require.Empty(t, releases, "slot deletion must not overtake a held sticky commit")

	close(allowCommit)
	select {
	case <-committed:
	case <-time.After(time.Second):
		t.Fatal("held sticky commit did not finish")
	}
	require.Eventually(t, func() bool {
		_, _, releases = cache.snapshot()
		return len(releases) == 1
	}, time.Second, time.Millisecond)
}
