package handler

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAIAdmissionBookkeepingExecutorCallerRunsWithoutDroppingProbeCompletion(t *testing.T) {
	executor := newOpenAIAdmissionBookkeepingExecutor(1)
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstDone := make(chan struct{})
	require.True(t, executor.submit(func() {
		close(firstStarted)
		<-releaseFirst
		close(firstDone)
	}))
	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("first detached bookkeeping task did not start")
	}

	var probeCompletions atomic.Int32
	require.False(t, executor.submit(func() {
		probeCompletions.Add(1)
	}), "a saturated executor must apply caller-runs backpressure")
	require.Equal(t, int32(1), probeCompletions.Load(), "probe completion must never be dropped")

	close(releaseFirst)
	select {
	case <-firstDone:
	case <-time.After(time.Second):
		t.Fatal("first detached bookkeeping task did not finish")
	}
}

func TestOpenAIAdmissionBookkeepingExecutorCallerRunsWaitsForStickySignalWithoutDeadlock(t *testing.T) {
	executor := newOpenAIAdmissionBookkeepingExecutor(1)
	stickyStarted := make(chan struct{})
	releaseSticky := make(chan struct{})
	stickyCommitDone := make(chan openAIStickyCommitOutcome, 1)
	require.True(t, executor.submit(func() {
		close(stickyStarted)
		<-releaseSticky
		stickyCommitDone <- openAIStickyCommitOutcome{}
		close(stickyCommitDone)
	}))
	select {
	case <-stickyStarted:
	case <-time.After(time.Second):
		t.Fatal("sticky bookkeeping task did not start")
	}

	terminalDone := make(chan struct{})
	submitResult := make(chan bool, 1)
	go func() {
		submitResult <- executor.submit(func() {
			<-stickyCommitDone
			close(terminalDone)
		})
	}()
	select {
	case <-terminalDone:
		t.Fatal("terminal bookkeeping passed the unfinished sticky commit")
	case <-time.After(20 * time.Millisecond):
	}

	close(releaseSticky)
	select {
	case <-terminalDone:
	case <-time.After(time.Second):
		t.Fatal("caller-run terminal bookkeeping deadlocked with sticky completion")
	}
	select {
	case detached := <-submitResult:
		require.False(t, detached, "terminal bookkeeping should run on its caller while the async slot is occupied")
	case <-time.After(time.Second):
		t.Fatal("caller-run submission did not return")
	}
}
