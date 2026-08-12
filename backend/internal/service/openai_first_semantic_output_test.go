package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAIFirstSemanticOutputDeliverySuccessLinearizesBeforeLeaseLoss(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	var callbacks atomic.Int32
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
		callbacks.Add(1)
	})

	finish := BeginOpenAIFirstSemanticOutputDelivery(ctx, 25*time.Millisecond)
	require.Equal(t, 1, openAISemanticDeliveryInFlightForTest(state))
	var canceled atomic.Bool
	waiterStarted := make(chan struct{})
	waiterDone := make(chan struct{})
	go func() {
		close(waiterStarted)
		state.CancelIfSemanticOutputMissing(func() { canceled.Store(true) })
		close(waiterDone)
	}()

	<-waiterStarted
	requireOpenAISemanticWaiterDone(t, waiterDone)
	require.False(t, canceled.Load())
	finish(true)

	require.False(t, canceled.Load())
	require.True(t, state.SemanticOutputDelivered())
	require.Equal(t, int32(1), callbacks.Load())
	require.Equal(t, 0, openAISemanticDeliveryInFlightForTest(state))
}

func TestOpenAIFirstSemanticOutputDeliveryFailureLetsLeaseLossCancel(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	var callbacks atomic.Int32
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
		callbacks.Add(1)
	})

	finish := BeginOpenAIFirstSemanticOutputDelivery(ctx, 25*time.Millisecond)
	require.Equal(t, 1, openAISemanticDeliveryInFlightForTest(state))
	var canceled atomic.Bool
	waiterStarted := make(chan struct{})
	waiterDone := make(chan struct{})
	go func() {
		close(waiterStarted)
		state.CancelIfSemanticOutputMissing(func() { canceled.Store(true) })
		close(waiterDone)
	}()

	<-waiterStarted
	requireOpenAISemanticWaiterDone(t, waiterDone)
	require.False(t, canceled.Load())
	finish(false)

	require.True(t, canceled.Load())
	require.False(t, state.SemanticOutputDelivered())
	require.Zero(t, callbacks.Load())
	require.Equal(t, 0, openAISemanticDeliveryInFlightForTest(state))
}

func TestOpenAIFirstSemanticOutputTerminalSealWaitsForPendingLossAfterWriteFailure(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
	ctx := WithOpenAIFirstSemanticOutputState(attemptCtx, state, func(OpenAIFirstSemanticOutput) {})
	finish, allowed := TryBeginOpenAIFirstSemanticOutputDelivery(ctx, time.Millisecond)
	require.True(t, allowed)

	lossDone := make(chan struct{})
	go func() {
		state.CancelIfSemanticOutputMissing(func() { cancelAttempt(ErrUpstreamAccountSlotLeaseLost) })
		close(lossDone)
	}()
	require.Eventually(t, func() bool {
		state.mu.Lock()
		defer state.mu.Unlock()
		return state.lossRequested
	}, time.Second, time.Millisecond)
	requireOpenAISemanticWaiterDone(t, lossDone)

	sealDone := make(chan struct{})
	go func() {
		state.SealSemanticOutputDelivery()
		close(sealDone)
	}()
	requireOpenAISemanticWaiterBlocked(t, sealDone)

	finish(false)
	requireOpenAISemanticWaiterDone(t, sealDone)
	require.ErrorIs(t, context.Cause(attemptCtx), ErrUpstreamAccountSlotLeaseLost)
	require.False(t, state.SemanticOutputDelivered())
	state.mu.Lock()
	require.True(t, state.lossCommitted)
	require.True(t, state.terminalSealed)
	state.mu.Unlock()
}

func TestOpenAIFirstSemanticOutputTerminalSealFinishesAfterPendingLossWriteSuccess(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
	ctx := WithOpenAIFirstSemanticOutputState(attemptCtx, state, func(OpenAIFirstSemanticOutput) {})
	finish, allowed := TryBeginOpenAIFirstSemanticOutputDelivery(ctx, time.Millisecond)
	require.True(t, allowed)

	var cancelCalls atomic.Int32
	lossDone := make(chan struct{})
	go func() {
		state.CancelIfSemanticOutputMissing(func() {
			cancelCalls.Add(1)
			cancelAttempt(ErrUpstreamAccountSlotLeaseLost)
		})
		close(lossDone)
	}()
	require.Eventually(t, func() bool {
		state.mu.Lock()
		defer state.mu.Unlock()
		return state.lossRequested
	}, time.Second, time.Millisecond)
	requireOpenAISemanticWaiterDone(t, lossDone)

	sealDone := make(chan struct{})
	go func() {
		state.SealSemanticOutputDelivery()
		close(sealDone)
	}()
	requireOpenAISemanticWaiterBlocked(t, sealDone)

	finish(true)
	requireOpenAISemanticWaiterDone(t, sealDone)
	require.Zero(t, cancelCalls.Load())
	require.NoError(t, context.Cause(attemptCtx))
	require.True(t, state.SemanticOutputDelivered())
	state.mu.Lock()
	require.False(t, state.lossCommitted)
	require.True(t, state.terminalSealed)
	state.mu.Unlock()
}

func TestOpenAIFirstSemanticOutputLeaseLossDecisionRejectsLateSemanticStart(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	var callbacks atomic.Int32
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
		callbacks.Add(1)
	})

	cancelEntered := make(chan struct{})
	allowCancelReturn := make(chan struct{})
	cancelDone := make(chan struct{})
	go func() {
		state.CancelIfSemanticOutputMissing(func() {
			close(cancelEntered)
			<-allowCancelReturn
		})
		close(cancelDone)
	}()

	select {
	case <-cancelEntered:
	case <-time.After(time.Second):
		t.Fatal("lease-loss decision did not reach its cancellation callback")
	}

	// The cancellation callback deliberately has not returned yet. The loss
	// decision must already be linearized, so a new write cannot slip through
	// the old unlock-before-cancel window and publish semantic output.
	var writes atomic.Int32
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- writeOpenAISemantic(ctx, 25*time.Millisecond, func() error {
			writes.Add(1)
			return nil
		})
	}()
	select {
	case err := <-writeDone:
		t.Fatalf("late semantic writer returned before cancellation completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	require.Zero(t, writes.Load(), "a lease-loss winner must gate the actual downstream write")

	close(allowCancelReturn)
	var err error
	select {
	case err = <-writeDone:
	case <-time.After(time.Second):
		t.Fatal("late semantic writer did not observe the completed loss decision")
	}
	require.ErrorIs(t, err, ErrOpenAIFirstSemanticOutputDeliveryRejected)
	require.False(t, state.SemanticOutputDelivered())
	require.Zero(t, callbacks.Load())
	require.Equal(t, 0, openAISemanticDeliveryInFlightForTest(state))

	requireOpenAISemanticWaiterDone(t, cancelDone)
}

func TestOpenAIFirstSemanticOutputLeaseLossWaitsForSuccessThenAllowsDrain(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	var callbacks atomic.Int32
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
		callbacks.Add(1)
	})

	finishFirst, allowed := TryBeginOpenAIFirstSemanticOutputDelivery(ctx, 10*time.Millisecond)
	require.True(t, allowed)
	var canceled atomic.Bool
	lossDone := make(chan struct{})
	go func() {
		state.CancelIfSemanticOutputMissing(func() { canceled.Store(true) })
		close(lossDone)
	}()
	require.Eventually(t, func() bool {
		state.mu.Lock()
		defer state.mu.Unlock()
		return state.lossRequested
	}, time.Second, time.Millisecond)
	requireOpenAISemanticWaiterDone(t, lossDone)

	var drainWrites atomic.Int32
	drainDone := make(chan error, 1)
	go func() {
		drainDone <- writeOpenAISemantic(ctx, 20*time.Millisecond, func() error {
			drainWrites.Add(1)
			return nil
		})
	}()
	requireOpenAISemanticErrorWaiterBlocked(t, drainDone)
	require.Zero(t, drainWrites.Load(), "drain writer must wait for the pending loss decision")

	finishFirst(true)
	require.False(t, canceled.Load())
	require.True(t, state.SemanticOutputDelivered())
	select {
	case err := <-drainDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("drain writer did not resume after semantic output won")
	}
	require.Equal(t, int32(1), drainWrites.Load(), "semantic drain must remain writable after the first output wins")
	require.Equal(t, int32(1), callbacks.Load(), "first semantic callback remains once-only")
}

func TestOpenAIFirstSemanticOutputLeaseLossFailureRejectsWaitingWriterWithExactCause(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
	leaseCause := errors.New("precise lease loss")
	ctx := WithOpenAIFirstSemanticOutputState(attemptCtx, state, func(OpenAIFirstSemanticOutput) {})

	finishFirst, allowed := TryBeginOpenAIFirstSemanticOutputDelivery(ctx, 10*time.Millisecond)
	require.True(t, allowed)
	lossDone := make(chan struct{})
	go func() {
		state.CancelIfSemanticOutputMissing(func() { cancelAttempt(leaseCause) })
		close(lossDone)
	}()
	require.Eventually(t, func() bool {
		state.mu.Lock()
		defer state.mu.Unlock()
		return state.lossRequested
	}, time.Second, time.Millisecond)
	requireOpenAISemanticWaiterDone(t, lossDone)

	var lateWrites atomic.Int32
	lateDone := make(chan error, 1)
	go func() {
		lateDone <- writeOpenAISemantic(ctx, 20*time.Millisecond, func() error {
			lateWrites.Add(1)
			return nil
		})
	}()
	requireOpenAISemanticErrorWaiterBlocked(t, lateDone)

	finishFirst(false)
	select {
	case err := <-lateDone:
		require.ErrorIs(t, err, leaseCause)
	case <-time.After(time.Second):
		t.Fatal("waiting writer did not observe the committed lease loss")
	}
	require.ErrorIs(t, context.Cause(ctx), leaseCause)
	require.Zero(t, lateWrites.Load(), "a lease-loss winner must reject the actual waiting write")
	require.False(t, state.SemanticOutputDelivered())
}

func TestOpenAIFirstSemanticOutputTerminalSealWaitsForObserverAndRejectsLateWriter(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	observerEntered := make(chan struct{})
	allowObserverReturn := make(chan struct{})
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
		close(observerEntered)
		<-allowObserverReturn
	})

	finish, allowed := TryBeginOpenAIFirstSemanticOutputDelivery(ctx, time.Millisecond)
	require.True(t, allowed)
	finishDone := make(chan struct{})
	go func() {
		finish(true)
		close(finishDone)
	}()
	select {
	case <-observerEntered:
	case <-time.After(time.Second):
		t.Fatal("semantic observer did not start")
	}

	sealDone := make(chan struct{})
	go func() {
		state.SealSemanticOutputDelivery()
		close(sealDone)
	}()
	requireOpenAISemanticWaiterBlocked(t, sealDone)

	close(allowObserverReturn)
	requireOpenAISemanticWaiterDone(t, finishDone)
	requireOpenAISemanticWaiterDone(t, sealDone)

	var lateWrites atomic.Int32
	err := writeOpenAISemantic(ctx, 2*time.Millisecond, func() error {
		lateWrites.Add(1)
		return nil
	})
	require.ErrorIs(t, err, ErrOpenAIFirstSemanticOutputDeliveryRejected)
	require.Zero(t, lateWrites.Load(), "terminal sealing must reject the actual late writer")
}

func TestOpenAIFirstSemanticOutputDeliveryFinishResolvesExactlyOnce(t *testing.T) {
	t.Run("success wins", func(t *testing.T) {
		state := NewOpenAIAttemptLeaseState()
		var callbacks atomic.Int32
		ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
			callbacks.Add(1)
		})

		finish := BeginOpenAIFirstSemanticOutputDelivery(ctx, time.Millisecond)
		finish(true)
		finish(false)
		finish(true)

		require.True(t, state.SemanticOutputDelivered())
		require.Equal(t, int32(1), callbacks.Load())
		require.Equal(t, 0, openAISemanticDeliveryInFlightForTest(state))
	})

	t.Run("failure wins", func(t *testing.T) {
		state := NewOpenAIAttemptLeaseState()
		var callbacks atomic.Int32
		ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
			callbacks.Add(1)
		})

		finish := BeginOpenAIFirstSemanticOutputDelivery(ctx, time.Millisecond)
		finish(false)
		finish(true)
		finish(false)

		require.False(t, state.SemanticOutputDelivered())
		require.Zero(t, callbacks.Load())
		require.Equal(t, 0, openAISemanticDeliveryInFlightForTest(state))
	})
}

func TestOpenAIFinalOutputDeliveryFencesLossWithoutSemanticPromotion(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	var callbacks atomic.Int32
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
		callbacks.Add(1)
	})
	var writes atomic.Int32
	require.NoError(t, writeOpenAIFinalOutput(ctx, func() error {
		writes.Add(1)
		return nil
	}))

	var canceled atomic.Bool
	state.RequestCancelIfOutputMissing(func() { canceled.Store(true) })
	require.Equal(t, int32(1), writes.Load())
	require.True(t, state.DownstreamOutputDelivered())
	require.False(t, state.SemanticOutputDelivered())
	require.False(t, canceled.Load())
	require.Zero(t, callbacks.Load())
}

func TestOpenAIFinalOutputDeliveryRejectsWithExactCapacityCause(t *testing.T) {
	state := NewOpenAIAttemptLeaseState()
	attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
	leaseCause := errors.New("precise capacity loss")
	ctx := WithOpenAIFirstSemanticOutputState(attemptCtx, state, func(OpenAIFirstSemanticOutput) {})
	state.RequestCancelIfOutputMissing(func() { cancelAttempt(leaseCause) })

	var writes atomic.Int32
	err := writeOpenAIFinalOutput(ctx, func() error {
		writes.Add(1)
		return nil
	})
	require.ErrorIs(t, err, leaseCause)
	require.Zero(t, writes.Load())
	require.False(t, state.DownstreamOutputDelivered())
	require.False(t, state.SemanticOutputDelivered())
}

func requireOpenAISemanticWaiterBlocked(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Fatal("lease-loss waiter returned before the semantic write resolved")
	case <-time.After(50 * time.Millisecond):
	}
}

func requireOpenAISemanticErrorWaiterBlocked(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("semantic writer returned before the loss decision resolved: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
}

func requireOpenAISemanticWaiterDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("lease-loss waiter did not resume after the semantic write resolved")
	}
}

func openAISemanticDeliveryInFlightForTest(state *OpenAIAttemptLeaseState) int {
	if state == nil {
		return 0
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.semanticInFlight
}
