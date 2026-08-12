package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/render"
)

// isOpenAIOutputDeliveryGateRejection distinguishes an attempt-ownership
// fence from an ordinary downstream write failure. Streaming adapters must
// stop immediately for the former, while the latter should keep draining the
// upstream response so terminal usage and outcome attribution are preserved.
func isOpenAIOutputDeliveryGateRejection(err error) bool {
	if err == nil {
		return false
	}
	var downstreamErr *OpenAIDownstreamWriteError
	if errors.As(err, &downstreamErr) {
		return false
	}
	return IsOpenAIAdmissionCapacityLoss(err) || errors.Is(err, ErrOpenAIFirstSemanticOutputDeliveryRejected)
}

type openAIFinalOutputTrackingWriter struct {
	gin.ResponseWriter
	committedAny bool
	writeErr     error
}

func (w *openAIFinalOutputTrackingWriter) Unwrap() http.ResponseWriter {
	if w == nil {
		return nil
	}
	return w.ResponseWriter
}

func (w *openAIFinalOutputTrackingWriter) recordWrite(beforeWritten bool, n int, expected int, err error) error {
	if w == nil {
		return err
	}
	if n > 0 || (!beforeWritten && w.ResponseWriter != nil && w.ResponseWriter.Written()) {
		w.committedAny = true
	}
	if err == nil && n < expected {
		err = io.ErrShortWrite
	}
	if err != nil && w.writeErr == nil {
		w.writeErr = err
	}
	return err
}

func (w *openAIFinalOutputTrackingWriter) Write(data []byte) (int, error) {
	if w == nil || w.ResponseWriter == nil {
		return 0, io.ErrClosedPipe
	}
	beforeWritten := w.ResponseWriter.Written()
	n, err := w.ResponseWriter.Write(data)
	err = w.recordWrite(beforeWritten, n, len(data), err)
	return n, err
}

func (w *openAIFinalOutputTrackingWriter) WriteString(data string) (int, error) {
	if w == nil || w.ResponseWriter == nil {
		return 0, io.ErrClosedPipe
	}
	beforeWritten := w.ResponseWriter.Written()
	n, err := w.ResponseWriter.WriteString(data)
	err = w.recordWrite(beforeWritten, n, len(data), err)
	return n, err
}

func (w *openAIFinalOutputTrackingWriter) WriteHeader(statusCode int) {
	if w == nil || w.ResponseWriter == nil {
		return
	}
	beforeWritten := w.ResponseWriter.Written()
	w.ResponseWriter.WriteHeader(statusCode)
	if !beforeWritten && w.ResponseWriter.Written() {
		w.committedAny = true
	}
}

func (w *openAIFinalOutputTrackingWriter) WriteHeaderNow() {
	if w == nil || w.ResponseWriter == nil {
		return
	}
	beforeWritten := w.ResponseWriter.Written()
	w.ResponseWriter.WriteHeaderNow()
	if !beforeWritten && w.ResponseWriter.Written() {
		w.committedAny = true
	}
}

func (w *openAIFinalOutputTrackingWriter) Flush() {
	if w == nil || w.ResponseWriter == nil {
		return
	}
	beforeWritten := w.ResponseWriter.Written()
	w.ResponseWriter.Flush()
	if !beforeWritten && w.ResponseWriter.Written() {
		w.committedAny = true
	}
}

func openAIUpstreamResponseContext(resp *http.Response) context.Context {
	if resp != nil && resp.Request != nil && resp.Request.Context() != nil {
		return resp.Request.Context()
	}
	return context.Background()
}

// writeOpenAIFinalResponse adapts the existing Gin helpers, which do not
// return their write error, to the attempt output gate. Callers should include
// final header mutation in write so a rejected lease-lost attempt leaves the
// response writer available for the precise capacity-loss response.
func writeOpenAIFinalResponse(ctx context.Context, c *gin.Context, write func() error) error {
	return writeOpenAIFinalGinOutput(ctx, c, write)
}

// writeOpenAIFinalGinOutput treats any newly committed header or body byte as
// downstream delivery even when the underlying write returns an error. Once a
// partial response is visible, capacity loss must not replay another account;
// semantic promotion still remains reserved for a successful HTTP terminal.
func writeOpenAIFinalGinOutput(ctx context.Context, c *gin.Context, write func() error) error {
	finish, allowed := TryBeginOpenAIFinalOutputDelivery(ctx)
	if !allowed {
		return openAIFirstSemanticOutputDeliveryRejectedError(ctx)
	}
	if c == nil || c.Writer == nil {
		return writeOpenAIOutput(ctx, finish, true, write)
	}

	originalWriter := c.Writer
	trackingWriter := &openAIFinalOutputTrackingWriter{ResponseWriter: originalWriter}
	defer func() { finish(trackingWriter.committedAny) }()
	closureErr := func() error {
		c.Writer = trackingWriter
		defer func() { c.Writer = originalWriter }()
		if write != nil {
			return write()
		}
		return nil
	}()
	if closureErr != nil {
		return WrapOpenAIDownstreamWriteError("write_client", closureErr)
	}
	return WrapOpenAIDownstreamWriteError("write_client", trackingWriter.writeErr)
}

// writeOpenAIFinalObservedGinOutput is for buffered streaming adapters whose
// writer was captured before the gate and therefore cannot be replaced on the
// Gin context. Size/header deltas still preserve partial-output evidence.
func writeOpenAIFinalObservedGinOutput(ctx context.Context, c *gin.Context, write func() error) error {
	return writeOpenAIObservedGinOutput(ctx, c, 0, false, write)
}

func writeOpenAISemanticObservedGinOutput(ctx context.Context, c *gin.Context, ttft time.Duration, write func() error) error {
	return writeOpenAIObservedGinOutput(ctx, c, ttft, true, write)
}

func writeOpenAIObservedGinOutput(ctx context.Context, c *gin.Context, ttft time.Duration, semantic bool, write func() error) error {
	var finish func(bool)
	var allowed bool
	if semantic {
		finish, allowed = TryBeginOpenAIFirstSemanticOutputDelivery(ctx, ttft)
	} else {
		finish, allowed = TryBeginOpenAIFinalOutputDelivery(ctx)
	}
	if !allowed {
		return openAIFirstSemanticOutputDeliveryRejectedError(ctx)
	}
	if c == nil || c.Writer == nil {
		return writeOpenAIOutput(ctx, finish, true, write)
	}
	writer := c.Writer
	sizeBefore := writer.Size()
	writtenBefore := writer.Written()
	defer func() {
		finish(writer.Size() != sizeBefore || (!writtenBefore && writer.Written()))
	}()
	if write == nil {
		return nil
	}
	return WrapOpenAIDownstreamWriteError("write_client", write())
}

func renderOpenAIFinalData(c *gin.Context, statusCode int, contentType string, data []byte) error {
	c.Status(statusCode)
	return (render.Data{ContentType: contentType, Data: data}).Render(c.Writer)
}

func renderOpenAIFinalJSON(c *gin.Context, statusCode int, data any) error {
	c.Status(statusCode)
	return (render.JSON{Data: data}).Render(c.Writer)
}
