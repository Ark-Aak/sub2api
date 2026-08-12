package service

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type openAIFinalOutputFailingWriter struct {
	gin.ResponseWriter
	err          error
	partialBytes int
	commitHeader bool
}

func (w *openAIFinalOutputFailingWriter) Write(data []byte) (int, error) {
	if w.commitHeader {
		w.ResponseWriter.WriteHeaderNow()
	}
	if w.partialBytes <= 0 || len(data) == 0 {
		return 0, w.err
	}
	n := w.partialBytes
	if n > len(data) {
		n = len(data)
	}
	written, _ := w.ResponseWriter.Write(data[:n])
	return written, w.err
}

func TestWriteOpenAIFinalGinOutputPreservesPartialWriteErrorAndFencesLoss(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := NewOpenAIAttemptLeaseState()
	var callbacks atomic.Int32
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
		callbacks.Add(1)
	})
	writeErr := errors.New("partial downstream write")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	original := &openAIFinalOutputFailingWriter{
		ResponseWriter: c.Writer,
		err:            writeErr,
		partialBytes:   3,
	}
	c.Writer = original

	err := writeOpenAIFinalGinOutput(ctx, c, func() error {
		_, err := c.Writer.Write([]byte("payload"))
		return err
	})
	require.ErrorIs(t, err, writeErr)
	require.False(t, ShouldReportOpenAIAccountScheduleFailure(err))
	var downstreamErr *OpenAIDownstreamWriteError
	require.ErrorAs(t, err, &downstreamErr)
	require.Same(t, original, c.Writer)
	require.True(t, state.DownstreamOutputDelivered())
	require.False(t, state.SemanticOutputDelivered())
	require.Zero(t, callbacks.Load())

	var canceled atomic.Bool
	state.RequestCancelIfOutputMissing(func() { canceled.Store(true) })
	require.False(t, canceled.Load(), "a partial visible response must prohibit capacity failover")
}

func TestWriteOpenAIFinalGinOutputCountsHeaderOnlyCommitOnWriteError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := NewOpenAIAttemptLeaseState()
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {})
	writeErr := errors.New("write failed after header commit")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Writer = &openAIFinalOutputFailingWriter{
		ResponseWriter: c.Writer,
		err:            writeErr,
		commitHeader:   true,
	}

	err := writeOpenAIFinalGinOutput(ctx, c, func() error {
		_, err := c.Writer.Write([]byte("payload"))
		return err
	})
	require.ErrorIs(t, err, writeErr)
	require.True(t, state.DownstreamOutputDelivered())
	require.False(t, state.SemanticOutputDelivered())
}

func TestWriteOpenAIFinalGinOutputPromotesShortWriteToError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := NewOpenAIAttemptLeaseState()
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Writer = &openAIFinalOutputFailingWriter{ResponseWriter: c.Writer, partialBytes: 2}

	err := writeOpenAIFinalGinOutput(ctx, c, func() error {
		_, err := c.Writer.Write([]byte("payload"))
		return err
	})
	require.ErrorIs(t, err, io.ErrShortWrite)
	require.True(t, state.DownstreamOutputDelivered())
	require.False(t, state.SemanticOutputDelivered())
}

func TestWriteOpenAIFinalGinOutputWriteErrorBeforeOutputLeavesFailoverSafe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := NewOpenAIAttemptLeaseState()
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {})
	writeErr := errors.New("write failed before output")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Writer = &openAIFinalOutputFailingWriter{ResponseWriter: c.Writer, err: writeErr}

	err := writeOpenAIFinalGinOutput(ctx, c, func() error {
		_, err := c.Writer.Write([]byte("payload"))
		return err
	})
	require.ErrorIs(t, err, writeErr)
	require.False(t, state.DownstreamOutputDelivered())
}

func TestWriteOpenAIFinalGinOutputPanicAlwaysResolvesGate(t *testing.T) {
	tests := []struct {
		name           string
		commitHeader   bool
		wantDownstream bool
	}{
		{name: "panic before output", wantDownstream: false},
		{name: "panic after header", commitHeader: true, wantDownstream: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			state := NewOpenAIAttemptLeaseState()
			ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {})
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			original := c.Writer

			func() {
				defer func() {
					require.Equal(t, "boom", recover())
				}()
				_ = writeOpenAIFinalGinOutput(ctx, c, func() error {
					if tt.commitHeader {
						c.Writer.WriteHeaderNow()
					}
					panic("boom")
				})
			}()

			require.Same(t, original, c.Writer)
			require.Equal(t, tt.wantDownstream, state.DownstreamOutputDelivered())
			require.Equal(t, 0, openAISemanticDeliveryInFlightForTest(state))
		})
	}
}
