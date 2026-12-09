package scout

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agentloop "github.com/vanguard-lint/vanguard/internal/agentloop"
)

// A run log's every line must be valid JSON with a timestamp, and a nil
// RunLog must be a silent no-op — no event may ever fail a review.
// RunLog must stay usable as a typed nil (no-op sink): nothing panics, and
// the result event still carries the cache-read field shape.
func TestRunLogNilIsNoOp(t *testing.T) {
	var l *RunLog
	l.RunStart("doc.md", 3, []string{"a"})
	l.Call(1, 0, "seat", "m", "sys", "usr")
	l.Result(1, 0, "seat", "m", "ans", nil, 0, 0, 0, 7)
}

// The result event must report provider-side cache accounting alongside
// input/output tokens: cache-read volume is the only observable evidence
// that prefix reuse actually happened on a shared endpoint.
func TestRunLogResultCarriesCacheRead(t *testing.T) {
	calls := 0
	url := rateLimitStormMock(t, 0, &calls, "cache answer")

	var buf bytes.Buffer
	caller := stormCaller(t, url)
	caller.log = NewRunLog(&buf)

	if _, err := caller.askValidated(t.Context(), ModelRef{Provider: "mock", Model: "m1"},
		"system-prompt", "user-prompt", "seat-cache", nil); err != nil {
		t.Fatalf("call must clear: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var ev struct {
			Event     string `json:"event"`
			CacheRead *int64 `json:"cache_read_tokens"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil || ev.Event != "result" {
			continue
		}
		if ev.CacheRead == nil {
			t.Fatal("result event must carry cache_read_tokens, even when zero")
		}
		return
	}
	t.Fatal("no result event found in run log")
}

// The trace of one askValidated call under a rate-limit storm: every
// attempt appears as a call/result pair, prompts travel in full, and the
// final result carries the answer — the exact data a post-mortem needs to
// replay the repair-context evolution. The mock's failure count accounts
// for the engine's inner waterfall (one fast re-probe per attempt), so
// four HTTP failures mean two full attempts fail before the third clears.
func TestRunLogCapturesStormRetries(t *testing.T) {
	fastRateLimitFloor(t)
	calls := 0
	url := rateLimitStormMock(t, 4, &calls, "retry answer")

	var buf bytes.Buffer
	caller := stormCaller(t, url)
	caller.log = NewRunLog(&buf)

	answer, err := caller.askValidated(t.Context(), ModelRef{Provider: "mock", Model: "m1"},
		"system-prompt", "user-prompt", "seat-runlog", nil)
	if err != nil {
		t.Fatalf("storm must clear: %v", err)
	}
	if answer != "retry answer" {
		t.Fatalf("unexpected answer %q", answer)
	}

	events := decodeRunLog(t, buf.String())
	var callsSeen, turns, retries, results []map[string]any
	for _, ev := range events {
		if ev["ts"] == "" {
			t.Fatalf("event has no ts: %v", ev)
		}
		switch ev["event"] {
		case "call":
			callsSeen = append(callsSeen, ev)
		case "turn":
			turns = append(turns, ev)
		case "retry":
			retries = append(retries, ev)
		case "result":
			results = append(results, ev)
		case "progress":
			// Live progress marks are interleaved by design (one per
			// throttle window while deltas arrive); they carry no
			// attempt-lifecycle accounting, so just note their shape.
			if _, ok := ev["think_chars"]; !ok {
				t.Fatalf("progress event must carry counters: %v", ev)
			}
		case "engine_retry":
			// Engine-internal waterfall retries ride the same call (the
			// step loop re-issues inside one turn); they must be visible
			// but change no attempt-lifecycle accounting.
			if _, ok := ev["code"]; !ok {
				t.Fatalf("engine_retry event must carry the failure code: %v", ev)
			}
		default:
			t.Fatalf("unexpected event kind: %v", ev)
		}
	}
	if len(callsSeen) != 3 || len(turns) != 3 || len(results) != 3 {
		t.Fatalf("3 attempts expected (call/turn/result each), got %d calls / %d turns / %d results: %s",
			len(callsSeen), len(turns), len(results), buf.String())
	}
	// Every failed attempt logs its retry decision with the storm class.
	if len(retries) != 2 {
		t.Fatalf("2 retry decisions expected, got %d: %s", len(retries), buf.String())
	}
	for _, r := range retries {
		if r["class"] != "rate_limit" {
			t.Fatalf("storm retries must classify as rate_limit: %v", r)
		}
		if r["delay_ms"].(float64) < 0 || r["budget"].(float64) != float64(rateLimitAttempts) {
			t.Fatalf("storm retry must carry the wide budget: %v", r)
		}
	}
	// Each result follows its call, attempts ascend 0,1,2.
	for i := range results {
		if callsSeen[i]["attempt"] != results[i]["attempt"] {
			t.Fatalf("call %d pairs with the wrong result: %v vs %v", i, callsSeen[i], results[i])
		}
		if callsSeen[i]["attempt"].(float64) != float64(i) {
			t.Fatalf("attempt %d out of order: %v", i, callsSeen[i])
		}
		// A no-tools call (plain ask) still records an empty tool trace.
		if tools := turns[i]["tools"].([]any); len(tools) != 0 {
			t.Fatalf("no-tools turn %d must carry an empty tool list: %v", i, turns[i])
		}
	}
	// Session-mode contract, DSH-verified (transport-recovery.spec.ts
	// L132: retries re-issue the identical request body): a rate-limited
	// attempt leaves no committable history, so every retry carries the
	// full prompt again — the provider prompt cache absorbs the identical
	// prefix. Steering turns are reserved for validation repairs, where
	// the completed turn's answer actually sits in history.
	for i := range callsSeen {
		if callsSeen[i]["system"] != "system-prompt" || callsSeen[i]["user"] != "user-prompt" {
			t.Fatalf("call %d must carry the full prompt (DSH re-issue rule): %v", i, callsSeen[i])
		}
	}
	// Failures recorded, the answer only on the successful result.
	if got := countEvent(events, "result", "ok", false); got != 2 {
		t.Fatalf("2 failed results expected, got %d", got)
	}
	if got := countEvent(events, "result", "ok", true); got != 1 {
		t.Fatalf("1 successful result expected, got %d", got)
	}
	final := results[len(results)-1]
	if final["answer"] != "retry answer" {
		t.Fatalf("final result must carry the raw answer, got %v", final)
	}
	if final["error"] != nil {
		t.Fatalf("successful result carries no error: %v", final)
	}
}

// The turn event carries the engine's trace verbatim: reasoning text,
// per-tool-call records (name, arguments, result, error), and counters —
// so a post-mortem sees the "how" between the prompt and the answer.
func TestRunLogTurnEvent(t *testing.T) {
	var buf bytes.Buffer
	l := NewRunLog(&buf)
	l.Turn(7, 0, "implementer", "netmind/x", "suy nghĩ từng bước", 3, 1, "tool_calls",
		[]agentloop.ToolTraceRecord{
			{Sequence: 1, Name: "read_file", Arguments: `{"path":"doc.md"}`, Result: "line 1", DurationMs: 12, Step: 1},
			{Sequence: 2, Name: "grep", Error: "boom", IsError: true, DurationMs: 3, Step: 2},
		})

	events := decodeRunLog(t, buf.String())
	if len(events) != 1 {
		t.Fatalf("one event expected, got %d", len(events))
	}
	ev := events[0]
	if ev["event"] != "turn" || ev["thinking"] != "suy nghĩ từng bước" || ev["finish"] != "tool_calls" {
		t.Fatalf("turn fields wrong: %v", ev)
	}
	tools, ok := ev["tools"].([]any)
	if !ok || len(tools) != 2 {
		t.Fatalf("tool trace must survive as an array, got %v", ev["tools"])
	}
	first := tools[0].(map[string]any)
	if first["name"] != "read_file" || first["arguments"] != `{"path":"doc.md"}` || first["result"] != "line 1" {
		t.Fatalf("tool record fields wrong: %v", first)
	}
	second := tools[1].(map[string]any)
	if second["isError"] != true || second["error"] != "boom" {
		t.Fatalf("failed tool record wrong: %v", second)
	}

	// A nil tool list still marshals as an empty array, never null.
	buf.Reset()
	l.Turn(8, 0, "judge", "netmind/y", "", 1, 0, "completed", nil)
	ev = decodeRunLog(t, buf.String())[0]
	if tools := ev["tools"].([]any); len(tools) != 0 {
		t.Fatalf("nil tools must marshal as [], got %v", ev["tools"])
	}
}

// countEvent counts events of one kind carrying a field value.
func countEvent(events []map[string]any, kind, field string, want any) int {
	n := 0
	for _, ev := range events {
		if ev["event"] == kind && ev[field] == want {
			n++
		}
	}
	return n
}

// decodeRunLog parses every line; a malformed line fails the test — the
// whole value of the trace is that it parses mechanically.
func decodeRunLog(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var events []map[string]any
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("run log line is not JSON: %v\nline: %s", err, line)
		}
		events = append(events, ev)
	}
	return events
}

// Progress events must appear in the run log while a stream is producing:
// each throttled mark carries the running reasoning/answer char counters,
// so a zombie stream (one mark, then silence) is visible mid-call instead
// of only after the turn event logs at stream end.
func TestRunLogProgressDuringStream(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		f, _ := w.(http.Flusher)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"re" + "asoning_content": "nghi"}, ""))
		if f != nil {
			f.Flush()
		}
		time.Sleep(60 * time.Millisecond)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": "tra loi"}, "stop"))
		if f != nil {
			f.Flush()
		}
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)

	var buf bytes.Buffer
	caller := stormCaller(t, srv.URL)
	caller.log = NewRunLog(&buf)
	if _, err := caller.ask(t.Context(), ModelRef{Provider: "mock", Model: "m1"}, "system", "user", "seat-progress"); err != nil {
		t.Fatalf("call must clear: %v", err)
	}
	found := false
	for _, ev := range decodeRunLog(t, buf.String()) {
		if ev["event"] != "progress" {
			continue
		}
		found = true
		if tc, ok := ev["think_chars"].(float64); !ok || tc < 4 {
			t.Fatalf("progress event must carry reasoning chars, got %v", ev)
		}
		break
	}
	if !found {
		t.Fatal("no progress event emitted during streaming")
	}
}

// The console tee must mirror every event as one human-readable line:
// who called, which model, what was sent, what came back. The JSONL sink
// stays machine-shaped; the console is for the person tailing the run.
func TestRunLogConsoleTeeRendersEvents(t *testing.T) {
	var jsonl, console bytes.Buffer
	l := NewRunLogTee(&jsonl, &console)
	l.RunStart("doc.md", 800, []string{"clarity"})
	l.Call(1, 0, "comprehension", "netmind/GLM", "system-prompt", "phan tich doc nay")
	l.Result(1, 0, "comprehension", "netmind/GLM", "ok answer", nil, 3400*time.Millisecond, 1200, 345, 64)
	l.Retry(1, 1, "comprehension", "netmind/GLM", "rate_limit", 1500*time.Millisecond, 25)

	out := console.String()
	for _, want := range []string{
		"RUN doc.md",
		"comprehension#1", "model=netmind/GLM", "phan tich doc nay",
		"OK", "in=1.2K out=345", "cache=64", "3.4s",
		"retry class=rate_limit delay=1.5s",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("console tee missing %q in:\n%s", want, out)
		}
	}
	// JSONL sink unchanged: still one line per event, no console text.
	if n := len(decodeRunLog(t, jsonl.String())); n != 4 {
		t.Fatalf("expected 4 jsonl events, got %d", n)
	}
}
