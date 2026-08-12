package openai_ws_v2

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/tidwall/gjson"
)

type FrameConn interface {
	ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error)
	WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error
	Close() error
}

type Usage struct {
	InputTokens                 int
	OutputTokens                int
	CacheCreationInputTokens    int
	CacheReadInputTokens        int
	CacheReadInputTokensPresent bool
	ImageOutputTokens           int
}

type RelayResult struct {
	RequestModel            string
	ResponseModel           string
	ResponseModelConflict   bool
	Usage                   Usage
	RequestID               string
	TerminalEventType       string
	FirstTokenMs            *int
	Duration                time.Duration
	ClientToUpstreamFrames  int64
	UpstreamToClientFrames  int64
	DroppedDownstreamFrames int64
}

type RelayTurnResult struct {
	RequestModel           string
	ResponseModel          string
	ResponseModelConflict  bool
	Usage                  Usage
	RequestID              string
	TerminalEventType      string
	Duration               time.Duration
	FirstTokenMs           *int
	TerminalWriteAttempted bool
	TerminalDelivered      bool
	TerminalWriteError     error
	DownstreamDropped      bool
	TerminalSemantic       bool
}

type RelayExit struct {
	Stage           string
	Err             error
	Graceful        bool
	WroteDownstream bool
}

type RelayOptions struct {
	WriteTimeout                time.Duration
	IdleTimeout                 time.Duration
	UpstreamDrainTimeout        time.Duration
	ResolveUpstreamDrainTimeout func() time.Duration
	// PreserveLegacySemantics is resolved per logical turn. It keeps HEAD's
	// EOF, stage, drain and duplicate/drop behavior outside active admission.
	PreserveLegacySemantics         func() bool
	FirstMessageType                coderws.MessageType
	FirstMessageSent                bool
	FirstMessageSentAt              time.Time
	StartClientAfterFirstDownstream bool
	OnUsageParseFailure             func(eventType string, usageRaw string)
	OnTurnComplete                  func(turn RelayTurnResult)
	BeforeWriteClient               func(msgType coderws.MessageType, payload []byte, wroteDownstream bool) error
	BeforeActualClientWrite         func(msgType coderws.MessageType, payload []byte) error
	BeforeClientWrite               func(msgType coderws.MessageType, payload []byte)
	AfterClientWrite                func(msgType coderws.MessageType, payload []byte, writeErr error)
	BeforeRelayCancel               func(exit RelayExit)
	ReadClientFrame                 func(ctx context.Context, clientConn FrameConn) (coderws.MessageType, []byte, error)
	UpstreamWriteContext            func(msgType coderws.MessageType, payload []byte) context.Context
	AfterWriteUpstream              func(msgType coderws.MessageType, payload []byte, sentAt time.Time, writeErr error)
	IsSemanticOutput                func(payload []byte) bool
	OnTrace                         func(event RelayTraceEvent)
	Now                             func() time.Time
}

type RelayTraceEvent struct {
	Stage           string
	Direction       string
	MessageType     string
	PayloadBytes    int
	Graceful        bool
	WroteDownstream bool
	Error           string
}

type relayState struct {
	usage             Usage
	requestModelMu    sync.RWMutex
	requestModel      string
	lastResponseID    string
	lastResponseModel string
	responseConflict  bool
	terminalEventType string
	firstTokenMs      *int
	turnTimingMu      sync.Mutex
	turnTimingByID    map[string]*relayTurnTiming
	pendingTurnTiming []*relayTurnTiming
	activeTurn        *relayTurnTiming
	completedIDs      map[string]struct{}
	completedIDOrder  []string
	terminalDelivery  atomic.Int32
	preserveLegacy    func() bool
}

type relayExitSignal struct {
	stage                   string
	err                     error
	graceful                bool
	downstreamLost          bool
	upstreamReaderContinues bool
	wroteDownstream         bool
}

type observedUpstreamEvent struct {
	terminal         bool
	eventType        string
	responseID       string
	requestModel     string
	usage            Usage
	responseModel    string
	responseConflict bool
	duration         time.Duration
	firstToken       *int
	duplicate        bool
	semantic         bool
}

type relayTurnTiming struct {
	startAt               time.Time
	writeStartedAt        time.Time
	responseID            string
	requestModel          string
	firstTokenMs          *int
	firstResponseModel    string
	terminalResponseModel string
	responseModelConflict bool
}

const relayCompletedResponseIDLimit = 256

const relayUpstreamDrainTimeoutDefault = 1200 * time.Millisecond

var errRelayUpstreamDrainTimeout = errors.New("upstream drain timed out before terminal event")
var errRelayUpstreamClosedBeforeTerminal = errors.New("upstream closed before terminal event")

type relayTerminalDelivery struct {
	writeAttempted bool
	delivered      bool
	writeErr       error
	dropped        bool
}

func Relay(
	ctx context.Context,
	clientConn FrameConn,
	upstreamConn FrameConn,
	firstClientMessage []byte,
	options RelayOptions,
) (RelayResult, *RelayExit) {
	result := RelayResult{RequestModel: strings.TrimSpace(gjson.GetBytes(firstClientMessage, "model").String())}
	if clientConn == nil || upstreamConn == nil {
		return result, &RelayExit{Stage: "relay_init", Err: errors.New("relay connection is nil")}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	nowFn := options.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	writeTimeout := options.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = 2 * time.Minute
	}
	firstMessageType := options.FirstMessageType
	if firstMessageType != coderws.MessageBinary {
		firstMessageType = coderws.MessageText
	}
	startAt := nowFn()
	state := &relayState{
		requestModel:   result.RequestModel,
		preserveLegacy: options.PreserveLegacySemantics,
	}
	onTrace := options.OnTrace

	relayCtx, relayCancel := context.WithCancel(ctx)
	defer relayCancel()

	lastActivity := atomic.Int64{}
	lastActivity.Store(nowFn().UnixNano())
	markActivity := func() {
		lastActivity.Store(nowFn().UnixNano())
	}

	writeUpstream := func(parent context.Context, msgType coderws.MessageType, payload []byte) error {
		if parent == nil {
			parent = relayCtx
		}
		writeCtx, cancel := context.WithTimeout(parent, writeTimeout)
		defer cancel()
		return upstreamConn.WriteFrame(writeCtx, msgType, payload)
	}
	writeClientFrameUpstream := func(msgType coderws.MessageType, payload []byte) error {
		if state.preserveLegacySemantics() {
			if msgType == coderws.MessageText && strings.TrimSpace(gjson.GetBytes(payload, "type").String()) == "response.create" {
				state.setRequestModel(strings.TrimSpace(gjson.GetBytes(payload, "model").String()))
			}
			return writeUpstream(relayCtx, msgType, payload)
		}
		writeParent := relayCtx
		stopMergedContext := func() {}
		if options.UpstreamWriteContext != nil {
			writeParent, stopMergedContext = mergeRelayContexts(
				relayCtx,
				options.UpstreamWriteContext(msgType, payload),
			)
		}
		defer stopMergedContext()
		sentAt, writeErr := writeTrackedUpstreamFrame(state, msgType, payload, nowFn, func() error {
			return writeUpstream(writeParent, msgType, payload)
		})
		if options.AfterWriteUpstream != nil {
			options.AfterWriteUpstream(msgType, payload, sentAt, writeErr)
		}
		return writeErr
	}
	writeClient := func(msgType coderws.MessageType, payload []byte) error {
		// 下行写超时故意不挂在 relayCtx 上：coder/websocket 在已武装的 write
		// ctx 被取消时会直接硬关连接（context.AfterFunc 的 stop 不等待执行中
		// 的回调），外部取消若落在一次已成功写入的解除武装窗口内，会连同尚未
		// 发出的 close 帧一起冲掉，客户端只能看到裸 EOF 而收不到关闭码。与读
		// 侧 conn.Read(context.Background()) 同理，取消路径的连接回收由各退出
		// 分支的显式 Close/CloseNow 兜底。
		writeCtx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		return clientConn.WriteFrame(writeCtx, msgType, payload)
	}

	clientToUpstreamFrames := &atomic.Int64{}
	upstreamToClientFrames := &atomic.Int64{}
	droppedDownstreamFrames := &atomic.Int64{}
	emitRelayTrace(onTrace, RelayTraceEvent{
		Stage:        "relay_start",
		PayloadBytes: len(firstClientMessage),
		MessageType:  relayMessageTypeString(firstMessageType),
	})

	firstMessageSentAt := options.FirstMessageSentAt
	if options.FirstMessageSent {
		if firstMessageSentAt.IsZero() {
			firstMessageSentAt = startAt
		}
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:        "write_first_message_skipped",
			Direction:    "client_to_upstream",
			MessageType:  relayMessageTypeString(firstMessageType),
			PayloadBytes: len(firstClientMessage),
		})
	} else {
		var firstWriteErr error
		if state.preserveLegacySemantics() {
			firstWriteErr = writeUpstream(relayCtx, firstMessageType, firstClientMessage)
			if firstWriteErr == nil {
				firstMessageSentAt = nowFn()
			}
		} else {
			firstMessageSentAt, firstWriteErr = writeTrackedUpstreamFrame(
				state,
				firstMessageType,
				firstClientMessage,
				nowFn,
				func() error { return writeUpstream(relayCtx, firstMessageType, firstClientMessage) },
			)
			if options.AfterWriteUpstream != nil {
				options.AfterWriteUpstream(firstMessageType, firstClientMessage, firstMessageSentAt, firstWriteErr)
			}
		}
		if firstWriteErr != nil {
			result.Duration = nowFn().Sub(startAt)
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:        "write_first_message_failed",
				Direction:    "client_to_upstream",
				MessageType:  relayMessageTypeString(firstMessageType),
				PayloadBytes: len(firstClientMessage),
				Error:        firstWriteErr.Error(),
			})
			return result, &RelayExit{Stage: "write_upstream", Err: firstWriteErr}
		}
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:        "write_first_message_ok",
			Direction:    "client_to_upstream",
			MessageType:  relayMessageTypeString(firstMessageType),
			PayloadBytes: len(firstClientMessage),
		})
	}
	if options.FirstMessageSent && !state.preserveLegacySemantics() {
		recordSuccessfulResponseCreate(state, firstMessageType, firstClientMessage, firstMessageSentAt)
	}
	clientToUpstreamFrames.Add(1)
	markActivity()

	exitCh := make(chan relayExitSignal, 3)
	dropDownstreamWrites := atomic.Bool{}
	clientReaderStarted := atomic.Bool{}
	startClientReader := func() {
		if !clientReaderStarted.CompareAndSwap(false, true) {
			return
		}
		go runClientToUpstream(relayCtx, clientConn, options.ReadClientFrame, writeClientFrameUpstream, markActivity, clientToUpstreamFrames, onTrace, exitCh)
	}
	if !options.StartClientAfterFirstDownstream {
		startClientReader()
	}
	go runUpstreamToClient(
		relayCtx,
		upstreamConn,
		writeClient,
		startAt,
		nowFn,
		state,
		options.OnUsageParseFailure,
		options.IsSemanticOutput,
		options.OnTurnComplete,
		options.BeforeWriteClient,
		options.BeforeActualClientWrite,
		options.BeforeClientWrite,
		options.AfterClientWrite,
		func(msgType coderws.MessageType, payload []byte) {
			if options.StartClientAfterFirstDownstream {
				startClientReader()
			}
		},
		&dropDownstreamWrites,
		upstreamToClientFrames,
		droppedDownstreamFrames,
		markActivity,
		onTrace,
		exitCh,
	)
	go runIdleWatchdog(relayCtx, nowFn, options.IdleTimeout, &lastActivity, onTrace, exitCh)

	firstExit := <-exitCh
	// An outer ingress cancellation is a control-plane close, not a graceful
	// upstream disconnect. Leave the client connection open here so the
	// adapter can emit the precise lease/request close code. Internal
	// relayCancel does not cancel ctx and therefore does not take this path.
	if ctx.Err() != nil {
		firstExit.graceful = false
	}
	emitRelayTrace(onTrace, RelayTraceEvent{
		Stage:           "first_exit",
		Direction:       relayDirectionFromStage(firstExit.stage),
		Graceful:        firstExit.graceful,
		WroteDownstream: firstExit.wroteDownstream,
		Error:           relayErrorString(firstExit.err),
	})
	if options.BeforeRelayCancel != nil {
		options.BeforeRelayCancel(RelayExit{
			Stage:           firstExit.stage,
			Err:             firstExit.err,
			Graceful:        firstExit.graceful,
			WroteDownstream: firstExit.wroteDownstream,
		})
	}
	combinedWroteDownstream := firstExit.wroteDownstream
	secondExit := relayExitSignal{graceful: true}
	hasSecondExit := false
	legacySemantics := state.preserveLegacySemantics()
	clientDisconnected := (firstExit.stage == "read_client" && firstExit.graceful) || firstExit.downstreamLost

	if legacySemantics {
		// HEAD behavior: only a graceful client read EOF enters best-effort
		// drain, and a drain timeout is intentionally silent.
		if firstExit.stage == "read_client" && firstExit.graceful {
			dropDownstreamWrites.Store(true)
			secondExit, hasSecondExit = waitRelayExit(exitCh, resolveRelayUpstreamDrainTimeout(options))
		} else {
			relayCancel()
			_ = upstreamConn.Close()
			if clientReaderStarted.Load() {
				secondExit, hasSecondExit = waitRelayExit(exitCh, 200*time.Millisecond)
			}
		}
	} else {
		// A downstream read or write failure represents the same client
		// disconnect for active admission. Keep the upstream reader alive until
		// terminal, explicit failure, or the configured drain deadline.
		if clientDisconnected && relayHasActiveTurn(state) {
			dropDownstreamWrites.Store(true)
			secondExit, hasSecondExit = waitRelayDrainExit(exitCh, resolveRelayUpstreamDrainTimeout(options))
			if !hasSecondExit {
				secondExit = relayExitSignal{
					stage: "drain_timeout",
					err:   errRelayUpstreamDrainTimeout,
				}
				hasSecondExit = true
			}
		} else {
			relayCancel()
			_ = upstreamConn.Close()
			if clientReaderStarted.Load() {
				secondExit, hasSecondExit = waitRelayExit(exitCh, 200*time.Millisecond)
			}
		}
	}
	if hasSecondExit {
		combinedWroteDownstream = combinedWroteDownstream || secondExit.wroteDownstream
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "second_exit",
			Direction:       relayDirectionFromStage(secondExit.stage),
			Graceful:        secondExit.graceful,
			WroteDownstream: secondExit.wroteDownstream,
			Error:           relayErrorString(secondExit.err),
		})
	}

	relayCancel()
	_ = upstreamConn.Close()

	enrichResult(&result, state, nowFn().Sub(startAt))
	result.ClientToUpstreamFrames = clientToUpstreamFrames.Load()
	result.UpstreamToClientFrames = upstreamToClientFrames.Load()
	result.DroppedDownstreamFrames = droppedDownstreamFrames.Load()
	if legacySemantics {
		return finishRelayWithLegacySemantics(clientConn, options, onTrace, result, firstExit, secondExit, hasSecondExit, combinedWroteDownstream)
	}
	activeTurnRemaining := relayHasActiveTurn(state)
	if clientDisconnected && !activeTurnRemaining {
		// A downstream write failure is still the observable relay error even
		// when the sole upstream reader successfully drains a later terminal and
		// settles usage. A read-side client EOF, by contrast, is a graceful
		// disconnect once the active turn has reached terminal.
		writeExit := relayExitSignal{}
		hasWriteExit := false
		if firstExit.stage == "write_client" {
			writeExit, hasWriteExit = firstExit, true
		} else if hasSecondExit && secondExit.stage == "write_client" {
			writeExit, hasWriteExit = secondExit, true
		}
		if hasWriteExit {
			return result, &RelayExit{
				Stage:           writeExit.stage,
				Err:             writeExit.err,
				Graceful:        writeExit.graceful,
				WroteDownstream: combinedWroteDownstream,
			}
		}
		if firstExit.downstreamLost && !firstExit.graceful {
			return result, &RelayExit{
				Stage:           firstExit.stage,
				Err:             firstExit.err,
				WroteDownstream: combinedWroteDownstream,
			}
		}
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_client_closed",
			Graceful:        true,
			WroteDownstream: combinedWroteDownstream,
		})
		return result, nil
	}
	if clientDisconnected {
		stage := "client_disconnected_before_terminal"
		exitErr := firstExit.err
		if hasSecondExit {
			stage = secondExit.stage
			exitErr = secondExit.err
			if secondExit.stage == "read_upstream" && secondExit.graceful {
				stage = "upstream_incomplete"
				exitErr = errRelayUpstreamClosedBeforeTerminal
			}
		}
		if exitErr == nil {
			exitErr = errRelayUpstreamClosedBeforeTerminal
		}
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(exitErr),
		})
		return result, &RelayExit{
			Stage:           stage,
			Err:             exitErr,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if firstExit.stage == "read_upstream" && firstExit.graceful && activeTurnRemaining {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       "upstream_to_client",
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           errRelayUpstreamClosedBeforeTerminal.Error(),
		})
		return result, &RelayExit{
			Stage:           "upstream_incomplete",
			Err:             errRelayUpstreamClosedBeforeTerminal,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if firstExit.graceful && (!hasSecondExit || secondExit.graceful) {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_complete",
			Graceful:        true,
			WroteDownstream: combinedWroteDownstream,
		})
		_ = clientConn.Close()
		return result, nil
	}
	if !firstExit.graceful {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(firstExit.stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(firstExit.err),
		})
		return result, &RelayExit{
			Stage:           firstExit.stage,
			Err:             firstExit.err,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if hasSecondExit && !secondExit.graceful {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(secondExit.stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(secondExit.err),
		})
		return result, &RelayExit{
			Stage:           secondExit.stage,
			Err:             secondExit.err,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	emitRelayTrace(onTrace, RelayTraceEvent{
		Stage:           "relay_complete",
		Graceful:        true,
		WroteDownstream: combinedWroteDownstream,
	})
	_ = clientConn.Close()
	return result, nil
}

func finishRelayWithLegacySemantics(
	clientConn FrameConn,
	options RelayOptions,
	onTrace func(event RelayTraceEvent),
	result RelayResult,
	firstExit relayExitSignal,
	secondExit relayExitSignal,
	hasSecondExit bool,
	combinedWroteDownstream bool,
) (RelayResult, *RelayExit) {
	if options.FirstMessageSent && firstExit.stage == "read_client" && firstExit.graceful {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_client_closed",
			Graceful:        true,
			WroteDownstream: combinedWroteDownstream,
		})
		return result, nil
	}
	if firstExit.stage == "read_client" && firstExit.graceful {
		stage := "client_disconnected"
		exitErr := firstExit.err
		if hasSecondExit && !secondExit.graceful {
			stage = secondExit.stage
			exitErr = secondExit.err
		}
		if exitErr == nil {
			exitErr = io.EOF
		}
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(exitErr),
		})
		return result, &RelayExit{
			Stage:           stage,
			Err:             exitErr,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if firstExit.graceful && (!hasSecondExit || secondExit.graceful) {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_complete",
			Graceful:        true,
			WroteDownstream: combinedWroteDownstream,
		})
		_ = clientConn.Close()
		return result, nil
	}
	if !firstExit.graceful {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(firstExit.stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(firstExit.err),
		})
		return result, &RelayExit{
			Stage:           firstExit.stage,
			Err:             firstExit.err,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if hasSecondExit && !secondExit.graceful {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_exit",
			Direction:       relayDirectionFromStage(secondExit.stage),
			Graceful:        false,
			WroteDownstream: combinedWroteDownstream,
			Error:           relayErrorString(secondExit.err),
		})
		return result, &RelayExit{
			Stage:           secondExit.stage,
			Err:             secondExit.err,
			WroteDownstream: combinedWroteDownstream,
		}
	}
	if options.FirstMessageSent {
		emitRelayTrace(onTrace, RelayTraceEvent{
			Stage:           "relay_client_closed",
			Graceful:        true,
			WroteDownstream: combinedWroteDownstream,
		})
		return result, nil
	}
	emitRelayTrace(onTrace, RelayTraceEvent{
		Stage:           "relay_complete",
		Graceful:        true,
		WroteDownstream: combinedWroteDownstream,
	})
	_ = clientConn.Close()
	return result, nil
}

func resolveRelayUpstreamDrainTimeout(options RelayOptions) time.Duration {
	timeout := options.UpstreamDrainTimeout
	if options.ResolveUpstreamDrainTimeout != nil {
		timeout = options.ResolveUpstreamDrainTimeout()
	}
	if timeout <= 0 {
		return relayUpstreamDrainTimeoutDefault
	}
	return timeout
}

func (s *relayState) preserveLegacySemantics() bool {
	return s != nil && s.preserveLegacy != nil && s.preserveLegacy()
}

func runClientToUpstream(
	ctx context.Context,
	clientConn FrameConn,
	readClientFrame func(context.Context, FrameConn) (coderws.MessageType, []byte, error),
	writeUpstream func(msgType coderws.MessageType, payload []byte) error,
	markActivity func(),
	forwardedFrames *atomic.Int64,
	onTrace func(event RelayTraceEvent),
	exitCh chan<- relayExitSignal,
) {
	if readClientFrame == nil {
		readClientFrame = func(ctx context.Context, conn FrameConn) (coderws.MessageType, []byte, error) {
			return conn.ReadFrame(ctx)
		}
	}
	for {
		msgType, payload, err := readClientFrame(ctx, clientConn)
		if err != nil {
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:     "read_client_failed",
				Direction: "client_to_upstream",
				Error:     err.Error(),
				Graceful:  isDisconnectError(err),
			})
			exitCh <- relayExitSignal{stage: "read_client", err: err, graceful: isDisconnectError(err)}
			return
		}
		markActivity()
		if err := writeUpstream(msgType, payload); err != nil {
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:        "write_upstream_failed",
				Direction:    "client_to_upstream",
				MessageType:  relayMessageTypeString(msgType),
				PayloadBytes: len(payload),
				Error:        err.Error(),
			})
			exitCh <- relayExitSignal{stage: "write_upstream", err: err}
			return
		}
		if forwardedFrames != nil {
			forwardedFrames.Add(1)
		}
		markActivity()
	}
}

func runUpstreamToClient(
	ctx context.Context,
	upstreamConn FrameConn,
	writeClient func(msgType coderws.MessageType, payload []byte) error,
	startAt time.Time,
	nowFn func() time.Time,
	state *relayState,
	onUsageParseFailure func(eventType string, usageRaw string),
	isSemanticOutput func(payload []byte) bool,
	onTurnComplete func(turn RelayTurnResult),
	beforeWriteClient func(msgType coderws.MessageType, payload []byte, wroteDownstream bool) error,
	beforeActualClientWrite func(msgType coderws.MessageType, payload []byte) error,
	beforeClientWrite func(msgType coderws.MessageType, payload []byte),
	afterClientWrite func(msgType coderws.MessageType, payload []byte, writeErr error),
	afterWriteClient func(msgType coderws.MessageType, payload []byte),
	dropDownstreamWrites *atomic.Bool,
	forwardedFrames *atomic.Int64,
	droppedFrames *atomic.Int64,
	markActivity func(),
	onTrace func(event RelayTraceEvent),
	exitCh chan<- relayExitSignal,
) {
	wroteDownstream := false
	for {
		msgType, payload, err := upstreamConn.ReadFrame(ctx)
		if err != nil {
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:           "read_upstream_failed",
				Direction:       "upstream_to_client",
				Error:           err.Error(),
				Graceful:        isDisconnectError(err),
				WroteDownstream: wroteDownstream,
			})
			exitCh <- relayExitSignal{
				stage:           "read_upstream",
				err:             err,
				graceful:        isDisconnectError(err),
				wroteDownstream: wroteDownstream,
			}
			return
		}
		legacySemantics := state.preserveLegacySemantics()
		markActivity()
		if beforeWriteClient != nil {
			if err := beforeWriteClient(msgType, payload, wroteDownstream); err != nil {
				emitRelayTrace(onTrace, RelayTraceEvent{
					Stage:           "upstream_message_rejected",
					Direction:       "upstream_to_client",
					MessageType:     relayMessageTypeString(msgType),
					PayloadBytes:    len(payload),
					WroteDownstream: wroteDownstream,
					Error:           err.Error(),
				})
				exitCh <- relayExitSignal{
					stage:           "upstream_message",
					err:             err,
					wroteDownstream: wroteDownstream,
				}
				return
			}
		}
		terminalDelivery := false
		if msgType == coderws.MessageText && isTerminalEvent(strings.TrimSpace(gjson.GetBytes(payload, "type").String())) {
			state.terminalDelivery.Add(1)
			terminalDelivery = true
		}
		finishTerminalDelivery := func() {
			if terminalDelivery {
				state.terminalDelivery.Add(-1)
				terminalDelivery = false
			}
		}
		observedEvent := observedUpstreamEvent{}
		switch msgType {
		case coderws.MessageText:
			if legacySemantics {
				observedEvent = observeUpstreamMessageLegacy(state, payload, startAt, nowFn, onUsageParseFailure)
			} else {
				observedEvent = observeUpstreamMessage(state, payload, startAt, nowFn, isSemanticOutput, onUsageParseFailure)
			}
		case coderws.MessageBinary:
			// binary frame 直接透传，不进入 JSON 观测路径（避免无效解析开销）。
		}
		if !legacySemantics && observedEvent.duplicate {
			finishTerminalDelivery()
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:        "drop_duplicate_terminal",
				Direction:    "upstream_to_client",
				MessageType:  relayMessageTypeString(msgType),
				PayloadBytes: len(payload),
			})
			markActivity()
			continue
		}
		if legacySemantics && strings.TrimSpace(observedEvent.responseID) != "" {
			emitTurnComplete(onTurnComplete, state, observedEvent, relayTerminalDelivery{})
		}
		if dropDownstreamWrites != nil && dropDownstreamWrites.Load() {
			if droppedFrames != nil {
				droppedFrames.Add(1)
			}
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:           "drop_downstream_frame",
				Direction:       "upstream_to_client",
				MessageType:     relayMessageTypeString(msgType),
				PayloadBytes:    len(payload),
				WroteDownstream: wroteDownstream,
			})
			if !legacySemantics {
				emitTurnComplete(onTurnComplete, state, observedEvent, relayTerminalDelivery{
					dropped: true,
				})
			}
			finishTerminalDelivery()
			if observedEvent.terminal {
				exitCh <- relayExitSignal{
					stage:           "drain_terminal",
					graceful:        true,
					wroteDownstream: wroteDownstream,
				}
				return
			}
			markActivity()
			continue
		}
		if !legacySemantics && beforeActualClientWrite != nil {
			if err := beforeActualClientWrite(msgType, payload); err != nil {
				finishTerminalDelivery()
				emitRelayTrace(onTrace, RelayTraceEvent{
					Stage:           "upstream_message_rejected",
					Direction:       "upstream_to_client",
					MessageType:     relayMessageTypeString(msgType),
					PayloadBytes:    len(payload),
					WroteDownstream: wroteDownstream,
					Error:           err.Error(),
				})
				exitCh <- relayExitSignal{
					stage:           "upstream_message",
					err:             err,
					wroteDownstream: wroteDownstream,
				}
				return
			}
		}
		if beforeClientWrite != nil {
			beforeClientWrite(msgType, payload)
		}
		writeErr := writeClient(msgType, payload)
		if afterClientWrite != nil {
			afterClientWrite(msgType, payload, writeErr)
		}
		if !legacySemantics {
			emitTurnComplete(onTurnComplete, state, observedEvent, relayTerminalDelivery{
				writeAttempted: observedEvent.terminal,
				delivered:      observedEvent.terminal && writeErr == nil,
				writeErr:       writeErr,
			})
		}
		finishTerminalDelivery()
		if writeErr != nil {
			downstreamLost := false
			upstreamReaderContinues := false
			graceful := false
			if !legacySemantics {
				downstreamLost = isDownstreamWriteLoss(writeErr)
				upstreamReaderContinues = downstreamLost && !observedEvent.terminal && relayHasActiveTurn(state) && dropDownstreamWrites != nil
				graceful = isDisconnectError(writeErr)
			}
			if upstreamReaderContinues {
				// Arm drop mode before publishing the disconnect so this sole
				// upstream reader can keep draining without racing another write.
				dropDownstreamWrites.Store(true)
			}
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:           "write_client_failed",
				Direction:       "upstream_to_client",
				MessageType:     relayMessageTypeString(msgType),
				PayloadBytes:    len(payload),
				WroteDownstream: wroteDownstream,
				Error:           writeErr.Error(),
			})
			exitCh <- relayExitSignal{
				stage:                   "write_client",
				err:                     writeErr,
				graceful:                graceful,
				downstreamLost:          downstreamLost,
				upstreamReaderContinues: upstreamReaderContinues,
				wroteDownstream:         wroteDownstream,
			}
			if upstreamReaderContinues {
				markActivity()
				continue
			}
			return
		}
		wroteDownstream = true
		if afterWriteClient != nil {
			afterWriteClient(msgType, payload)
		}
		if forwardedFrames != nil {
			forwardedFrames.Add(1)
		}
		markActivity()
		if !legacySemantics && observedEvent.terminal && dropDownstreamWrites != nil && dropDownstreamWrites.Load() {
			// A read-side disconnect can race with a terminal write already in
			// progress. Publish the terminal drain outcome after that write and
			// its completion callback finish instead of blocking for the entire
			// drain deadline waiting for another upstream frame.
			exitCh <- relayExitSignal{
				stage:           "drain_terminal",
				graceful:        true,
				wroteDownstream: wroteDownstream,
			}
			return
		}
	}
}

func runIdleWatchdog(
	ctx context.Context,
	nowFn func() time.Time,
	idleTimeout time.Duration,
	lastActivity *atomic.Int64,
	onTrace func(event RelayTraceEvent),
	exitCh chan<- relayExitSignal,
) {
	if idleTimeout <= 0 {
		return
	}
	checkInterval := minDuration(idleTimeout/4, 5*time.Second)
	if checkInterval < time.Second {
		checkInterval = time.Second
	}
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			last := time.Unix(0, lastActivity.Load())
			if nowFn().Sub(last) < idleTimeout {
				continue
			}
			emitRelayTrace(onTrace, RelayTraceEvent{
				Stage:     "idle_timeout_triggered",
				Direction: "watchdog",
				Error:     context.DeadlineExceeded.Error(),
			})
			exitCh <- relayExitSignal{stage: "idle_timeout", err: context.DeadlineExceeded}
			return
		}
	}
}

func emitRelayTrace(onTrace func(event RelayTraceEvent), event RelayTraceEvent) {
	if onTrace == nil {
		return
	}
	onTrace(event)
}

func relayMessageTypeString(msgType coderws.MessageType) string {
	switch msgType {
	case coderws.MessageText:
		return "text"
	case coderws.MessageBinary:
		return "binary"
	default:
		return "unknown(" + strconv.Itoa(int(msgType)) + ")"
	}
}

func relayDirectionFromStage(stage string) string {
	switch stage {
	case "read_client", "write_upstream":
		return "client_to_upstream"
	case "read_upstream", "write_client", "drain_terminal", "upstream_incomplete", "drain_timeout":
		return "upstream_to_client"
	case "idle_timeout":
		return "watchdog"
	default:
		return ""
	}
}

func relayErrorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func observeUpstreamMessageLegacy(
	state *relayState,
	message []byte,
	startAt time.Time,
	nowFn func() time.Time,
	onUsageParseFailure func(eventType string, usageRaw string),
) observedUpstreamEvent {
	if state == nil || len(message) == 0 {
		return observedUpstreamEvent{}
	}
	values := gjson.GetManyBytes(message, "type", "response.id", "response_id", "id")
	eventType := strings.TrimSpace(values[0].String())
	if eventType == "" {
		return observedUpstreamEvent{}
	}
	responseID := strings.TrimSpace(values[1].String())
	if responseID == "" {
		responseID = strings.TrimSpace(values[2].String())
	}
	if responseID == "" && isTerminalEvent(eventType) {
		responseID = strings.TrimSpace(values[3].String())
	}
	now := nowFn()

	state.turnTimingMu.Lock()
	defer state.turnTimingMu.Unlock()
	if state.firstTokenMs == nil && isTokenEvent(eventType) {
		ms := int(now.Sub(startAt).Milliseconds())
		if ms >= 0 {
			state.firstTokenMs = &ms
		}
		if state.activeTurn != nil && state.activeTurn.firstTokenMs == nil {
			tms := int(now.Sub(state.activeTurn.startAt).Milliseconds())
			if tms >= 0 {
				state.activeTurn.firstTokenMs = &tms
			}
		}
	}
	parsedUsage := parseUsageAndAccumulate(state, message, eventType, onUsageParseFailure)
	observed := observedUpstreamEvent{
		eventType:  eventType,
		responseID: responseID,
		usage:      parsedUsage,
	}
	var turnTiming *relayTurnTiming
	if responseID != "" {
		turnTiming = openAIWSRelayGetOrInitTurnTimingLocked(state, responseID, now, state.currentRequestModel())
		if turnTiming != nil && turnTiming.firstTokenMs == nil && isTokenEvent(eventType) {
			ms := int(now.Sub(turnTiming.startAt).Milliseconds())
			if ms >= 0 {
				turnTiming.firstTokenMs = &ms
			}
		}
	} else {
		turnTiming = state.activeTurn
	}
	observeRelayTurnResponseModel(turnTiming, firstRelayResponseModel(message), isTerminalEvent(eventType))
	if !isTerminalEvent(eventType) {
		return observed
	}
	observed.terminal = true
	state.terminalEventType = eventType
	if responseID != "" {
		state.lastResponseID = responseID
		if completed, ok := openAIWSRelayDeleteTurnTimingLocked(state, responseID); ok {
			observed.responseModel = relayTurnResponseModel(&completed)
			observed.responseConflict = completed.responseModelConflict
			state.lastResponseModel = observed.responseModel
			state.responseConflict = observed.responseConflict
			duration := now.Sub(completed.startAt)
			if duration < 0 {
				duration = 0
			}
			observed.duration = duration
			observed.firstToken = openAIWSRelayCloneIntPtr(completed.firstTokenMs)
		}
	}
	return observed
}

func observeUpstreamMessage(
	state *relayState,
	message []byte,
	startAt time.Time,
	nowFn func() time.Time,
	isSemanticOutput func(payload []byte) bool,
	onUsageParseFailure func(eventType string, usageRaw string),
) observedUpstreamEvent {
	if state == nil || len(message) == 0 {
		return observedUpstreamEvent{}
	}
	values := gjson.GetManyBytes(message, "type", "response.id", "response_id", "id")
	eventType := strings.TrimSpace(values[0].String())
	if eventType == "" {
		return observedUpstreamEvent{}
	}
	responseID := strings.TrimSpace(values[1].String())
	if responseID == "" {
		responseID = strings.TrimSpace(values[2].String())
	}
	// 仅 terminal 事件兜底读取顶层 id，避免把 event_id 当成 response_id 关联到 turn。
	if responseID == "" && isTerminalEvent(eventType) {
		responseID = strings.TrimSpace(values[3].String())
	}
	now := nowFn()

	observed := observedUpstreamEvent{
		terminal:   isTerminalEvent(eventType),
		eventType:  eventType,
		responseID: responseID,
	}
	messageSemantic := isSemanticOutput != nil && isSemanticOutput(message)
	if observed.terminal {
		observed.semantic = messageSemantic
	}
	requestModel := state.currentRequestModel()
	responseModel := firstRelayResponseModel(message)
	state.turnTimingMu.Lock()
	if observed.terminal && responseID != "" && relayResponseIDCompletedLocked(state, responseID) {
		observed.duplicate = true
		state.turnTimingMu.Unlock()
		return observed
	}

	var turnTiming *relayTurnTiming
	if responseID != "" {
		if observed.terminal && state.activeTurn == nil && len(state.pendingTurnTiming) == 0 {
			turnTiming = state.turnTimingByID[responseID]
		} else {
			turnTiming = openAIWSRelayGetOrInitTurnTimingLocked(state, responseID, now, requestModel)
		}
	} else {
		turnTiming = state.activeTurn
		if turnTiming == nil && len(state.pendingTurnTiming) > 0 {
			turnTiming = state.pendingTurnTiming[0]
			state.activeTurn = turnTiming
		}
	}
	if turnTiming != nil {
		observed.requestModel = turnTiming.requestModel
		if turnTiming.firstTokenMs == nil && !observed.terminal && (isTokenEvent(eventType) || messageSemantic) {
			timingStart := turnTiming.startAt
			if timingStart.IsZero() || now.Before(timingStart) {
				timingStart = turnTiming.writeStartedAt
			}
			if timingStart.IsZero() {
				timingStart = startAt
			}
			ms := int(now.Sub(timingStart).Milliseconds())
			if ms >= 0 {
				turnTiming.firstTokenMs = &ms
			}
		}
	}
	if observed.requestModel == "" {
		observed.requestModel = requestModel
	}
	observeRelayTurnResponseModel(turnTiming, responseModel, observed.terminal)
	if !observed.terminal {
		if state.firstTokenMs == nil && turnTiming != nil && turnTiming.firstTokenMs != nil {
			state.firstTokenMs = openAIWSRelayCloneIntPtr(turnTiming.firstTokenMs)
		}
		state.turnTimingMu.Unlock()
		return observed
	}
	completedTiming, completed := completeRelayTurnTimingLocked(state, responseID)
	if !completed {
		observed.duplicate = true
		state.turnTimingMu.Unlock()
		return observed
	}
	if responseID == "" {
		responseID = strings.TrimSpace(completedTiming.responseID)
		observed.responseID = responseID
	}
	if responseID != "" {
		rememberRelayCompletedResponseIDLocked(state, responseID)
	}
	state.turnTimingMu.Unlock()

	observed.requestModel = completedTiming.requestModel
	observed.responseModel = relayTurnResponseModel(&completedTiming)
	observed.responseConflict = completedTiming.responseModelConflict
	observed.firstToken = openAIWSRelayCloneIntPtr(completedTiming.firstTokenMs)
	timingStart := completedTiming.startAt
	if timingStart.IsZero() || now.Before(timingStart) {
		timingStart = completedTiming.writeStartedAt
	}
	if timingStart.IsZero() {
		timingStart = startAt
	}
	observed.duration = now.Sub(timingStart)
	if observed.duration < 0 {
		observed.duration = 0
	}
	observed.usage = parseUsageAndAccumulate(state, message, eventType, onUsageParseFailure)
	state.terminalEventType = eventType
	state.lastResponseID = responseID
	state.lastResponseModel = observed.responseModel
	state.responseConflict = observed.responseConflict
	if state.firstTokenMs == nil && observed.firstToken != nil {
		state.firstTokenMs = openAIWSRelayCloneIntPtr(observed.firstToken)
	}
	return observed
}

func emitTurnComplete(
	onTurnComplete func(turn RelayTurnResult),
	state *relayState,
	observed observedUpstreamEvent,
	delivery relayTerminalDelivery,
) {
	if onTurnComplete == nil || !observed.terminal || observed.duplicate {
		return
	}
	responseID := strings.TrimSpace(observed.responseID)
	requestModel := observed.requestModel
	if requestModel == "" && state != nil {
		requestModel = state.currentRequestModel()
	}
	onTurnComplete(RelayTurnResult{
		RequestModel:           requestModel,
		ResponseModel:          observed.responseModel,
		ResponseModelConflict:  observed.responseConflict,
		Usage:                  observed.usage,
		RequestID:              responseID,
		TerminalEventType:      observed.eventType,
		Duration:               observed.duration,
		FirstTokenMs:           openAIWSRelayCloneIntPtr(observed.firstToken),
		TerminalWriteAttempted: delivery.writeAttempted,
		TerminalDelivered:      delivery.delivered,
		TerminalWriteError:     delivery.writeErr,
		DownstreamDropped:      delivery.dropped,
		TerminalSemantic:       observed.semantic,
	})
}

func firstRelayResponseModel(message []byte) string {
	if len(message) == 0 {
		return ""
	}
	values := gjson.GetManyBytes(message, "response.model", "model")
	for _, value := range values {
		if value.Type != gjson.String {
			continue
		}
		if model := strings.TrimSpace(value.String()); model != "" {
			return model
		}
	}
	return ""
}

func observeRelayTurnResponseModel(turn *relayTurnTiming, model string, terminal bool) {
	if turn == nil {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	current := relayTurnResponseModel(turn)
	if current != "" && !strings.EqualFold(current, model) {
		turn.responseModelConflict = true
	}
	if terminal {
		turn.terminalResponseModel = model
		return
	}
	if turn.firstResponseModel == "" {
		turn.firstResponseModel = model
	}
}

func relayTurnResponseModel(turn *relayTurnTiming) string {
	if turn == nil {
		return ""
	}
	if turn.terminalResponseModel != "" {
		return turn.terminalResponseModel
	}
	return turn.firstResponseModel
}

func recordSuccessfulResponseCreate(
	state *relayState,
	msgType coderws.MessageType,
	payload []byte,
	sentAt time.Time,
) {
	model, ok := relayResponseCreateModel(state, msgType, payload)
	if !ok || sentAt.IsZero() {
		return
	}
	state.turnTimingMu.Lock()
	timing := &relayTurnTiming{
		startAt:      sentAt,
		requestModel: model,
	}
	state.pendingTurnTiming = append(state.pendingTurnTiming, timing)
	if state.activeTurn == nil {
		state.activeTurn = timing
	}
	state.turnTimingMu.Unlock()
	if model != "" {
		state.setRequestModel(model)
	}
}

// writeTrackedUpstreamFrame registers a provisional response.create before
// the network write. The upstream reader blocks on turnTimingMu until the
// write either commits with its actual sent timestamp or is removed. This
// prevents an extremely fast response.created from binding a synthetic turn
// and shifting every later turn's model/TTFT attribution by one.
func writeTrackedUpstreamFrame(
	state *relayState,
	msgType coderws.MessageType,
	payload []byte,
	nowFn func() time.Time,
	write func() error,
) (time.Time, error) {
	if nowFn == nil {
		nowFn = time.Now
	}
	if write == nil {
		return time.Time{}, errors.New("upstream write callback is nil")
	}
	model, tracked := relayResponseCreateModel(state, msgType, payload)
	if !tracked {
		err := write()
		if err != nil {
			return time.Time{}, err
		}
		return nowFn(), nil
	}

	state.turnTimingMu.Lock()
	timing := &relayTurnTiming{requestModel: model, writeStartedAt: nowFn()}
	state.pendingTurnTiming = append(state.pendingTurnTiming, timing)
	if state.activeTurn == nil {
		state.activeTurn = timing
	}
	writeErr := write()
	if writeErr != nil {
		removeRelayTurnTimingLocked(state, timing)
		state.turnTimingMu.Unlock()
		return time.Time{}, writeErr
	}
	sentAt := nowFn()
	timing.startAt = sentAt
	if model != "" {
		state.setRequestModel(model)
	}
	state.turnTimingMu.Unlock()
	return sentAt, nil
}

func relayResponseCreateModel(state *relayState, msgType coderws.MessageType, payload []byte) (string, bool) {
	if state == nil || msgType != coderws.MessageText {
		return "", false
	}
	values := gjson.GetManyBytes(payload, "type", "model")
	if strings.TrimSpace(values[0].String()) != "response.create" {
		return "", false
	}
	model := strings.TrimSpace(values[1].String())
	if model == "" {
		model = state.currentRequestModel()
	}
	return model, true
}

func mergeRelayContexts(primary, secondary context.Context) (context.Context, func()) {
	if primary == nil {
		primary = context.Background()
	}
	if secondary == nil || secondary == primary {
		return primary, func() {}
	}
	merged, cancel := context.WithCancelCause(primary)
	stop := context.AfterFunc(secondary, func() {
		cause := context.Cause(secondary)
		if cause == nil {
			cause = secondary.Err()
		}
		cancel(cause)
	})
	return merged, func() {
		_ = stop()
		cancel(nil)
	}
}

func openAIWSRelayGetOrInitTurnTiming(state *relayState, responseID string, now time.Time) *relayTurnTiming {
	if state == nil {
		return nil
	}
	requestModel := state.currentRequestModel()
	state.turnTimingMu.Lock()
	defer state.turnTimingMu.Unlock()
	timing := openAIWSRelayGetOrInitTurnTimingLocked(state, responseID, now, requestModel)
	if timing == nil {
		return nil
	}
	cloned := *timing
	cloned.firstTokenMs = openAIWSRelayCloneIntPtr(timing.firstTokenMs)
	return &cloned
}

func openAIWSRelayGetOrInitTurnTimingLocked(
	state *relayState,
	responseID string,
	now time.Time,
	requestModel string,
) *relayTurnTiming {
	if state == nil {
		return nil
	}
	if state.turnTimingByID == nil {
		state.turnTimingByID = make(map[string]*relayTurnTiming, 8)
	}
	timing, ok := state.turnTimingByID[responseID]
	if !ok || timing == nil || timing.startAt.IsZero() {
		if len(state.pendingTurnTiming) > 0 {
			timing = state.pendingTurnTiming[0]
			copy(state.pendingTurnTiming, state.pendingTurnTiming[1:])
			state.pendingTurnTiming[len(state.pendingTurnTiming)-1] = nil
			state.pendingTurnTiming = state.pendingTurnTiming[:len(state.pendingTurnTiming)-1]
		} else {
			timing = &relayTurnTiming{
				startAt:      now,
				requestModel: requestModel,
			}
		}
		if timing.requestModel == "" {
			timing.requestModel = requestModel
		}
		if timing.responseID == "" {
			timing.responseID = responseID
		}
		state.turnTimingByID[responseID] = timing
		state.activeTurn = timing
		return timing
	}
	return timing
}

func openAIWSRelayDeleteTurnTiming(state *relayState, responseID string) (relayTurnTiming, bool) {
	if state == nil {
		return relayTurnTiming{}, false
	}
	state.turnTimingMu.Lock()
	defer state.turnTimingMu.Unlock()
	return openAIWSRelayDeleteTurnTimingLocked(state, responseID)
}

func openAIWSRelayDeleteTurnTimingLocked(state *relayState, responseID string) (relayTurnTiming, bool) {
	if state == nil || state.turnTimingByID == nil {
		return relayTurnTiming{}, false
	}
	timing, ok := state.turnTimingByID[responseID]
	if !ok || timing == nil {
		return relayTurnTiming{}, false
	}
	delete(state.turnTimingByID, responseID)
	removeRelayTurnTimingLocked(state, timing)
	completed := *timing
	completed.firstTokenMs = openAIWSRelayCloneIntPtr(timing.firstTokenMs)
	return completed, true
}

func completeRelayTurnTimingLocked(state *relayState, responseID string) (relayTurnTiming, bool) {
	if state == nil {
		return relayTurnTiming{}, false
	}
	var timing *relayTurnTiming
	if responseID != "" {
		if state.turnTimingByID != nil {
			timing = state.turnTimingByID[responseID]
		}
		if timing == nil {
			return relayTurnTiming{}, false
		}
	} else {
		timing = state.activeTurn
		if timing == nil && len(state.pendingTurnTiming) > 0 {
			timing = state.pendingTurnTiming[0]
		}
	}
	if timing == nil {
		return relayTurnTiming{}, false
	}
	for id, candidate := range state.turnTimingByID {
		if candidate == timing {
			rememberRelayCompletedResponseIDLocked(state, id)
			delete(state.turnTimingByID, id)
		}
	}
	removeRelayTurnTimingLocked(state, timing)
	completed := *timing
	completed.firstTokenMs = openAIWSRelayCloneIntPtr(timing.firstTokenMs)
	return completed, true
}

func removeRelayTurnTimingLocked(state *relayState, timing *relayTurnTiming) {
	if state == nil || timing == nil {
		return
	}
	for index, candidate := range state.pendingTurnTiming {
		if candidate != timing {
			continue
		}
		copy(state.pendingTurnTiming[index:], state.pendingTurnTiming[index+1:])
		last := len(state.pendingTurnTiming) - 1
		state.pendingTurnTiming[last] = nil
		state.pendingTurnTiming = state.pendingTurnTiming[:last]
		break
	}
	if state.activeTurn == timing {
		state.activeTurn = openAIWSRelayNextActiveTurnTimingLocked(state)
	}
}

func relayResponseIDCompletedLocked(state *relayState, responseID string) bool {
	if state == nil || responseID == "" || state.completedIDs == nil {
		return false
	}
	_, completed := state.completedIDs[responseID]
	return completed
}

func rememberRelayCompletedResponseIDLocked(state *relayState, responseID string) {
	if state == nil || responseID == "" || relayResponseIDCompletedLocked(state, responseID) {
		return
	}
	if state.completedIDs == nil {
		state.completedIDs = make(map[string]struct{}, relayCompletedResponseIDLimit)
	}
	state.completedIDs[responseID] = struct{}{}
	state.completedIDOrder = append(state.completedIDOrder, responseID)
	if len(state.completedIDOrder) <= relayCompletedResponseIDLimit {
		return
	}
	oldest := state.completedIDOrder[0]
	copy(state.completedIDOrder, state.completedIDOrder[1:])
	state.completedIDOrder[len(state.completedIDOrder)-1] = ""
	state.completedIDOrder = state.completedIDOrder[:len(state.completedIDOrder)-1]
	delete(state.completedIDs, oldest)
}

func relayHasActiveTurn(state *relayState) bool {
	if state == nil {
		return false
	}
	if state.terminalDelivery.Load() > 0 {
		return true
	}
	state.turnTimingMu.Lock()
	defer state.turnTimingMu.Unlock()
	return state.activeTurn != nil || len(state.pendingTurnTiming) > 0 || len(state.turnTimingByID) > 0
}

func openAIWSRelayNextActiveTurnTimingLocked(state *relayState) *relayTurnTiming {
	if state == nil {
		return nil
	}
	if len(state.pendingTurnTiming) > 0 {
		return state.pendingTurnTiming[0]
	}
	var earliest *relayTurnTiming
	for _, timing := range state.turnTimingByID {
		if timing == nil {
			continue
		}
		if earliest == nil || timing.startAt.Before(earliest.startAt) {
			earliest = timing
		}
	}
	return earliest
}

func openAIWSRelayCloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	cloned := *v
	return &cloned
}

func parseUsageAndAccumulate(
	state *relayState,
	message []byte,
	eventType string,
	onParseFailure func(eventType string, usageRaw string),
) Usage {
	if state == nil || len(message) == 0 || !shouldParseUsage(eventType) {
		return Usage{}
	}
	usageResult := gjson.GetBytes(message, "response.usage")
	if !usageResult.Exists() {
		return Usage{}
	}
	usageRaw := strings.TrimSpace(usageResult.Raw)
	if usageRaw == "" || !strings.HasPrefix(usageRaw, "{") {
		recordUsageParseFailure()
		if onParseFailure != nil {
			onParseFailure(eventType, usageRaw)
		}
		return Usage{}
	}

	inputResult := gjson.GetBytes(message, "response.usage.input_tokens")
	if !inputResult.Exists() {
		inputResult = gjson.GetBytes(message, "response.usage.prompt_tokens")
	}
	outputResult := gjson.GetBytes(message, "response.usage.output_tokens")
	if !outputResult.Exists() {
		outputResult = gjson.GetBytes(message, "response.usage.completion_tokens")
	}
	cachedResult := gjson.GetBytes(message, "response.usage.input_tokens_details.cached_tokens")
	if !cachedResult.Exists() {
		cachedResult = gjson.GetBytes(message, "response.usage.prompt_tokens_details.cached_tokens")
	}
	imageTokens := usageResult.Get("output_tokens_details.image_tokens").Int()
	if imageTokens == 0 {
		imageTokens = usageResult.Get("completion_tokens_details.image_tokens").Int()
	}

	inputTokens, inputOK := parseUsageIntField(inputResult, true)
	outputTokens, outputOK := parseUsageIntField(outputResult, true)
	cachedTokens, cachedOK := parseUsageIntField(cachedResult, false)
	if !inputOK || !outputOK || !cachedOK {
		recordUsageParseFailure()
		if onParseFailure != nil {
			onParseFailure(eventType, usageRaw)
		}
		// 解析失败时不做部分字段累加，避免计费 usage 出现“半有效”状态。
		return Usage{}
	}
	parsedUsage := Usage{
		InputTokens:                 inputTokens,
		OutputTokens:                outputTokens,
		CacheCreationInputTokens:    openAICacheCreationTokensFromUsage(usageResult),
		CacheReadInputTokens:        cachedTokens,
		CacheReadInputTokensPresent: cachedResult.Exists(),
		ImageOutputTokens:           int(imageTokens),
	}

	state.usage.InputTokens += parsedUsage.InputTokens
	state.usage.OutputTokens += parsedUsage.OutputTokens
	state.usage.CacheCreationInputTokens += parsedUsage.CacheCreationInputTokens
	state.usage.CacheReadInputTokens += parsedUsage.CacheReadInputTokens
	state.usage.CacheReadInputTokensPresent = state.usage.CacheReadInputTokensPresent || parsedUsage.CacheReadInputTokensPresent
	state.usage.ImageOutputTokens += parsedUsage.ImageOutputTokens
	return parsedUsage
}

func parseUsageIntField(value gjson.Result, required bool) (int, bool) {
	if !value.Exists() {
		return 0, !required
	}
	if value.Type != gjson.Number {
		return 0, false
	}
	return int(value.Int()), true
}

func openAICacheCreationTokensFromUsage(value gjson.Result) int {
	for _, field := range []string{
		"input_tokens_details.cache_write_tokens",
		"prompt_tokens_details.cache_write_tokens",
		"input_tokens_details.cache_creation_tokens",
		"prompt_tokens_details.cache_creation_tokens",
	} {
		result := value.Get(field)
		if result.Exists() {
			return max(int(result.Int()), 0)
		}
	}
	for _, field := range []string{
		"cache_write_tokens",
		"cache_creation_input_tokens",
		"cache_write_input_tokens",
		"cache_creation_tokens",
	} {
		if tokens := int(value.Get(field).Int()); tokens > 0 {
			return tokens
		}
	}
	return 0
}

func enrichResult(result *RelayResult, state *relayState, duration time.Duration) {
	if result == nil {
		return
	}
	result.Duration = duration
	if state == nil {
		return
	}
	result.RequestModel = state.currentRequestModel()
	result.ResponseModel = state.lastResponseModel
	result.ResponseModelConflict = state.responseConflict
	result.Usage = state.usage
	result.RequestID = state.lastResponseID
	result.TerminalEventType = state.terminalEventType
	result.FirstTokenMs = state.firstTokenMs
}

func (s *relayState) setRequestModel(model string) {
	if s == nil || model == "" {
		return
	}
	s.requestModelMu.Lock()
	s.requestModel = model
	s.requestModelMu.Unlock()
}

func (s *relayState) currentRequestModel() string {
	if s == nil {
		return ""
	}
	s.requestModelMu.RLock()
	defer s.requestModelMu.RUnlock()
	return s.requestModel
}

func isDisconnectError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, context.Canceled) {
		return true
	}
	switch coderws.CloseStatus(err) {
	case coderws.StatusNormalClosure, coderws.StatusGoingAway, coderws.StatusNoStatusRcvd, coderws.StatusAbnormalClosure:
		return true
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if message == "" {
		return false
	}
	return strings.Contains(message, "failed to read frame header: eof") ||
		strings.Contains(message, "unexpected eof") ||
		strings.Contains(message, "use of closed network connection") ||
		strings.Contains(message, "connection reset by peer") ||
		strings.Contains(message, "broken pipe")
}

func isDownstreamWriteLoss(err error) bool {
	return isDisconnectError(err) || errors.Is(err, context.DeadlineExceeded)
}

func isTerminalEvent(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func shouldParseUsage(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func isTokenEvent(eventType string) bool {
	if eventType == "" {
		return false
	}
	switch eventType {
	case "response.image_generation_call.partial_image", "image_generation.partial_image", "image_edit.partial_image":
		return true
	case "response.created", "response.in_progress", "response.output_item.added", "response.output_item.done":
		return false
	}
	if strings.Contains(eventType, ".delta") {
		return true
	}
	if strings.HasPrefix(eventType, "response.output_text") {
		return true
	}
	if strings.HasPrefix(eventType, "response.output") {
		return true
	}
	return false
}

func minDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func waitRelayExit(exitCh <-chan relayExitSignal, timeout time.Duration) (relayExitSignal, bool) {
	if timeout <= 0 {
		timeout = 200 * time.Millisecond
	}
	select {
	case sig := <-exitCh:
		return sig, true
	case <-time.After(timeout):
		return relayExitSignal{}, false
	}
}

func waitRelayDrainExit(exitCh <-chan relayExitSignal, timeout time.Duration) (relayExitSignal, bool) {
	if timeout <= 0 {
		timeout = 200 * time.Millisecond
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case sig := <-exitCh:
			// Both relay directions may report the same downstream disconnect.
			// Keep waiting for the upstream-owned outcome that decides billing.
			if (sig.stage == "read_client" && sig.graceful) ||
				(sig.stage == "write_client" && sig.downstreamLost && sig.upstreamReaderContinues) {
				continue
			}
			return sig, true
		case <-timer.C:
			return relayExitSignal{}, false
		}
	}
}
