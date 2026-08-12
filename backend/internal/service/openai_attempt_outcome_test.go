package service

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveOpenAIForwardAttemptOutcomeTriState(t *testing.T) {
	newTrackedContext := func() context.Context {
		ctx, _ := WithOpenAIUpstreamAttemptOutcomeTracker(context.Background())
		return ctx
	}

	t.Run("downstream failure remains unknown without result", func(t *testing.T) {
		ctx := newTrackedContext()
		err := WrapOpenAIDownstreamWriteError("write_client", io.ErrClosedPipe)
		ResolveOpenAIForwardAttemptOutcome(ctx, nil, err)
		success, known := OpenAIAccountScheduleOutcome(ctx, nil, err)
		require.False(t, known)
		require.False(t, success)
	})

	t.Run("result proves upstream success despite downstream failure", func(t *testing.T) {
		ctx := newTrackedContext()
		err := WrapOpenAIDownstreamWriteError("write_client", io.ErrClosedPipe)
		result := &OpenAIForwardResult{}
		ResolveOpenAIForwardAttemptOutcome(ctx, result, err)
		success, known := OpenAIAccountScheduleOutcome(ctx, nil, err)
		require.True(t, known)
		require.True(t, success)
	})

	t.Run("attributable upstream error proves failure", func(t *testing.T) {
		ctx := newTrackedContext()
		err := errors.New("upstream stream ended before terminal")
		ResolveOpenAIForwardAttemptOutcome(ctx, nil, err)
		success, known := OpenAIAccountScheduleOutcome(ctx, nil, err)
		require.True(t, known)
		require.False(t, success)
	})

	t.Run("failed websocket terminal overrides nil transport error", func(t *testing.T) {
		ctx := newTrackedContext()
		result := &OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.failed"}
		ResolveOpenAIForwardAttemptOutcome(ctx, result, nil)
		success, known := OpenAIAccountScheduleOutcome(ctx, nil, nil)
		require.True(t, known)
		require.False(t, success)
	})
}
