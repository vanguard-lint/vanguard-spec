package scout

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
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
	var callsSeen, results []map[string]any
	for _, ev := range events {
		if ev["ts"] == "" {
			t.Fatalf("event has no ts: %v", ev)
		}
		switch ev["event"] {
		case "call":
			callsSeen = append(callsSeen, ev)
		case "result":
			results = append(results, ev)
		default:
			t.Fatalf("unexpected event kind: %v", ev)
		}
	}
	if len(callsSeen) != 3 || len(results) != 3 {
		t.Fatalf("3 attempts expected (3 call/result pairs), got %d calls / %d results: %s",
			len(callsSeen), len(results), buf.String())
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
