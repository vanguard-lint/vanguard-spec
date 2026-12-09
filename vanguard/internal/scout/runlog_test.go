package scout

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	agentloop "github.com/vanguard-lint/vanguard/internal/agentloop"
)

// A run log's every line must be valid JSON with a timestamp, and a nil
// RunLog must be a silent no-op — no event may ever fail a review.
func TestRunLogNilIsNoOp(t *testing.T) {
	var l *RunLog
	l.RunStart("doc.md", 3, []string{"a"})
	l.Call(1, 0, "seat", "m", "sys", "usr")
	l.Result(1, 0, "seat", "m", "ans", nil, 0, 0, 0)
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
		if callsSeen[i]["system"] != "system-prompt" || callsSeen[i]["user"] != "user-prompt" {
			t.Fatalf("call %d must carry the full prompt: %v", i, callsSeen[i])
		}
		// A no-tools call (plain ask) still records an empty tool trace.
		if tools := turns[i]["tools"].([]any); len(tools) != 0 {
			t.Fatalf("no-tools turn %d must carry an empty tool list: %v", i, turns[i])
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
