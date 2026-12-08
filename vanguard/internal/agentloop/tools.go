package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"
)

// ToolSchema is the provider-neutral declaration sent to the LLM (OpenAI function format).
type ToolSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// Tool is the minimal contract a reusable module must satisfy to expose
// one callable capability to the agent loop. Implementations must be safe
// for concurrent use and treat ctx as the cancellation/timeout signal.
type Tool interface {
	Schema() ToolSchema
	// Execute runs the tool. Return a plain-text (or JSON-string) result the
	// model can read; a non-nil error is reported to the model as an isError
	// tool result and recorded in the trace.
	Execute(ctx context.Context, args json.RawMessage) (string, error)
}

// ToolCall is one request from the model to invoke a registered tool.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // raw JSON string (may be empty)
}

// ToolResult is the executor outcome fed back to the model as a role=tool message.
type ToolResult struct {
	CallID  string `json:"callId"`
	Name    string `json:"name"`
	Content string `json:"content"`
	IsError bool   `json:"isError,omitempty"`
}

// ToolRegistry is a concurrency-safe, order-preserving tool set.
// Reusable beyond the agent loop: workflows may hold one registry and pass
// it to multiple agents or executors.
type ToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]Tool
	order []string
}

func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: make(map[string]Tool)}
}

// Register adds a tool; a nil tool, empty/duplicate name is a fail-closed error.
func (r *ToolRegistry) Register(t Tool) error {
	if t == nil {
		return fmt.Errorf("register tool: nil tool")
	}
	s := t.Schema()
	if s.Name == "" {
		return fmt.Errorf("register tool: empty name")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.tools[s.Name]; dup {
		return fmt.Errorf("register tool %q: duplicate name", s.Name)
	}
	r.tools[s.Name] = t
	r.order = append(r.order, s.Name)
	return nil
}

// MustRegister panics on error — for static wiring at startup.
func (r *ToolRegistry) MustRegister(t Tool) {
	if err := r.Register(t); err != nil {
		panic(err)
	}
}

func (r *ToolRegistry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Schemas returns declarations in registration order.
func (r *ToolRegistry) Schemas() []ToolSchema {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolSchema, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name].Schema())
	}
	return out
}

func (r *ToolRegistry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.tools)
}

// ToolTraceRecord is one durable, workflow-consumable trace entry for a tool call.
// Sequence is a per-recorder monotonically increasing counter; Turn/Step locate the
// call inside the agent turn; TimestampMs is the completion instant.
type ToolTraceRecord struct {
	Sequence    int    `json:"seq"`
	CallID      string `json:"callId"`
	Name        string `json:"name"`
	Arguments   string `json:"arguments,omitempty"`
	Result      string `json:"result,omitempty"`
	Error       string `json:"error,omitempty"`
	IsError     bool   `json:"isError,omitempty"`
	DurationMs  int64  `json:"durationMs"`
	Turn        int    `json:"turn,omitempty"`
	Step        int    `json:"step,omitempty"`
	TimestampMs int64  `json:"ts"`
}

// ToolTracer receives every completed tool execution (success or failure).
// Workflows implement this to stream tool use into their own observability sinks;
// TraceRecorder is the default in-memory implementation.
type ToolTracer interface {
	OnToolEvent(rec ToolTraceRecord)
}

// TraceRecorder is a thread-safe in-memory ToolTracer (default sink for tests, UI and workflows).
type TraceRecorder struct {
	mu      sync.Mutex
	records []ToolTraceRecord
	seq     int
}

func NewTraceRecorder() *TraceRecorder { return &TraceRecorder{} }

func (t *TraceRecorder) OnToolEvent(rec ToolTraceRecord) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seq++
	rec.Sequence = t.seq
	t.records = append(t.records, rec)
}

// Records returns a snapshot ordered by Sequence.
func (t *TraceRecorder) Records() []ToolTraceRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]ToolTraceRecord, len(t.records))
	copy(out, t.records)
	return out
}

// RecordsForTurn filters the snapshot to one agent turn.
func (t *TraceRecorder) RecordsForTurn(turn int) []ToolTraceRecord {
	all := t.Records()
	out := make([]ToolTraceRecord, 0, len(all))
	for _, r := range all {
		if r.Turn == turn {
			out = append(out, r)
		}
	}
	return out
}

// ToolExecutor runs tool calls serially in model order with per-call timeout,
// panic recovery, fail-closed unknown-tool handling and mandatory tracing.
type ToolExecutor struct {
	Registry *ToolRegistry
	// Timeout bounds one tool Execute call (default 30s).
	Timeout time.Duration
	// MaxCallsPerStep bounds dispatch size per step (default 16, fail-closed).
	MaxCallsPerStep int
	// Tracer receives one ToolTraceRecord per executed call; may be nil.
	Tracer ToolTracer
}

func NewToolExecutor(reg *ToolRegistry, tracer ToolTracer) *ToolExecutor {
	return &ToolExecutor{Registry: reg, Timeout: 30 * time.Second, MaxCallsPerStep: 16, Tracer: tracer}
}

// Execute runs calls in the given order (model order) and always returns one
// ToolResult per input call — a failed tool becomes an isError result, never a panic.
// It also returns the matching ToolTraceRecords (workflow-consumable trace), in order.
func (e *ToolExecutor) Execute(ctx context.Context, turn, step int, calls []ToolCall) ([]ToolResult, []ToolTraceRecord) {
	if e == nil || e.Registry == nil || len(calls) == 0 {
		return nil, nil
	}
	maxCalls := e.MaxCallsPerStep
	if maxCalls <= 0 {
		maxCalls = 16
	}
	results := make([]ToolResult, 0, len(calls))
	records := make([]ToolTraceRecord, 0, len(calls))
	for i, call := range calls {
		if i >= maxCalls {
			// Over the dispatch cap: answer, never drop. Providers require
			// every tool_call_id to get a matching result message; a silent
			// drop made the next model request a guaranteed 400.
			startedAt := time.Now()
			res := ToolResult{
				CallID:  call.ID,
				Name:    call.Name,
				Content: fmt.Sprintf("Error: dispatch cap reached (%d tool calls per step); this call was not executed", maxCalls),
				IsError: true,
			}
			results = append(results, res)
			if rec := e.trace(res, call, turn, step, startedAt); rec != nil {
				records = append(records, *rec)
			}
			continue
		}
		res, rec := e.executeOne(ctx, turn, step, call)
		results = append(results, res)
		if rec != nil {
			records = append(records, *rec)
		}
	}
	return results, records
}

func (e *ToolExecutor) executeOne(ctx context.Context, turn, step int, call ToolCall) (ToolResult, *ToolTraceRecord) {
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	startedAt := time.Now()
	res := ToolResult{CallID: call.ID, Name: call.Name}

	tool, ok := e.Registry.Get(call.Name)
	if !ok {
		res.Content = fmt.Sprintf("Error: unknown tool %q", call.Name)
		res.IsError = true
		rec := e.trace(res, call, turn, step, startedAt)
		return res, rec
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	func() {
		defer func() {
			if r := recover(); r != nil {
				res.Content = fmt.Sprintf("Error: tool %q panicked: %v", call.Name, r)
				res.IsError = true
			}
		}()
		var args json.RawMessage
		if call.Arguments != "" {
			if !json.Valid([]byte(call.Arguments)) {
				res.Content = fmt.Sprintf("Error: tool %q received invalid JSON arguments", call.Name)
				res.IsError = true
				return
			}
			args = json.RawMessage(call.Arguments)
		}
		out, err := tool.Execute(runCtx, args)
		if err != nil {
			res.Content = fmt.Sprintf("Error: tool %q failed: %v", call.Name, err)
			res.IsError = true
			return
		}
		res.Content = out
	}()
	rec := e.trace(res, call, turn, step, startedAt)
	return res, rec
}

func (e *ToolExecutor) trace(res ToolResult, call ToolCall, turn, step int, startedAt time.Time) *ToolTraceRecord {
	rec := &ToolTraceRecord{
		CallID:      call.ID,
		Name:        call.Name,
		Arguments:   call.Arguments,
		Result:      res.Content,
		DurationMs:  time.Since(startedAt).Milliseconds(),
		Turn:        turn,
		Step:        step,
		TimestampMs: time.Now().UnixMilli(),
	}
	if res.IsError {
		rec.IsError = true
		rec.Error = res.Content
	}
	if e != nil && e.Tracer != nil {
		e.Tracer.OnToolEvent(*rec)
	}
	return rec
}

// SortToolCalls orders calls by their streaming index when the provider supplies one.
func SortToolCalls(byIndex map[int]ToolCall) []ToolCall {
	idxs := make([]int, 0, len(byIndex))
	for i := range byIndex {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	out := make([]ToolCall, 0, len(idxs))
	for _, i := range idxs {
		out = append(out, byIndex[i])
	}
	return out
}

// SortToolCallAccums orders in-flight accumulators by streaming index.
func SortToolCallAccums(byIndex map[int]*toolCallAccum) []*toolCallAccum {
	idxs := make([]int, 0, len(byIndex))
	for i := range byIndex {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	out := make([]*toolCallAccum, 0, len(idxs))
	for _, i := range idxs {
		out = append(out, byIndex[i])
	}
	return out
}

func hasToolCallBlocks(blocks []ContentBlock) bool {
	for _, b := range blocks {
		if b.Type == BlockToolCall {
			return true
		}
	}
	return false
}

// blocksToToolCalls extracts model-issued tool calls in block order.
func blocksToToolCalls(blocks []ContentBlock) []ToolCall {
	var calls []ToolCall
	for i, b := range blocks {
		if b.Type != BlockToolCall {
			continue
		}
		id := b.ToolCallID
		if id == "" {
			id = fmt.Sprintf("call_%d", i)
		}
		calls = append(calls, ToolCall{ID: id, Name: b.ToolName, Arguments: b.Text})
	}
	return calls
}

func boolLabel(b bool) string {
	if b {
		return "error"
	}
	return "ok"
}
