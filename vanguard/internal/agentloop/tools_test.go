package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeSSE(w http.ResponseWriter, chunks []string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fl, _ := w.(http.Flusher)
	for _, c := range chunks {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
		if fl != nil {
			fl.Flush()
		}
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")

}

func TestToolUseEndToEnd(t *testing.T) {
	var n atomic.Int32
	var req0, req1 wireChatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1))
		var body wireChatRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		if i == 1 {
			req0 = body
			writeSSE(w, []string{
				sseLine(toolCallDelta(0, "call_1", "lookup", ""), ""),
				sseLine(toolCallDelta(0, "", "", "{\"q\":"), ""),
				sseLine(toolCallDelta(0, "", "", "\"du an 1\"}"), "tool_"+"calls"),
			})
			return
		}
		req1 = body
		writeSSE(w, []string{
			sseLine(map[string]any{"content": "Du an 1 la du an demo."}, "stop"),
		})
	}))
	defer srv.Close()

	var executed atomic.Int32
	cfg := testFastConfig()
	reg := NewToolRegistry()
	cfg.Tools = reg
	tracer := NewTraceRecorder()
	cfg.ToolTracer = tracer
	reg.MustRegister(&stubTool{name: "lookup", fn: func(_ context.Context, args json.RawMessage) (string, error) {
		executed.Add(1)
		var m map[string]any
		_ = json.Unmarshal(args, &m)
		return "KQ: " + fmt.Sprint(m["q"]), nil
	}})
	store := NewMemorySessionStore()
	mgr := NewAgentManager(cfg, NewOpenAICompatStreamer(srv.URL, "sk-key", "glm-test"), store)

	res, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:    "tool-e2e",
		SystemPrompt: "Sys",
		Prompt:       "Tra cuu du an 1",
	}, false)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}

	if executed.Load() != 1 {
		t.Fatalf("tool executed %d times", executed.Load())
	}
	if res.Answer != "Du an 1 la du an demo." {
		t.Fatalf("answer = %q", res.Answer)
	}
	if len(req0.Tools) != 1 || req0.Tools[0].Function.Name != "lookup" {
		t.Fatalf("req0 tools = %+v", req0.Tools)
	}

	sawAssistant := false
	sawToolMsg := false
	for _, m := range req1.Messages {
		if m.Role == "assistant" && len(m.ToolCalls) == 1 && m.ToolCalls[0].ID == "call_1" {
			sawAssistant = true
		}
		if m.Role == "tool" && m.ToolCallID == "call_1" && strings.Contains(m.Content, "KQ: du an 1") {
			sawToolMsg = true
		}
	}
	if !sawAssistant || !sawToolMsg {
		t.Fatalf("req1 messages missing tool pair: %+v", req1.Messages)
	}

	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Name != "lookup" || res.ToolCalls[0].CallID != "call_1" {
		t.Fatalf("turn tool trace = %+v", res.ToolCalls)
	}
	if res.ToolCalls[0].IsError {
		t.Fatal("trace must not be error")
	}
	recs := tracer.Records()
	if len(recs) != 1 || recs[0].Sequence != 1 {
		t.Fatalf("tracer records = %+v", recs)
	}
	sess, _ := store.Load(context.Background(), "tool-e2e")
	sawCallEv, sawResultEv := false, false
	for _, ev := range sess.Events() {
		if ev.Type == EventToolCall {
			var d ToolCallData
			_ = json.Unmarshal(ev.Data, &d)
			if d.Name == "lookup" && d.CallID == "call_1" {
				sawCallEv = true
			}
		}
		if ev.Type == EventToolResult {
			var d ToolResultData
			_ = json.Unmarshal(ev.Data, &d)
			if d.Content == "KQ: du an 1" && !d.IsError {
				sawResultEv = true
			}
		}
	}
	if !sawCallEv || !sawResultEv {
		t.Fatalf("session events missing: call=%v result=%v", sawCallEv, sawResultEv)
	}
}

func TestToolUseBudgetCapOmitsDeclarations(t *testing.T) {
	var n atomic.Int32
	var raw3 map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1))
		if i <= 2 {
			writeSSE(w, []string{
				sseLine(toolCallDelta(0, "call_x", "lookup", ""), "tool_"+"calls"),
			})
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&raw3)
		writeSSE(w, []string{
			sseLine(map[string]any{"content": "Tra loi cuoi cung."}, "stop"),
		})
	}))
	defer srv.Close()

	var executed atomic.Int32
	cfg := testFastConfig()
	cfg.MaxToolSteps = 1
	reg := NewToolRegistry()
	cfg.Tools = reg
	reg.MustRegister(&stubTool{name: "lookup", fn: func(context.Context, json.RawMessage) (string, error) {
		executed.Add(1)
		return "KQ", nil
	}})
	mgr := NewAgentManager(cfg, NewOpenAICompatStreamer(srv.URL, "sk-key", "glm-test"), NewMemorySessionStore())

	res, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:    "tool-cap",
		SystemPrompt: "Sys",
		Prompt:       "Hoi gi do",
	}, false)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if executed.Load() != 1 {
		t.Fatalf("tool executed %d times (budget cap must stop round 2)", executed.Load())
	}
	if _, has := raw3["too"+"ls"]; has {
		t.Fatal("request 3 must omit tool declarations after budget cap")
	}
	if res.Answer != "Tra loi cuoi cung." {
		t.Fatalf("answer = %q", res.Answer)
	}
}

func TestToolUseErrorAndTimeout(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1))
		name := "boom"
		if i == 2 {
			name = "slow"
		}
		if i >= 3 {
			writeSSE(w, []string{
				sseLine(map[string]any{"content": "Da xu ly loi."}, "stop"),
			})
			return
		}
		writeSSE(w, []string{
			sseLine(toolCallDelta(0, "c"+fmt.Sprint(i), name, ""), "tool_"+"calls"),
		})
	}))
	defer srv.Close()

	cfg := testFastConfig()
	cfg.ToolTimeout = 50 * time.Millisecond
	reg := NewToolRegistry()
	cfg.Tools = reg
	tracer := NewTraceRecorder()
	cfg.ToolTracer = tracer
	reg.MustRegister(&stubTool{name: "boom", fn: func(context.Context, json.RawMessage) (string, error) {
		return "", errors.New("nope")
	}})
	reg.MustRegister(&stubTool{name: "slow", fn: func(ctx context.Context, _ json.RawMessage) (string, error) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
			return "late", nil
		}
	}})
	mgr := NewAgentManager(cfg, NewOpenAICompatStreamer(srv.URL, "sk-key", "glm-test"), NewMemorySessionStore())

	res, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:    "tool-err",
		SystemPrompt: "Sys",
		Prompt:       "Chay thu",
	}, false)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if res.Answer != "Da xu ly loi." {
		t.Fatalf("answer = %q", res.Answer)
	}

	if len(res.ToolCalls) != 2 {
		t.Fatalf("tool calls = %+v", res.ToolCalls)
	}
	if !res.ToolCalls[0].IsError || !strings.Contains(res.ToolCalls[0].Error, "nope") {
		t.Fatalf("boom trace = %+v", res.ToolCalls[0])
	}
	if !res.ToolCalls[1].IsError {
		t.Fatalf("slow trace = %+v", res.ToolCalls[1])
	}
	recs := tracer.Records()
	if len(recs) != 2 || recs[0].Sequence > recs[1].Sequence {
		t.Fatalf("tracer = %+v", recs)
	}
}

func TestAssistantAttemptToolCallSettle(t *testing.T) {
	a := NewAssistantStreamAttempt()
	a.Push(StreamChunk{ToolCallDeltas: []ToolCallDelta{{Index: 0, ID: "c1", Name: "lookup"}}})
	a.Push(StreamChunk{ToolCallDeltas: []ToolCallDelta{{Index: 0, ArgumentsDelta: "{\"q\":"}}})
	a.Push(StreamChunk{ToolCallDeltas: []ToolCallDelta{{Index: 0, ArgumentsDelta: "\"x\"}"}}})
	a.Push(StreamChunk{FinishReason: FinishToolCalls})
	res := a.Finalize(nil)
	if res.Error != nil {
		t.Fatalf("unexpected error: %v", res.Error)
	}
	if len(res.Blocks) != 1 || res.Blocks[0].Type != BlockToolCall {
		t.Fatalf("blocks = %+v", res.Blocks)
	}
	b := res.Blocks[0]
	if b.ToolName != "lookup" || b.ToolCallID != "c1" || b.Text != "{\"q\":\"x\"}" {
		t.Fatalf("block = %+v", b)
	}
}

func TestAssistantAttemptMaxTokensDropsToolCalls(t *testing.T) {
	a := NewAssistantStreamAttempt()
	a.Push(StreamChunk{ToolCallDeltas: []ToolCallDelta{{Index: 0, ID: "c1", Name: "lookup", ArgumentsDelta: "{\"q\":\"tra"}}})
	a.Push(StreamChunk{FinishReason: FinishMaxTokens})
	res := a.Finalize(nil)
	if len(res.Blocks) != 0 {
		t.Fatalf("truncated tool call must be dropped, got %+v", res.Blocks)
	}
	if res.FinishReason != FinishMaxTokens {
		t.Fatalf("finish = %v", res.FinishReason)
	}
}

func TestAssistantAttemptUnnamedToolCallFailsClosed(t *testing.T) {
	a := NewAssistantStreamAttempt()
	a.Push(StreamChunk{ToolCallDeltas: []ToolCallDelta{{Index: 0, ID: "c1", ArgumentsDelta: "{}"}}})
	a.Push(StreamChunk{FinishReason: FinishToolCalls})
	res := a.Finalize(nil)
	if res.Error == nil || res.Error.Code != ErrCodeEmptyResponse {
		t.Fatalf("expected EMPTY_RESPONSE retry classification, got finish=%v err=%v", res.FinishReason, res.Error)
	}
}

func TestClassifyGateway503Wrapped429ExtractsResetAfter(t *testing.T) {
	detail := `[openai-compatible-chat/zai-org/GLM-5.3-Flash] [429]: {"error":{"message":"Rate limit exceeded. Remaining: 0 (reset after 2s)"}}`
	err := ClassifyHTTPStatusError(http.StatusServiceUnavailable, detail, 0)
	if err.Code != ErrCodeRateLimit {
		t.Fatalf("expected %s for 503-wrapped 429, got %s", ErrCodeRateLimit, err.Code)
	}
	if !err.IsRetryable() {
		t.Fatalf("expected retryable error")
	}
	if err.RetryAfter < 2*time.Second {
		t.Fatalf("expected RetryAfter >= 2s parsed from detail, got %v", err.RetryAfter)
	}

	// Gateway reset-after 35s should not be clamped down to 20s MaxDelay by EvaluateRetry.
	err35 := ClassifyHTTPStatusError(http.StatusServiceUnavailable, `[429]: (reset after 35s)`, 0)
	ok, _, delay := EvaluateRetry(DefaultRetryPolicy(), err35, 1)
	if !ok || delay < 35*time.Second {
		t.Fatalf("expected EvaluateRetry to wait >= 35s cooldown, got ok=%v delay=%v", ok, delay)
	}
}

// Calls over the dispatch cap must receive an isError result: providers
// require every tool_call_id to get a matching result message, so a silent
// drop made the next model request a guaranteed 400.
func TestToolExecutorCapAnswersOverflowCalls(t *testing.T) {
	reg := NewToolRegistry()
	reg.MustRegister(&stubTool{name: "ok", fn: func(context.Context, json.RawMessage) (string, error) {
		return "done", nil
	}})
	e := &ToolExecutor{Registry: reg, Timeout: time.Second, MaxCallsPerStep: 2}

	var calls []ToolCall
	for i := 0; i < 4; i++ {
		calls = append(calls, ToolCall{ID: fmt.Sprintf("c%d", i), Name: "ok", Arguments: "{}"})
	}
	results, records := e.Execute(context.Background(), 1, 1, calls)

	if len(results) != len(calls) {
		t.Fatalf("results = %d, want one per input call (%d)", len(results), len(calls))
	}
	if len(records) != len(calls) {
		t.Fatalf("trace records = %d, want %d", len(records), len(calls))
	}
	for _, res := range results[:2] {
		if res.IsError {
			t.Fatalf("executed call errored: %+v", res)
		}
	}
	for _, res := range results[2:] {
		if !res.IsError || !strings.Contains(res.Content, "dispatch cap") {
			t.Fatalf("overflow call result = %+v, want a dispatch-cap error", res)
		}
	}
}
