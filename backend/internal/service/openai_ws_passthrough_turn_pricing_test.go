package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// startPassthroughHookRecordingServer 与 startPassthroughLifecycleServer 相同，
// 但把一组会记录调用的 hooks 传给 ingress，用于观察透传路径的 turn 回调。
func startPassthroughHookRecordingServer(
	t *testing.T,
	controlCtx context.Context,
	svc *OpenAIGatewayService,
	account *Account,
	hooks *OpenAIWSIngressHooks,
) (*httptest.Server, <-chan error) {
	t.Helper()
	serverErr := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			serverErr <- err
			return
		}
		defer func() { _ = conn.CloseNow() }()

		msgType, firstMessage, err := ReadOpenAIWSClientMessage(
			controlCtx,
			conn,
			3*time.Second,
			coderws.StatusPolicyViolation,
			"missing first response.create message",
		)
		if err != nil {
			serverErr <- err
			return
		}
		if msgType != coderws.MessageText {
			serverErr <- errors.New("first message was not text")
			return
		}

		recorder := httptest.NewRecorder()
		ginCtx, _ := gin.CreateTestContext(recorder)
		req := r.Clone(controlCtx)
		req.Header = req.Header.Clone()
		ginCtx.Request = req
		serverErr <- svc.ProxyResponsesWebSocketFromClient(controlCtx, ginCtx, conn, account, "sk-test", firstMessage, hooks)
	}))
	return server, serverErr
}

type passthroughPricingTurnAttempt struct {
	ctx       context.Context
	mu        sync.Mutex
	finished  int
	abandoned int
}

func (a *passthroughPricingTurnAttempt) Context() context.Context {
	if a == nil || a.ctx == nil {
		return context.Background()
	}
	return a.ctx
}

func (a *passthroughPricingTurnAttempt) SemanticDelivered(time.Duration) {}

func (a *passthroughPricingTurnAttempt) Finish(*OpenAIForwardResult, error) {
	a.mu.Lock()
	a.finished++
	a.mu.Unlock()
}

func (a *passthroughPricingTurnAttempt) Abandon(error) {
	a.mu.Lock()
	a.abandoned++
	a.mu.Unlock()
}

// Passthrough must freeze pricing and create an admission attempt before the
// first upstream operation, then finish that exact attempt before AfterTurn.
func TestPassthroughIngressCallsFullTurnLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controlCtx, cancelControl := context.WithCancelCause(context.Background())
	defer cancelControl(context.Canceled)

	upstream := newStagedPassthroughConn()
	upstream.Send(`{"type":"response.completed","response":{"id":"resp_pricing","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`)

	var hooksMu sync.Mutex
	beforeTurnCalls := 0
	beginTurnCalls := 0
	afterTurnCalls := 0
	attempt := &passthroughPricingTurnAttempt{ctx: context.Background()}
	hooks := &OpenAIWSIngressHooks{
		BeforeTurn: func(int) error {
			hooksMu.Lock()
			beforeTurnCalls++
			hooksMu.Unlock()
			return nil
		},
		BeginTurn: func(int, []byte, string) (OpenAIWSTurnAttempt, error) {
			hooksMu.Lock()
			beginTurnCalls++
			hooksMu.Unlock()
			return attempt, nil
		},
		AfterTurn: func(int, *OpenAIForwardResult, error) {
			hooksMu.Lock()
			afterTurnCalls++
			hooksMu.Unlock()
		},
	}

	server, serverErr := startPassthroughHookRecordingServer(
		t,
		controlCtx,
		newPassthroughLifecycleService(passthroughLifecycleConfig(), upstream),
		passthroughLifecycleAccount(),
		hooks,
	)
	defer server.Close()
	clientConn := dialPassthroughLifecycleClient(t, server)
	defer func() { _ = clientConn.CloseNow() }()

	event, err := readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())

	// 等待连接自然结束（inter-turn idle 超时），确保 AfterTurn 已提交。
	_, _ = readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	select {
	case <-serverErr:
	case <-time.After(3 * time.Second):
		t.Fatal("passthrough ingress did not exit")
	}

	hooksMu.Lock()
	gotBefore, gotBegin, gotAfter := beforeTurnCalls, beginTurnCalls, afterTurnCalls
	hooksMu.Unlock()
	attempt.mu.Lock()
	gotFinished, gotAbandoned := attempt.finished, attempt.abandoned
	attempt.mu.Unlock()

	require.Equal(t, 1, gotBefore)
	require.Equal(t, 1, gotBegin)
	require.Equal(t, 1, gotAfter)
	require.Equal(t, 1, gotFinished)
	require.Zero(t, gotAbandoned)
}

func TestPassthroughIngressReacquiresLifecycleForEachTurn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controlCtx, cancelControl := context.WithCancelCause(context.Background())
	defer cancelControl(context.Canceled)

	upstream := newStagedPassthroughConn()
	upstream.Send(`{"type":"response.completed","response":{"id":"resp_turn_1","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`)

	var hooksMu sync.Mutex
	beforeTurns := make([]int, 0, 2)
	beginTurns := make([]int, 0, 2)
	afterTurns := make([]int, 0, 2)
	attempts := make([]*passthroughPricingTurnAttempt, 0, 2)
	hooks := &OpenAIWSIngressHooks{
		BeforeTurn: func(turn int) error {
			hooksMu.Lock()
			beforeTurns = append(beforeTurns, turn)
			hooksMu.Unlock()
			return nil
		},
		BeginTurn: func(turn int, _ []byte, _ string) (OpenAIWSTurnAttempt, error) {
			attempt := &passthroughPricingTurnAttempt{ctx: context.Background()}
			hooksMu.Lock()
			beginTurns = append(beginTurns, turn)
			attempts = append(attempts, attempt)
			hooksMu.Unlock()
			return attempt, nil
		},
		AfterTurn: func(turn int, _ *OpenAIForwardResult, _ error) {
			hooksMu.Lock()
			afterTurns = append(afterTurns, turn)
			hooksMu.Unlock()
		},
	}

	server, serverErr := startPassthroughHookRecordingServer(
		t,
		controlCtx,
		newPassthroughLifecycleService(passthroughLifecycleConfig(), upstream),
		passthroughLifecycleAccount(),
		hooks,
	)
	defer server.Close()
	clientConn := dialPassthroughLifecycleClient(t, server)
	defer func() { _ = clientConn.CloseNow() }()

	require.Equal(t, "response.create", gjson.GetBytes(requirePassthroughUpstreamWrite(t, upstream, time.Second), "type").String())
	first, err := readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "resp_turn_1", gjson.GetBytes(first, "response.id").String())

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","previous_response_id":"resp_turn_1"}`))
	cancelWrite()
	require.NoError(t, err)
	require.Equal(t, "response.create", gjson.GetBytes(requirePassthroughUpstreamWrite(t, upstream, time.Second), "type").String())
	upstream.Send(`{"type":"response.completed","response":{"id":"resp_turn_2","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`)
	second, err := readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "resp_turn_2", gjson.GetBytes(second, "response.id").String())

	_ = clientConn.Close(coderws.StatusNormalClosure, "")
	select {
	case <-serverErr:
	case <-time.After(3 * time.Second):
		t.Fatal("passthrough ingress did not exit")
	}

	hooksMu.Lock()
	gotBefore := append([]int(nil), beforeTurns...)
	gotBegin := append([]int(nil), beginTurns...)
	gotAfter := append([]int(nil), afterTurns...)
	gotAttempts := append([]*passthroughPricingTurnAttempt(nil), attempts...)
	hooksMu.Unlock()
	require.Equal(t, []int{1, 2}, gotBefore)
	require.Equal(t, []int{1, 2}, gotBegin)
	require.Equal(t, []int{1, 2}, gotAfter)
	require.Len(t, gotAttempts, 2)
	for _, attempt := range gotAttempts {
		attempt.mu.Lock()
		require.Equal(t, 1, attempt.finished)
		require.Zero(t, attempt.abandoned)
		attempt.mu.Unlock()
	}
}
