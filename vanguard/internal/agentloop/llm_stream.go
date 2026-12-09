package agentloop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// debugLLM emits transport diagnostics when VANGUARD_LLM_DEBUG is set.
// Production zombie streams (bytes alive, content dead) are only diagnosable
// with the watchdog's own account of its life: when it armed, when it fired,
// and whether the cancel actually reached the socket. Kept behind an env flag
// so tests and normal runs stay quiet.
func debugLLM(format string, args ...any) {
	if os.Getenv("VANGUARD_LLM_DEBUG") == "" {
		return
	}
	log.Printf("agentloop: "+format, args...)
}

// GeneratePurpose classifies the request (main agent step vs compaction summary).
type GeneratePurpose string

const (
	PurposeAgent      GeneratePurpose = "agent"
	PurposeCompaction GeneratePurpose = "compaction"
)

// ToolCallDelta is one incremental piece of a streamed tool call (index binds fragments together).
type ToolCallDelta struct {
	Index          int
	ID             string
	Name           string
	ArgumentsDelta string
}

// StreamRequest is one completion request sent to an LLM provider.
// Tools is nil in no-tools mode (the field is omitted from the wire request).
type StreamRequest struct {
	Provider        string
	Model           string
	Messages        []Message
	Tools           []ToolSchema
	MaxTokens       int
	Temperature     *float64
	ReasoningEffort string
	SessionID       string
	Purpose         GeneratePurpose
	OnChunk         func(StreamChunk)
}

// StreamChunk represents one incremental streaming event emitted by an adapter.
type StreamChunk struct {
	TextDelta      string
	ThinkingDelta  string
	ToolCallDeltas []ToolCallDelta
	FinishReason   FinishReasonKind
	Usage          *TokenUsage
	Error          *LlmError
}

// StreamAttemptResult holds the assembled blocks and terminal disposition of one LLM stream attempt.
type StreamAttemptResult struct {
	Blocks       []ContentBlock
	FinishReason FinishReasonKind
	Usage        *TokenUsage
	Error        *LlmError
	DurationMs   int64
}

// LLMStreamer executes one streaming LLM attempt without tools.
type LLMStreamer interface {
	Configured() bool
	ProviderName() string
	ModelName() string
	StreamAttempt(ctx context.Context, req StreamRequest) StreamAttemptResult
}

// OpenAICompatStreamer calls any OpenAI-compatible /chat/completions endpoint with SSE streaming
// (tuned for GLM-5.3-Flash / DeepSeek / OpenAI reasoning endpoints, strictly without tools).
type OpenAICompatStreamer struct {
	Provider    string
	Endpoint    string
	APIKey      string
	Model       string
	HTTP        *http.Client
	Timeout     time.Duration
	Temperature *float64
}

func NewOpenAICompatStreamer(endpoint, apiKey, model string) *OpenAICompatStreamer {
	return &OpenAICompatStreamer{
		Provider: "openai-compat",
		Endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		APIKey:   strings.TrimSpace(apiKey),
		Model:    strings.TrimSpace(model),
		// No overall client timeout: http.Client.Timeout covers the entire
		// request INCLUDING the SSE body read, so long healthy reasoning
		// streams were cut at 120s and re-billed on every retry. Dead
		// endpoints are caught by ResponseHeaderTimeout; silent streams by
		// the idle watchdog in StreamAttempt.
		HTTP:    &http.Client{Transport: streamTransport()},
		Timeout: 120 * time.Second,
	}
}

// streamTransport builds the transport shared by constructed and fallback
// clients: per-call deadlines come from ResponseHeaderTimeout (dead
// endpoints), the idle watchdog (silent streams), and the caller's context
// — never from an overall client timeout (see NewOpenAICompatStreamer).
func streamTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		ForceAttemptHTTP2:     true,
	}
}

// fallbackStreamClient is the client for a zero-value streamer (HTTP nil):
// identical to the constructor's client — in particular no overall
// Timeout, which would cap the whole SSE body read and amputate long
// reasoning streams (bug sweep: the fallback rebuilt the 120s total cap
// the constructor had removed).
func fallbackStreamClient() *http.Client {
	return &http.Client{Transport: streamTransport()}
}

// idleTimeoutError is the watchdog's failure: the stream stopped producing
// semantic content.
type idleTimeoutError struct{ idle time.Duration }

func (e *idleTimeoutError) Error() string {
	return fmt.Sprintf("stream idle timeout: no content for %s", e.idle)
}

// idleTimeoutReader wraps a stream body and tracks semantic progress: the
// watchdog cancels the derived context when no progress marker arrives for
// the idle duration (fired marks it, so the failure reads as a timeout, not
// a user abort). Ported from DSH idleWatchdog: the timer arms between
// parsed iterator values; raw transport bytes that yield no event (SSE
// keep-alive comments, blank lines, empty frames) never count as progress,
// or a router dribbling bytes without content pins the attempt forever.
type idleTimeoutReader struct {
	rc    io.ReadCloser
	idle  time.Duration
	last  atomic.Int64 // unix nanos of the last semantic progress marker
	fired atomic.Bool
	done  chan struct{}
	once  sync.Once
	// lastDebug throttles the progress-mark diagnostic to one line per 30s.
	lastDebug atomic.Int64
	// bytesProgress makes any received byte count as progress. Only the
	// application/json fallback path sets it: the body is one opaque
	// document read in bulk, so there is no per-event layer to mark
	// progress with, and a slow-but-moving transfer must not be reaped.
	bytesProgress bool
}

func newIdleTimeoutReader(rc io.ReadCloser, idle time.Duration) *idleTimeoutReader {
	r := &idleTimeoutReader{rc: rc, idle: idle, done: make(chan struct{})}
	r.last.Store(time.Now().UnixNano())
	return r
}

func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if n > 0 && r.bytesProgress {
		r.last.Store(time.Now().UnixNano())
	}
	if err != nil {
		r.finish()
	}
	return n, err
}

// progress marks semantic progress: a parsed SSE event carrying real
// payload (content, reasoning, tool-call fragments, finish reason, usage).
// Transport bytes that parse to nothing never reach this.
func (r *idleTimeoutReader) progress() {
	now := time.Now()
	r.last.Store(now.UnixNano())
	if now.UnixNano()-r.lastDebug.Load() > int64(30*time.Second) {
		r.lastDebug.Store(now.UnixNano())
		debugLLM("semantic progress mark (stream delivered payload)")
	}
}

func (r *idleTimeoutReader) Close() error {
	r.finish()
	return r.rc.Close()
}

func (r *idleTimeoutReader) finish() {
	r.once.Do(func() { close(r.done) })
}

// watchIdle cancels cancel when the stream stays silent past its idle bound.
func watchIdle(ctx context.Context, r *idleTimeoutReader, cancel context.CancelFunc) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	debugLLM("idle watchdog armed: idle=%v", r.idle)
	for {
		select {
		case <-ctx.Done():
			debugLLM("idle watchdog exited: caller context done (fired=%v)", r.fired.Load())
			return
		case <-r.done:
			debugLLM("idle watchdog exited: stream body closed (fired=%v)", r.fired.Load())
			return
		case <-tick.C:
			last := time.Unix(0, r.last.Load())
			silent := time.Since(last)
			if silent > r.idle {
				r.fired.Store(true)
				debugLLM("idle watchdog FIRED: silent=%v idle=%v — cancelling stream", silent.Round(time.Second), r.idle)
				cancel()
				// The read must observe the cancel; if it does not, the
				// attempt is wedged beyond the watchdog's reach — say so
				// loudly instead of failing silently forever.
				go func(started time.Time) {
					select {
					case <-r.done:
						debugLLM("read unblocked %v after watchdog fire", time.Since(started).Round(time.Millisecond))
					case <-time.After(10 * time.Second):
						debugLLM("READ STILL BLOCKED 10s AFTER WATCHDOG FIRE — cancel did not reach the socket")
					}
				}(time.Now())
				return
			}
		}
	}
}

func (c *OpenAICompatStreamer) Configured() bool {
	return c != nil && c.Endpoint != "" && c.APIKey != "" && c.Model != ""
}

func (c *OpenAICompatStreamer) ProviderName() string {
	if c == nil || c.Provider == "" {
		return "openai-compat"
	}
	return c.Provider
}

func (c *OpenAICompatStreamer) ModelName() string {
	if c == nil {
		return ""
	}
	return c.Model
}

// AssistantStreamAttempt mirrors AssistantStreamAttempt in assistant-stream.ts:
// accumulates streaming blocks and enforces safe interruption / empty-response rules.
// Tool-call fragments are accumulated by wire index and settled into ordered
// BlockToolCall blocks (dsh assembler.ts rule: max-tokens drops incomplete tool calls).
type AssistantStreamAttempt struct {
	blocks     []ContentBlock
	toolAccum  map[int]*toolCallAccum
	finish     FinishReasonKind
	usage      *TokenUsage
	err        *LlmError
	startedAt  time.Time
	doneMarker bool
}

type toolCallAccum struct {
	id   string
	name string
	args strings.Builder
}

func NewAssistantStreamAttempt() *AssistantStreamAttempt {
	return &AssistantStreamAttempt{
		startedAt: time.Now(),
	}
}

func (a *AssistantStreamAttempt) pushToolCallDelta(d ToolCallDelta) {
	if a.toolAccum == nil {
		a.toolAccum = make(map[int]*toolCallAccum)
	}
	acc := a.toolAccum[d.Index]
	if acc == nil {
		acc = &toolCallAccum{}
		a.toolAccum[d.Index] = acc
	}
	if d.ID != "" {
		acc.id = d.ID
	}
	if d.Name != "" {
		acc.name = d.Name
	}
	acc.args.WriteString(d.ArgumentsDelta)
}

// settleToolCalls appends accumulated tool calls as ordered BlockToolCall blocks.
// Blocks with no name are dropped (fail-closed — never execute an un-named call).
func (a *AssistantStreamAttempt) settleToolCalls() {
	if len(a.toolAccum) == 0 {
		return
	}
	for _, acc := range SortToolCallAccums(a.toolAccum) {
		if acc.name == "" {
			continue
		}
		a.blocks = append(a.blocks, ContentBlock{
			Type:       BlockToolCall,
			Text:       acc.args.String(),
			ToolCallID: acc.id,
			ToolName:   acc.name,
		})
	}
	a.toolAccum = nil
}

// Push incorporates one delta chunk into ordered text / thinking / tool-call content.
func (a *AssistantStreamAttempt) Push(ch StreamChunk) {
	if len(ch.ToolCallDeltas) > 0 {
		for i := range ch.ToolCallDeltas {
			a.pushToolCallDelta(ch.ToolCallDeltas[i])
		}
	}
	if ch.ThinkingDelta != "" {
		if n := len(a.blocks); n > 0 && a.blocks[n-1].Type == BlockThinking {
			a.blocks[n-1].Text += ch.ThinkingDelta
		} else {
			a.blocks = append(a.blocks, ContentBlock{Type: BlockThinking, Text: ch.ThinkingDelta})
		}
	}
	if ch.TextDelta != "" {
		if n := len(a.blocks); n > 0 && a.blocks[n-1].Type == BlockText {
			a.blocks[n-1].Text += ch.TextDelta
		} else {
			a.blocks = append(a.blocks, ContentBlock{Type: BlockText, Text: ch.TextDelta})
		}
	}
	if ch.Usage != nil {
		u := *ch.Usage
		a.usage = &u
	}
	if ch.FinishReason != "" {
		a.finish = ch.FinishReason
	}
	if ch.Error != nil && a.err == nil {
		a.err = ch.Error
	}
}

// Finalize settles the attempt cleanly into StreamAttemptResult.
func (a *AssistantStreamAttempt) Finalize(streamErr error) StreamAttemptResult {
	elapsed := time.Since(a.startedAt).Milliseconds()
	// Settle accumulated tool-call fragments into ordered blocks (dsh assembler rule).
	a.settleToolCalls()
	blocks := make([]ContentBlock, len(a.blocks))
	copy(blocks, a.blocks)

	// dsh assembler rule: a max-tokens completion drops tool-call blocks so a
	// partially streamed call is never executed with truncated arguments.
	if a.finish == FinishMaxTokens {
		kept := blocks[:0:0]
		for _, b := range blocks {
			if b.Type != BlockToolCall {
				kept = append(kept, b)
			}
		}
		blocks = kept
	}

	if a.err != nil {
		return StreamAttemptResult{
			Blocks:       blocks,
			FinishReason: FinishError,
			Usage:        a.usage,
			Error:        a.err,
			DurationMs:   elapsed,
		}
	}
	if streamErr != nil {
		classified := ClassifyTransportError(streamErr)
		finish := FinishError
		if classified.Code == ErrCodeAborted {
			finish = FinishAborted
		}
		return StreamAttemptResult{
			Blocks:       blocks,
			FinishReason: finish,
			Usage:        a.usage,
			Error:        classified,
			DurationMs:   elapsed,
		}
	}

	finish := a.finish
	if finish == "" {
		if a.doneMarker {
			finish = FinishCompleted
		} else {
			return StreamAttemptResult{
				Blocks:       blocks,
				FinishReason: FinishError,
				Usage:        a.usage,
				Error:        &LlmError{Code: ErrCodeTransport, Message: "stream ended unexpectedly without terminal finish reason or [DONE]"},
				DurationMs:   elapsed,
			}
		}
	}

	// Canonical EMPTY_RESPONSE classification: a terminal completion carrying zero
	// visible text (or zero blocks at all) fails with EMPTY_RESPONSE so retry policy can repeat it.
	// Tool-call blocks count as meaningful output (the step continues with tool execution).
	// FinishToolCalls with zero settled blocks (e.g. an un-named fragment dropped
	// fail-closed) is equally empty — retry instead of returning a silent blank answer.
	if !HasVisibleText(blocks) && !hasToolCallBlocks(blocks) && (finish == FinishCompleted || finish == FinishToolCalls) {
		return StreamAttemptResult{
			Blocks:       blocks,
			FinishReason: FinishError,
			Usage:        a.usage,
			Error:        &LlmError{Code: ErrCodeEmptyResponse, Message: "model completed normally with empty visible output"},
			DurationMs:   elapsed,
		}
	}

	return StreamAttemptResult{
		Blocks:       blocks,
		FinishReason: finish,
		Usage:        a.usage,
		DurationMs:   elapsed,
	}
}

type wireChatMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireToolFunction `json:"function"`
}

type wireToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireToolDef struct {
	Type     string     `json:"type"`
	Function ToolSchema `json:"function"`
}

type wireStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// defaultMaxTokens is the generous ceiling sent on every model call whose
// request does not set one (the deepseek-harness catalog default). The field
// is never omitted: a request without max_tokens lets the provider apply its
// own — often much lower — default, and a reasoning model then spends that
// whole ceiling on invisible reasoning and finishes with an empty visible
// answer (observed as EMPTY_RESPONSE on GLM-5.3-Flash through a router whose
// unset-request ceiling was ~4k tokens). This is a floor against provider
// defaults, not a budget: callers raise it via StreamRequest.MaxTokens.
const defaultMaxTokens = 32768

type wireChatRequest struct {
	Model           string             `json:"model"`
	Messages        []wireChatMessage  `json:"messages"`
	Stream          bool               `json:"stream"`
	StreamOptions   *wireStreamOptions `json:"stream_options,omitempty"`
	MaxTokens       int                `json:"max_tokens,omitempty"`
	Temperature     *float64           `json:"temperature,omitempty"`
	ReasoningEffort string             `json:"reasoning_effort,omitempty"`
	Tools           []wireToolDef      `json:"tools,omitempty"`
}

type sseChunkEnvelope struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens            int `json:"prompt_tokens"`
		CompletionTokens        int `json:"completion_tokens"`
		TotalTokens             int `json:"total_tokens"`
		CompletionTokensDetails *struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// StreamAttempt runs one streaming completion. An empty completion is NOT
// rescued by a second transport: DSH's adapter is streaming-only and its
// transport-recovery contract re-issues the same wire on a content-less
// completion ("retries a wire-valid content-less completion without
// committing an empty message"). The removed non-stream fallback waited for
// response headers that arrive only after the whole generation — a router
// that accepts the connection and never responds held each attempt blind
// for the full timeout, twice in one production run (09:33→09:43,
// 09:46→09:56), invisible to every observer. The classified EMPTY_RESPONSE
// now flows to the existing retry chain, where every attempt is a protected
// streaming read (idle watchdog) and every retry is visible.
func (c *OpenAICompatStreamer) StreamAttempt(ctx context.Context, req StreamRequest) StreamAttemptResult {
	return c.streamAttempt(ctx, req)
}

func wireMessages(msgs []Message) []wireChatMessage {
	wireMsgs := make([]wireChatMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == RoleTool {
			wireMsgs = append(wireMsgs, wireChatMessage{
				Role:       string(RoleTool),
				Content:    JoinTextBlocks(m.Content),
				ToolCallID: m.ToolCallID,
			})
			continue
		}
		txt := JoinTextBlocks(m.Content)
		var tcs []wireToolCall
		for _, b := range m.Content {
			if b.Type == BlockToolCall {
				tcs = append(tcs, wireToolCall{
					ID:   b.ToolCallID,
					Type: "function",
					Function: wireToolFunction{
						Name:      b.ToolName,
						Arguments: b.Text,
					},
				})
			}
		}
		if txt == "" && len(tcs) == 0 {
			continue
		}
		wireMsgs = append(wireMsgs, wireChatMessage{
			Role:      string(m.Role),
			Content:   txt,
			ToolCalls: tcs,
		})
	}
	return wireMsgs
}

// chatPayload marshals the wire request; stream selects the transport mode.
// The non-stream variant drops stream_options entirely — usage arrives in
// the completion body, and the field is meaningless without SSE.
func (c *OpenAICompatStreamer) chatPayload(req StreamRequest, stream bool) ([]byte, error) {
	model := req.Model
	if model == "" {
		model = c.Model
	}
	temp := req.Temperature
	if temp == nil {
		temp = c.Temperature
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	payload := wireChatRequest{
		Model:           model,
		Messages:        wireMessages(req.Messages),
		Stream:          stream,
		MaxTokens:       maxTokens,
		Temperature:     temp,
		ReasoningEffort: gatewayEffort(req.ReasoningEffort),
	}
	if stream {
		payload.StreamOptions = &wireStreamOptions{IncludeUsage: true}
	}
	for _, t := range req.Tools {
		payload.Tools = append(payload.Tools, wireToolDef{Type: "function", Function: t})
	}
	return json.Marshal(payload)
}

func (c *OpenAICompatStreamer) streamAttempt(ctx context.Context, req StreamRequest) StreamAttemptResult {
	attempt := NewAssistantStreamAttempt()
	if !c.Configured() {
		return StreamAttemptResult{
			FinishReason: FinishError,
			Error:        &LlmError{Code: ErrCodeInvalidCredential, Message: "LLM endpoint, key, or model is not configured"},
		}
	}

	raw, err := c.chatPayload(req, true)
	if err != nil {
		return StreamAttemptResult{
			FinishReason: FinishError,
			Error:        &LlmError{Code: ErrCodeBadRequest, Message: fmt.Sprintf("marshal request: %v", err), Cause: err},
		}
	}

	// The idle watchdog below must be able to abort the in-flight request,
	// so the HTTP call is bound to a child context the watchdog cancels.
	// Binding it to the caller's ctx would leave a stalled stream blocking
	// in Body.Read with nothing able to wake it until the caller gives up.
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	httpReq, err := http.NewRequestWithContext(streamCtx, http.MethodPost, c.Endpoint+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return StreamAttemptResult{
			FinishReason: FinishError,
			Error:        ClassifyTransportError(err),
		}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	client := c.HTTP
	if client == nil {
		client = fallbackStreamClient()
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return attempt.Finalize(err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Idle watchdog (see NewOpenAICompatStreamer): the stream must keep
	// producing semantic content; silence past the bound cancels the read
	// as a timeout. DSH-parity default (300s): generous enough for
	// providers that hide reasoning behind a silent first-token gap, tight
	// enough to reap zombie streams (observed: 14min of keep-alive
	// dribble, zero content) within one retry budget.
	idle := c.Timeout
	if idle <= 0 {
		idle = 300 * time.Second
	}
	debugLLM("stream attempt start: model=%s idle=%v", req.Model, idle)
	body := newIdleTimeoutReader(resp.Body, idle)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		watchIdle(streamCtx, body, cancelStream)
	}()
	defer func() {
		body.finish() // wake the watchdog even on early returns
		<-watchDone
	}()

	if resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(body, 16*1024))
		detail := parseProviderErrorDetail(bodyBytes)
		retryAfter := ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		return StreamAttemptResult{
			FinishReason: FinishError,
			Error:        ClassifyHTTPStatusError(resp.StatusCode, detail, retryAfter),
			DurationMs:   time.Since(attempt.startedAt).Milliseconds(),
		}
	}

	// Support providers that return application/json even when stream=true was requested.
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		// One opaque document read in bulk: bytes are the only progress
		// signal available mid-read (see idleTimeoutReader.bytesProgress).
		body.bytesProgress = true
		bodyBytes, readErr := io.ReadAll(io.LimitReader(body, 2*1024*1024))
		if readErr != nil && body.fired.Load() {
			return attempt.Finalize(&idleTimeoutError{idle: idle})
		}
		if readErr != nil {
			return attempt.Finalize(readErr)
		}
		var single sseChunkEnvelope
		if err := json.Unmarshal(bodyBytes, &single); err != nil {
			return attempt.Finalize(fmt.Errorf("decode json completion: %w", err))
		}
		consumeEnvelope(attempt, &single, req.OnChunk)
		attempt.doneMarker = true
		return attempt.Finalize(nil)
	}

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return attempt.Finalize(ctx.Err())
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			attempt.doneMarker = true
			break
		}
		var env sseChunkEnvelope
		if err := json.Unmarshal([]byte(data), &env); err != nil {
			continue
		}
		if semanticEnvelope(&env) {
			body.progress()
		}
		consumeEnvelope(attempt, &env, req.OnChunk)
		if attempt.err != nil {
			break
		}
	}
	if body.fired.Load() {
		// The watchdog cancelled the read: a silent stream is a timeout
		// (retryable), never a user abort — the run did not stop reading,
		// the endpoint stopped writing.
		debugLLM("stream ended via watchdog fire")
		return attempt.Finalize(&idleTimeoutError{idle: idle})
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		debugLLM("stream read error: %v (fired=%v)", err, body.fired.Load())
		return attempt.Finalize(err)
	}
	if ctx.Err() != nil {
		return attempt.Finalize(ctx.Err())
	}
	return attempt.Finalize(nil)
}

// semanticEnvelope reports whether an SSE frame carries answer payload:
// content, reasoning, tool-call fragments, a finish reason, or usage
// accounting. Keep-alive comments and empty frames parse to nothing and
// must not reset the idle watchdog (DSH rule: only parsed iterator values
// count as progress). A role-only delta is deliberately not semantic:
// routers in degraded mode emit the role frame and then stall.
func semanticEnvelope(env *sseChunkEnvelope) bool {
	if env == nil {
		return false
	}
	if env.Usage != nil {
		return true
	}
	for _, ch := range env.Choices {
		if ch.FinishReason != "" {
			return true
		}
		d := ch.Delta
		if d.Content != "" || d.ReasoningContent != "" || d.Reasoning != "" {
			return true
		}
		if ch.Message.Content != "" || ch.Message.ReasoningContent != "" {
			return true
		}
		for _, tc := range d.ToolCalls {
			if tc.ID != "" || tc.Function.Name != "" || tc.Function.Arguments != "" {
				return true
			}
		}
	}
	return false
}

func consumeEnvelope(attempt *AssistantStreamAttempt, env *sseChunkEnvelope, onChunk func(StreamChunk)) {
	emit := func(ch StreamChunk) {
		attempt.Push(ch)
		if onChunk != nil {
			onChunk(ch)
		}
	}
	if env.Error != nil && env.Error.Message != "" {
		detail := strings.TrimSpace(fmt.Sprintf("%v %s %s", env.Error.Code, env.Error.Type, env.Error.Message))
		switch {
		case IsContextWindowExceededError(detail):
			emit(StreamChunk{Error: &LlmError{Code: ErrCodeContextWindowExceeded, Message: env.Error.Message}})
		case HasRateLimitResetWindow(detail):
			// SSE-borne rate-limit errors carry the same reset-window shape
			// as HTTP 429 bodies — waitable, never QUOTA (bug sweep: quota
			// wording with "(reset after Ns)" fell into the quota branch and
			// the retry loop treated it as permanent).
			emit(StreamChunk{Error: &LlmError{Code: ErrCodeRateLimit, Message: env.Error.Message, RetryAfter: ParseRetryAfterDetail(detail)}})
		case IsQuotaExceededError(detail):
			emit(StreamChunk{Error: &LlmError{Code: ErrCodeQuotaExceeded, Message: env.Error.Message}})
		default:
			emit(StreamChunk{Error: &LlmError{Code: ErrCodeServer, Message: env.Error.Message}})
		}
		return
	}
	if env.Usage != nil {
		u := &TokenUsage{
			InputTokens:  env.Usage.PromptTokens,
			OutputTokens: env.Usage.CompletionTokens,
			TotalTokens:  env.Usage.TotalTokens,
		}
		if env.Usage.CompletionTokensDetails != nil {
			u.ReasoningTokens = env.Usage.CompletionTokensDetails.ReasoningTokens
		}
		if env.Usage.PromptTokensDetails != nil {
			u.CacheReadTokens = env.Usage.PromptTokensDetails.CachedTokens
		}
		emit(StreamChunk{Usage: u})
	}
	for _, ch := range env.Choices {
		thinking := ch.Delta.ReasoningContent
		if thinking == "" {
			thinking = ch.Delta.Reasoning
		}
		if thinking == "" {
			thinking = ch.Message.ReasoningContent
		}
		text := ch.Delta.Content
		if text == "" {
			text = ch.Message.Content
		}
		var toolDeltas []ToolCallDelta
		for _, tc := range ch.Delta.ToolCalls {
			idx := tc.Index
			if idx == 0 && tc.ID == "" && tc.Function.Name == "" && tc.Function.Arguments == "" {
				continue
			}
			toolDeltas = append(toolDeltas, ToolCallDelta{
				Index:          idx,
				ID:             tc.ID,
				Name:           tc.Function.Name,
				ArgumentsDelta: tc.Function.Arguments,
			})
		}
		// Non-stream JSON completions carry whole tool calls in message.tool_calls.
		if len(ch.Delta.ToolCalls) == 0 {
			for i, tc := range ch.Message.ToolCalls {
				toolDeltas = append(toolDeltas, ToolCallDelta{
					Index:          i,
					ID:             tc.ID,
					Name:           tc.Function.Name,
					ArgumentsDelta: tc.Function.Arguments,
				})
			}
		}
		var fr FinishReasonKind
		switch strings.ToLower(strings.TrimSpace(ch.FinishReason)) {
		case "stop":
			fr = FinishCompleted
		case "length":
			fr = FinishMaxTokens
		case "tool_calls", "function_call":
			fr = FinishToolCalls
		case "content_filter":
			emit(StreamChunk{Error: &LlmError{Code: ErrCodeBadRequest, Message: "completion blocked by provider content_filter"}})
			return
		case "":
		default:
			fr = FinishCompleted
		}
		if thinking != "" || text != "" || len(toolDeltas) > 0 || fr != "" {
			emit(StreamChunk{
				ThinkingDelta:  thinking,
				TextDelta:      text,
				ToolCallDeltas: toolDeltas,
				FinishReason:   fr,
			})
		}
	}
}

func parseProviderErrorDetail(raw []byte) string {
	var env struct {
		Error *struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &env) == nil {
		if env.Error != nil && env.Error.Message != "" {
			if env.Error.Type != "" || env.Error.Code != nil {
				return fmt.Sprintf("%s (%s/%v)", env.Error.Message, env.Error.Type, env.Error.Code)
			}
			return env.Error.Message
		}
		if env.Message != "" {
			return env.Message
		}
	}
	return strings.TrimSpace(string(raw))
}

// gatewayEffort hides the app-level "off" level from OpenAI-compatible gateways.
func gatewayEffort(level string) string {
	if strings.EqualFold(strings.TrimSpace(level), "off") {
		return ""
	}
	return level
}
