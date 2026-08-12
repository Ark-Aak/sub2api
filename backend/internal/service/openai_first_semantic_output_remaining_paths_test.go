package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type openAISemanticPathFailingWriter struct {
	gin.ResponseWriter
	failAfter int
	writes    int
}

type openAISemanticPathReadError struct {
	payload []byte
	err     error
	sent    bool
}

func (r *openAISemanticPathReadError) Read(data []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(data, r.payload), nil
	}
	return 0, r.err
}

func (r *openAISemanticPathReadError) Close() error { return nil }

func (w *openAISemanticPathFailingWriter) Write(data []byte) (int, error) {
	if w.failAfter >= 0 && w.writes >= w.failAfter {
		return 0, errors.New("client disconnected")
	}
	w.writes++
	return w.ResponseWriter.Write(data)
}

func (w *openAISemanticPathFailingWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func newOpenAIWSV2SemanticGateHarness(
	t *testing.T,
	conn *openAIWSCaptureConn,
) (context.Context, *OpenAIGatewayService, *gin.Context, *Account, *OpenAIAttemptLeaseState, *atomic.Int32, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cfg := newOpenAIWSV2TestConfig()
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
	pool := newOpenAIWSConnPool(cfg)
	pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: conn})
	svc := &OpenAIGatewayService{
		cfg:              cfg,
		httpUpstream:     &httpUpstreamRecorder{},
		cache:            &stubGatewayCache{},
		openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
		toolCorrector:    NewCodexToolCorrector(),
		openaiWSPool:     pool,
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", nil)
	account := &Account{
		ID:          9101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test"},
		Extra:       map[string]any{"responses_websockets_v2_enabled": true},
	}
	state := NewOpenAIAttemptLeaseState()
	callbacks := &atomic.Int32{}
	ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {
		callbacks.Add(1)
	})
	return ctx, svc, c, account, state, callbacks, recorder
}

func TestForwardOpenAIWSV2StreamingOutputGatesBufferedLifecycleWithSemanticEvent(t *testing.T) {
	ctx, svc, c, account, state, callbacks, recorder := newOpenAIWSV2SemanticGateHarness(t, &openAIWSCaptureConn{events: [][]byte{
		[]byte(`{"type":"response.created","response":{"id":"resp_ws_gate","status":"in_progress"}}`),
		[]byte(`{"type":"response.output_text.delta","delta":""}`),
		[]byte(`{"type":"response.output_text.delta","delta":"ready"}`),
		[]byte(`{"type":"response.completed","response":{"id":"resp_ws_gate","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`),
	}})

	result, err := svc.Forward(ctx, c, account, []byte(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))

	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Stream)
	require.Equal(t, int32(1), callbacks.Load())
	require.True(t, state.SemanticOutputDelivered())
	require.True(t, state.DownstreamOutputDelivered())
	body := recorder.Body.String()
	require.Contains(t, body, `response.created`)
	require.Contains(t, body, `"delta":"ready"`)
	require.Contains(t, body, `response.completed`)
	require.Less(t, strings.Index(body, `response.created`), strings.Index(body, `"delta":"ready"`))
	require.Less(t, strings.Index(body, `"delta":"ready"`), strings.Index(body, `response.completed`))
}

func TestForwardOpenAIWSV2StreamingFailedTerminalUsesFinalFenceOnly(t *testing.T) {
	ctx, svc, c, account, state, callbacks, recorder := newOpenAIWSV2SemanticGateHarness(t, &openAIWSCaptureConn{events: [][]byte{
		[]byte(`{"type":"response.created","response":{"id":"resp_ws_failed","status":"in_progress"}}`),
		[]byte(`{"type":"response.failed","response":{"id":"resp_ws_failed","status":"failed","error":{"code":"server_error","message":"boom"}}}`),
	}})

	result, err := svc.Forward(ctx, c, account, []byte(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "response.failed", result.UpstreamTerminalEvent)
	require.Equal(t, int32(0), callbacks.Load())
	require.False(t, state.SemanticOutputDelivered())
	require.True(t, state.DownstreamOutputDelivered())
	require.Contains(t, recorder.Body.String(), `response.failed`)
}

func TestForwardOpenAIWSV2StreamingLossFirstRejectsBufferedBatch(t *testing.T) {
	conn := &openAIWSCaptureConn{
		readDelays: []time.Duration{40 * time.Millisecond},
		events: [][]byte{
			[]byte(`{"type":"response.output_text.delta","delta":"blocked"}`),
			[]byte(`{"type":"response.completed","response":{"id":"resp_ws_blocked","status":"completed","output":[]}}`),
		},
	}
	ctx, svc, c, account, state, callbacks, recorder := newOpenAIWSV2SemanticGateHarness(t, conn)
	go func() {
		time.Sleep(10 * time.Millisecond)
		state.RequestCancelIfOutputMissing(func() {})
	}()

	result, err := svc.Forward(ctx, c, account, []byte(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))

	require.Nil(t, result)
	require.ErrorIs(t, err, ErrOpenAIFirstSemanticOutputDeliveryRejected)
	require.Equal(t, int32(0), callbacks.Load())
	require.False(t, state.SemanticOutputDelivered())
	require.False(t, state.DownstreamOutputDelivered())
	require.Empty(t, recorder.Body.String())
}

func TestHandleAnthropicStreamingResponseFirstSemanticOutput(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		failAfter  int
		wantNotify int32
		wantTTFT   bool
	}{
		{
			name: "lifecycle and empty incomplete terminal stay non semantic",
			body: strings.Join([]string{
				`data: {"type":"response.created","response":{"id":"resp_empty","model":"gpt-5.4","status":"in_progress","output":[]}}`,
				``,
				`data: {"type":"response.incomplete","response":{"id":"resp_empty","model":"gpt-5.4","status":"incomplete","output":[],"usage":{"input_tokens":3,"output_tokens":0,"total_tokens":3}}}`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 0,
			wantTTFT:   false,
		},
		{
			name: "text delta commits semantic delivery",
			body: strings.Join([]string{
				`data: {"type":"response.created","response":{"id":"resp_text","model":"gpt-5.4","status":"in_progress","output":[]}}`,
				``,
				`data: {"type":"response.output_text.delta","delta":"ready"}`,
				``,
				`data: {"type":"response.completed","response":{"id":"resp_text","model":"gpt-5.4","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 1,
			wantTTFT:   true,
		},
		{
			name: "failed semantic write does not commit delivery",
			body: strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"not-delivered"}`,
				``,
				`data: {"type":"response.completed","response":{"id":"resp_failed_write","model":"gpt-5.4","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
				``,
			}, "\n"),
			failAfter:  0,
			wantNotify: 0,
			wantTTFT:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, callbacks := openAISemanticPathTestContext()
			c, recorder := newOpenAISemanticPathGinContext(ctx, tt.failAfter)
			resp := newOpenAISemanticPathResponse(ctx, tt.body)
			svc := &OpenAIGatewayService{}

			result, err := svc.handleAnthropicStreamingResponse(
				resp,
				c,
				&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
				"gpt-5.4",
				"gpt-5.4",
				"gpt-5.4",
				time.Now(),
			)

			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tt.wantNotify, callbacks.Load())
			require.Equal(t, tt.wantTTFT, result.FirstTokenMs != nil)
			if tt.failAfter < 0 {
				require.NotEmpty(t, recorder.Body.String())
			}
		})
	}
}

func TestHandleStreamingResponseFirstSemanticOutput(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		failAfter  int
		wantNotify int32
		wantTTFT   bool
	}{
		{
			name: "lifecycle keepalive and empty terminal stay non semantic",
			body: strings.Join([]string{
				`: keepalive`,
				``,
				`data: {"type":"response.created","response":{"id":"resp_empty","status":"in_progress","output":[]}}`,
				``,
				`data: {"type":"response.incomplete","response":{"id":"resp_empty","status":"incomplete","output":[],"usage":{"input_tokens":3,"output_tokens":0,"total_tokens":3}}}`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 0,
			wantTTFT:   false,
		},
		{
			name: "done sentinel stays non semantic",
			body: strings.Join([]string{
				`data: [DONE]`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 0,
			wantTTFT:   false,
		},
		{
			name: "text delta commits semantic delivery",
			body: strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"ready"}`,
				``,
				`data: {"type":"response.completed","response":{"id":"resp_text","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 1,
			wantTTFT:   true,
		},
		{
			name: "failed semantic flush does not commit delivery",
			body: strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"not-delivered"}`,
				``,
				`data: {"type":"response.completed","response":{"id":"resp_failed_write","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
				``,
			}, "\n"),
			failAfter:  0,
			wantNotify: 0,
			wantTTFT:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, callbacks := openAISemanticPathTestContext()
			c, _ := newOpenAISemanticPathGinContext(ctx, tt.failAfter)
			resp := newOpenAISemanticPathResponse(ctx, tt.body)
			svc := &OpenAIGatewayService{toolCorrector: NewCodexToolCorrector()}

			result, err := svc.handleStreamingResponse(
				ctx,
				resp,
				c,
				&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
				time.Now(),
				"gpt-5.4",
				"gpt-5.4",
			)

			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tt.wantNotify, callbacks.Load())
			require.Equal(t, tt.wantTTFT, result.firstTokenMs != nil)
		})
	}
}

func TestHandleChatStreamingResponseFirstSemanticOutput(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		failAfter  int
		wantNotify int32
		wantTTFT   bool
	}{
		{
			name: "role finish and usage chunks stay non semantic",
			body: strings.Join([]string{
				`data: {"type":"response.created","response":{"id":"resp_empty","model":"gpt-5.4","status":"in_progress","output":[]}}`,
				``,
				`data: {"type":"response.incomplete","response":{"id":"resp_empty","model":"gpt-5.4","status":"incomplete","output":[],"usage":{"input_tokens":3,"output_tokens":0,"total_tokens":3}}}`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 0,
			wantTTFT:   false,
		},
		{
			name: "text chunk commits semantic delivery",
			body: strings.Join([]string{
				`data: {"type":"response.created","response":{"id":"resp_text","model":"gpt-5.4","status":"in_progress","output":[]}}`,
				``,
				`data: {"type":"response.output_text.delta","delta":"ready"}`,
				``,
				`data: {"type":"response.completed","response":{"id":"resp_text","model":"gpt-5.4","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 1,
			wantTTFT:   true,
		},
		{
			name: "failed semantic write does not commit delivery",
			body: strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"not-delivered"}`,
				``,
				`data: {"type":"response.completed","response":{"id":"resp_failed_write","model":"gpt-5.4","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
				``,
			}, "\n"),
			failAfter:  0,
			wantNotify: 0,
			wantTTFT:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, callbacks := openAISemanticPathTestContext()
			c, _ := newOpenAISemanticPathGinContext(ctx, tt.failAfter)
			resp := newOpenAISemanticPathResponse(ctx, tt.body)
			svc := &OpenAIGatewayService{}

			result, err := svc.handleChatStreamingResponse(
				resp,
				c,
				&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
				"gpt-5.4",
				"gpt-5.4",
				"gpt-5.4",
				time.Now(),
				0,
			)

			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tt.wantNotify, callbacks.Load())
			require.Equal(t, tt.wantTTFT, result.FirstTokenMs != nil)
		})
	}
}

func TestHandleChatStreamingResponsePendingChunksReleasedExactlyOnce(t *testing.T) {
	ctx, callbacks := openAISemanticPathTestContext()
	c, recorder := newOpenAISemanticPathGinContext(ctx, -1)
	resp := newOpenAISemanticPathResponse(ctx, strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_text","model":"gpt-5.4","status":"in_progress","output":[]}}`,
		``,
		`data: {"type":"response.output_text.delta","delta":"ready"}`,
		``,
		`data: {"type":"response.completed","response":{"id":"resp_text","model":"gpt-5.4","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
		``,
	}, "\n"))
	svc := &OpenAIGatewayService{}

	result, err := svc.handleChatStreamingResponse(
		resp,
		c,
		&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
		"gpt-5.4",
		"gpt-5.4",
		"gpt-5.4",
		time.Now(),
		openAISilentRefusalMinRequestBodyBytes,
	)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, int32(1), callbacks.Load())
	require.Equal(t, 1, strings.Count(recorder.Body.String(), `"role":"assistant"`))
	require.Equal(t, 1, strings.Count(recorder.Body.String(), `"content":"ready"`))
}

func TestOpenAIAnthropicEventsStartSemanticOutput(t *testing.T) {
	index := 0
	tests := []struct {
		name   string
		events []apicompat.AnthropicStreamEvent
		want   bool
	}{
		{
			name:   "message lifecycle",
			events: []apicompat.AnthropicStreamEvent{{Type: "message_start"}},
			want:   false,
		},
		{
			name: "empty text block start",
			events: []apicompat.AnthropicStreamEvent{{
				Type:         "content_block_start",
				Index:        &index,
				ContentBlock: &apicompat.AnthropicContentBlock{Type: "text"},
			}},
			want: true,
		},
		{
			name: "text delta",
			events: []apicompat.AnthropicStreamEvent{{
				Type:  "content_block_delta",
				Index: &index,
				Delta: &apicompat.AnthropicDelta{Type: "text_delta", Text: "ready"},
			}},
			want: true,
		},
		{
			name: "tool block start",
			events: []apicompat.AnthropicStreamEvent{{
				Type:         "content_block_start",
				Index:        &index,
				ContentBlock: &apicompat.AnthropicContentBlock{Type: "tool_use", Name: "lookup"},
			}},
			want: true,
		},
		{
			name:   "terminal lifecycle",
			events: []apicompat.AnthropicStreamEvent{{Type: "message_delta"}, {Type: "message_stop"}},
			want:   false,
		},
		{
			name:   "error and content stop",
			events: []apicompat.AnthropicStreamEvent{{Type: "error"}, {Type: "content_block_stop", Index: &index}},
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, openAIAnthropicEventsStartSemanticOutput(tt.events))
		})
	}
}

func TestStreamRawChatCompletionsFirstSemanticOutput(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		failAfter  int
		wantNotify int32
		wantTTFT   bool
	}{
		{
			name: "role and finish chunks stay non semantic",
			body: strings.Join([]string{
				`data: {"id":"chatcmpl_empty","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
				``,
				`data: {"id":"chatcmpl_empty","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				``,
				`data: [DONE]`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 0,
			wantTTFT:   false,
		},
		{
			name: "content chunk commits semantic delivery",
			body: strings.Join([]string{
				`data: {"id":"chatcmpl_text","choices":[{"index":0,"delta":{"content":"ready"},"finish_reason":null}]}`,
				``,
				`data: [DONE]`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 1,
			wantTTFT:   true,
		},
		{
			name: "failed content write does not commit delivery",
			body: strings.Join([]string{
				`data: {"id":"chatcmpl_failed_write","choices":[{"index":0,"delta":{"content":"not-delivered"},"finish_reason":null}]}`,
				``,
				`data: [DONE]`,
				``,
			}, "\n"),
			failAfter:  0,
			wantNotify: 0,
			wantTTFT:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, callbacks := openAISemanticPathTestContext()
			c, _ := newOpenAISemanticPathGinContext(ctx, tt.failAfter)
			resp := newOpenAISemanticPathResponse(ctx, tt.body)
			svc := &OpenAIGatewayService{}

			result, err := svc.streamRawChatCompletions(
				c,
				resp,
				&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
				"gpt-5.4",
				"gpt-5.4",
				"gpt-5.4",
				nil,
				nil,
				time.Now(),
				0,
			)

			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tt.wantNotify, callbacks.Load())
			require.Equal(t, tt.wantTTFT, result.FirstTokenMs != nil)
		})
	}
}

func TestOpenAIChatRawChunkStartsSemanticOutput(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    bool
	}{
		{name: "role only", payload: `{"choices":[{"delta":{"role":"assistant"}}]}`, want: false},
		{name: "usage only", payload: `{"choices":[],"usage":{"prompt_tokens":1}}`, want: false},
		{name: "empty content", payload: `{"choices":[{"delta":{"content":""}}]}`, want: false},
		{name: "content", payload: `{"choices":[{"delta":{"content":"ready"}}]}`, want: true},
		{name: "reasoning", payload: `{"choices":[{"delta":{"reasoning_content":"thinking"}}]}`, want: true},
		{name: "tool call", payload: `{"choices":[{"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":""}}]}}]}`, want: true},
		{name: "legacy function call", payload: `{"choices":[{"delta":{"function_call":{"name":"lookup","arguments":""}}}]}`, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, openAIChatRawChunkStartsSemanticOutput(tt.payload))
		})
	}
}

func TestHandleStreamingResponsePassthroughFirstSemanticOutput(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		failAfter  int
		wantNotify int32
		wantTTFT   bool
	}{
		{
			name: "preamble and empty incomplete terminal stay non semantic",
			body: strings.Join([]string{
				`data: {"type":"response.created","response":{"id":"resp_empty","status":"in_progress","output":[]}}`,
				``,
				`data: {"type":"response.incomplete","response":{"id":"resp_empty","status":"incomplete","output":[],"usage":{"input_tokens":3,"output_tokens":0,"total_tokens":3}}}`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 0,
			wantTTFT:   false,
		},
		{
			name: "output delta commits semantic delivery",
			body: strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"ready"}`,
				``,
				`data: {"type":"response.completed","response":{"id":"resp_text","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
				``,
			}, "\n"),
			failAfter:  -1,
			wantNotify: 1,
			wantTTFT:   true,
		},
		{
			name: "failed output write does not commit delivery",
			body: strings.Join([]string{
				`data: {"type":"response.output_text.delta","delta":"not-delivered"}`,
				``,
				`data: {"type":"response.completed","response":{"id":"resp_failed_write","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
				``,
			}, "\n"),
			failAfter:  0,
			wantNotify: 0,
			wantTTFT:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, callbacks := openAISemanticPathTestContext()
			c, _ := newOpenAISemanticPathGinContext(ctx, tt.failAfter)
			resp := newOpenAISemanticPathResponse(ctx, tt.body)
			svc := &OpenAIGatewayService{}

			result, err := svc.handleStreamingResponsePassthrough(
				ctx,
				resp,
				c,
				&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
				time.Now(),
				"gpt-5.4",
				"gpt-5.4",
			)

			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tt.wantNotify, callbacks.Load())
			require.Equal(t, tt.wantTTFT, result.firstTokenMs != nil)
		})
	}
}

func TestIncompleteSemanticSSEReadDoesNotCommitFirstSemanticOutput(t *testing.T) {
	const partialEvent = `data: {"type":"response.output_text.delta","delta":"partial"}` + "\n"
	const partialChatEvent = `data: {"id":"chatcmpl_partial","choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}` + "\n"

	t.Run("responses", func(t *testing.T) {
		ctx, callbacks := openAISemanticPathTestContext()
		c, _ := newOpenAISemanticPathGinContext(ctx, -1)
		resp := newOpenAISemanticPathErrorResponse(ctx, partialEvent, context.Canceled)
		svc := &OpenAIGatewayService{toolCorrector: NewCodexToolCorrector()}

		_, err := svc.handleStreamingResponse(
			ctx,
			resp,
			c,
			&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
			time.Now(),
			"gpt-5.4",
			"gpt-5.4",
		)

		require.Error(t, err)
		require.Zero(t, callbacks.Load())
	})

	t.Run("raw chat completions", func(t *testing.T) {
		ctx, callbacks := openAISemanticPathTestContext()
		c, _ := newOpenAISemanticPathGinContext(ctx, -1)
		resp := newOpenAISemanticPathErrorResponse(ctx, partialChatEvent, context.Canceled)
		svc := &OpenAIGatewayService{}

		result, err := svc.streamRawChatCompletions(
			c,
			resp,
			&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
			"gpt-5.4",
			"gpt-5.4",
			"gpt-5.4",
			nil,
			nil,
			time.Now(),
			0,
		)

		require.NoError(t, err)
		require.NotNil(t, result)
		require.Zero(t, callbacks.Load())
	})

	t.Run("passthrough", func(t *testing.T) {
		ctx, callbacks := openAISemanticPathTestContext()
		c, _ := newOpenAISemanticPathGinContext(ctx, -1)
		resp := newOpenAISemanticPathErrorResponse(ctx, partialEvent, context.Canceled)
		svc := &OpenAIGatewayService{}

		_, err := svc.handleStreamingResponsePassthrough(
			ctx,
			resp,
			c,
			&Account{ID: 1, Platform: PlatformOpenAI, Name: "semantic-test"},
			time.Now(),
			"gpt-5.4",
			"gpt-5.4",
		)

		require.Error(t, err)
		require.Zero(t, callbacks.Load())
	})
}

func TestRawChatMissingModelLossFirstWritesNoResponse(t *testing.T) {
	ctx, state := openAILossFirstCapacityContext()
	c, recorder := newOpenAISemanticPathGinContext(ctx, -1)

	result, err := (&OpenAIGatewayService{}).forwardAsRawChatCompletions(
		ctx,
		c,
		&Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		[]byte(`{}`),
		"",
	)

	require.Nil(t, result)
	require.ErrorIs(t, err, ErrUpstreamAccountSlotLeaseLost)
	require.False(t, state.DownstreamOutputDelivered())
	require.Empty(t, recorder.Body.String())
}

func TestFastPolicyRejectionLossFirstWritesNoResponse(t *testing.T) {
	settings := &OpenAIFastPolicySettings{
		Rules: []OpenAIFastPolicyRule{{
			ServiceTier:    OpenAIFastTierPriority,
			Action:         BetaPolicyActionBlock,
			Scope:          BetaPolicyScopeAll,
			ErrorMessage:   "priority blocked",
			ModelWhitelist: []string{"gpt-5.5"},
			FallbackAction: BetaPolicyActionPass,
		}},
	}

	t.Run("chat completions", func(t *testing.T) {
		ctx, state := openAILossFirstCapacityContext()
		c, recorder := newOpenAISemanticPathGinContext(ctx, -1)
		svc := newOpenAIGatewayServiceWithSettings(t, settings)

		result, err := svc.ForwardAsChatCompletions(
			ctx,
			c,
			&Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
			[]byte(`{"model":"gpt-5.5","service_tier":"priority","messages":[{"role":"user","content":"hello"}]}`),
			"",
			"",
		)

		require.Nil(t, result)
		require.ErrorIs(t, err, ErrUpstreamAccountSlotLeaseLost)
		require.False(t, state.DownstreamOutputDelivered())
		require.Empty(t, recorder.Body.String())
	})

	t.Run("anthropic messages", func(t *testing.T) {
		ctx, state := openAILossFirstCapacityContext()
		c, recorder := newOpenAISemanticPathGinContext(ctx, -1)
		c.Request.Header.Set("anthropic-beta", "fast-mode-2026-02-01")
		svc := newOpenAIGatewayServiceWithSettings(t, settings)

		result, err := svc.ForwardAsAnthropic(
			ctx,
			c,
			&Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
			[]byte(`{"model":"gpt-5.5","max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`),
			"",
			"",
		)

		require.Nil(t, result)
		require.ErrorIs(t, err, ErrUpstreamAccountSlotLeaseLost)
		require.False(t, state.DownstreamOutputDelivered())
		require.Empty(t, recorder.Body.String())
	})
}

func TestOpenAIImagesOAuthTerminalErrorOutputFence(t *testing.T) {
	const failedEvent = `data: {"type":"response.failed","response":{"id":"resp_failed","error":{"type":"invalid_request_error","code":"content_policy_violation","message":"blocked"}}}` + "\n\n"

	t.Run("loss first writes zero bytes", func(t *testing.T) {
		ctx, state := openAILossFirstCapacityContext()
		c, recorder := newOpenAISemanticPathGinContext(ctx, -1)
		resp := newOpenAISemanticPathResponse(ctx, failedEvent)

		_, imageCount, _, _, err := (&OpenAIGatewayService{}).handleOpenAIImagesOAuthStreamingResponse(
			resp,
			c,
			time.Now(),
			"b64_json",
			"image_generation",
			"gpt-image-2",
		)

		require.ErrorIs(t, err, ErrUpstreamAccountSlotLeaseLost)
		require.Zero(t, imageCount)
		require.False(t, state.DownstreamOutputDelivered())
		require.Empty(t, recorder.Body.String())
	})

	t.Run("writer first fences later loss", func(t *testing.T) {
		state := NewOpenAIAttemptLeaseState()
		ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {})
		c, recorder := newOpenAISemanticPathGinContext(ctx, -1)
		resp := newOpenAISemanticPathResponse(ctx, failedEvent)

		_, imageCount, _, _, err := (&OpenAIGatewayService{}).handleOpenAIImagesOAuthStreamingResponse(
			resp,
			c,
			time.Now(),
			"b64_json",
			"image_generation",
			"gpt-image-2",
		)

		var canceled atomic.Bool
		state.RequestCancelIfOutputMissing(func() { canceled.Store(true) })
		require.Error(t, err)
		require.Zero(t, imageCount)
		require.True(t, state.DownstreamOutputDelivered())
		require.False(t, state.SemanticOutputDelivered())
		require.False(t, canceled.Load())
		require.Contains(t, recorder.Body.String(), `event: error`)
	})

	t.Run("partial terminal write records downstream output", func(t *testing.T) {
		state := NewOpenAIAttemptLeaseState()
		ctx := WithOpenAIFirstSemanticOutputState(context.Background(), state, func(OpenAIFirstSemanticOutput) {})
		c, recorder := newOpenAISemanticPathGinContext(ctx, -1)
		c.Writer = &openAIFinalOutputFailingWriter{
			ResponseWriter: c.Writer,
			err:            errors.New("partial image event write"),
			partialBytes:   2,
		}
		resp := newOpenAISemanticPathResponse(ctx, failedEvent)

		_, imageCount, _, _, err := (&OpenAIGatewayService{}).handleOpenAIImagesOAuthStreamingResponse(
			resp,
			c,
			time.Now(),
			"b64_json",
			"image_generation",
			"gpt-image-2",
		)

		require.Error(t, err)
		require.Zero(t, imageCount)
		require.True(t, state.DownstreamOutputDelivered())
		require.False(t, state.SemanticOutputDelivered())
		require.NotEmpty(t, recorder.Body.String())
	})
}

func TestOpenAIImagesOAuthCapacityRejectionDoesNotCountCompletedImage(t *testing.T) {
	const completedEvent = `data: {"type":"response.completed","response":{"id":"resp_image","created_at":1,"output":[{"type":"image_generation_call","id":"img_1","result":"aW1hZ2U="}]}}` + "\n\n"
	ctx, state := openAILossFirstCapacityContext()
	c, recorder := newOpenAISemanticPathGinContext(ctx, -1)
	resp := newOpenAISemanticPathResponse(ctx, completedEvent)

	_, imageCount, _, _, err := (&OpenAIGatewayService{}).handleOpenAIImagesOAuthStreamingResponse(
		resp,
		c,
		time.Now(),
		"b64_json",
		"image_generation",
		"gpt-image-2",
	)

	require.ErrorIs(t, err, ErrUpstreamAccountSlotLeaseLost)
	require.Zero(t, imageCount)
	require.False(t, state.DownstreamOutputDelivered())
	require.Empty(t, recorder.Body.String())
}

func openAILossFirstCapacityContext() (context.Context, *OpenAIAttemptLeaseState) {
	base, cancel := context.WithCancelCause(context.Background())
	state := NewOpenAIAttemptLeaseState()
	ctx := WithOpenAIFirstSemanticOutputState(base, state, func(OpenAIFirstSemanticOutput) {})
	state.RequestCancelIfOutputMissing(func() { cancel(ErrUpstreamAccountSlotLeaseLost) })
	return ctx, state
}

func openAISemanticPathTestContext() (context.Context, *atomic.Int32) {
	callbacks := &atomic.Int32{}
	ctx := WithOpenAIFirstSemanticOutputCallback(context.Background(), func(OpenAIFirstSemanticOutput) {
		callbacks.Add(1)
	})
	return ctx, callbacks
}

func newOpenAISemanticPathGinContext(ctx context.Context, failAfter int) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	if failAfter >= 0 {
		c.Writer = &openAISemanticPathFailingWriter{ResponseWriter: c.Writer, failAfter: failAfter}
	}
	return c, recorder
}

func newOpenAISemanticPathResponse(ctx context.Context, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil).WithContext(ctx),
	}
}

func newOpenAISemanticPathErrorResponse(ctx context.Context, body string, readErr error) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body: &openAISemanticPathReadError{
			payload: []byte(body),
			err:     readErr,
		},
		Request: httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil).WithContext(ctx),
	}
}
