package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLeaseLossNotifierNotifyLinearizesBeforeStopCancellation(t *testing.T) {
	var notifier leaseLossNotifier
	ctx, cancel := context.WithCancelCause(context.Background())
	listenerStarted := make(chan struct{})
	allowListenerReturn := make(chan struct{})
	cause := ErrUpstreamAccountSlotLeaseLost
	stop := notifier.register(func(err error) {
		cancel(err)
		close(listenerStarted)
		<-allowListenerReturn
	})

	notifyDone := make(chan struct{})
	go func() {
		notifier.notify(cause, nil)
		close(notifyDone)
	}()
	select {
	case <-listenerStarted:
	case <-time.After(time.Second):
		t.Fatal("loss listener did not start")
	}

	stopDone := make(chan struct{})
	go func() {
		stop()
		cancel(nil)
		close(stopDone)
	}()
	select {
	case <-stopDone:
		t.Fatal("stop overtook an in-progress loss publication")
	default:
	}

	close(allowListenerReturn)
	select {
	case <-notifyDone:
	case <-time.After(time.Second):
		t.Fatal("loss notification did not finish")
	}
	select {
	case <-stopDone:
	case <-time.After(time.Second):
		t.Fatal("stop did not resume after loss publication")
	}
	require.ErrorIs(t, context.Cause(ctx), cause)
}

func TestLeaseLossNotifierPublishesLeaseLostAfterAttemptFence(t *testing.T) {
	var notifier leaseLossNotifier
	state := NewOpenAIAttemptLeaseState()
	ctx, cancel := context.WithCancelCause(context.Background())
	stop := notifier.register(func(err error) {
		state.RequestCancelIfOutputMissing(func() { cancel(err) })
	})
	defer stop()

	published := false
	notifier.notify(ErrUserSlotLeaseLost, func() {
		state.mu.Lock()
		require.True(t, state.lossRequested)
		state.mu.Unlock()
		published = true
	})

	require.True(t, published)
	require.ErrorIs(t, context.Cause(ctx), ErrUserSlotLeaseLost)
}
