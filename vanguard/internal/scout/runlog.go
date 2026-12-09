package scout

import (
	"encoding/json"
	"io"
	"sync"
	"time"

	agentloop "github.com/vanguard-lint/vanguard/internal/agentloop"
)

// RunLog records the raw process trace of one scout run as JSON lines
// (design §Output: Run log). It is a side channel for post-mortems and
// prompt/answer studies: a nil RunLog is a no-op, write errors are
// swallowed, and no event ever changes a verdict, an exit code, or a
// retry decision. A log contains the sanitized artifact and every raw
// model answer, so callers keep it out of the store and out of git.
type RunLog struct {
	mu      sync.Mutex
	w       io.Writer
	console io.Writer        // optional human-readable mirror of every event
	now     func() time.Time // stubbed in tests
}

// NewRunLog returns a trace writing JSON lines to w; w may be a file or
// stderr (the --log flag maps "-" to stderr for a live tail).
func NewRunLog(w io.Writer) *RunLog {
	if w == nil {
		return nil
	}
	return &RunLog{w: w, now: time.Now}
}

// NewRunLogTee additionally mirrors every event to console as one
// human-readable line (see humanEvent): who called, which model, what was
// sent, what the tools did, what the model is thinking right now. The
// JSONL sink stays machine-shaped; the console is for the person tailing
// the run.
func NewRunLogTee(w, console io.Writer) *RunLog {
	l := NewRunLog(w)
	if l != nil {
		l.console = console
	}
	return l
}

// event writes one JSON line under the sink lock so concurrent seats do
// not interleave bytes; a console mirror, when set, receives the
// human-readable rendering of the same event under the same lock.
func (l *RunLog) event(fields map[string]any) {
	if l == nil {
		return
	}
	t := l.now()
	fields["ts"] = t.UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(fields)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.w.Write(append(b, '\n'))
	if l.console != nil {
		line := humanEvent(t.Local(), fields)
		if line != "" {
			_, _ = io.WriteString(l.console, line)
		}
	}
}

// RunStart opens the trace: what is being reviewed and by whom.
func (l *RunLog) RunStart(artifact string, lineCount int, seats []string) {
	l.event(map[string]any{
		"event":    "run_start",
		"artifact": artifact,
		"lines":    lineCount,
		"seats":    seats,
	})
}

// Call records one model call attempt exactly as sent — the full system
// and user prompt, so a post-mortem can replay the repair-context
// evolution attempt by attempt.
func (l *RunLog) Call(seq, attempt int, tag, model, system, user string) {
	l.event(map[string]any{
		"event":   "call",
		"seq":     seq,
		"attempt": attempt,
		"tag":     tag,
		"model":   model,
		"system":  system,
		"user":    user,
	})
}

// Turn records what happened inside the turn — the "how" between the
// prompt and the answer: the model's streamed reasoning text, the
// per-tool-call trace (name, arguments, result, error, duration, step),
// and the step/retry/finish counters, all captured from the engine's
// turn result without touching the engine itself.
func (l *RunLog) Turn(seq, attempt int, tag, model, thinking string, steps, retries int, finish string, tools []agentloop.ToolTraceRecord) {
	toolList := any(tools)
	if tools == nil {
		toolList = []any{}
	}
	l.event(map[string]any{
		"event":    "turn",
		"seq":      seq,
		"attempt":  attempt,
		"tag":      tag,
		"model":    model,
		"thinking": thinking,
		"steps":    steps,
		"retries":  retries,
		"finish":   finish,
		"tools":    toolList,
	})
}

// RunEnd closes the trace on every path — gate stop included — with the
// outcome the report will carry.
func (l *RunLog) RunEnd(exit int, seatsResp, seatsTotal, clusters, openMajor int, degraded, execFail bool, stop string) {
	f := map[string]any{
		"event":       "run_end",
		"exit_code":   exit,
		"seats":       seatsResp,
		"seats_total": seatsTotal,
		"clusters":    clusters,
		"open_major":  openMajor,
		"degraded":    degraded,
		"exec_failed": execFail,
	}
	if stop != "" {
		f["stop_reason"] = stop
	}
	l.event(f)
}

// Hits records every redaction or mechanical hit of one layer: the rule,
// line, and severity per hit.
func (l *RunLog) Hits(event string, hits []LintHit) {
	if hits == nil {
		l.event(map[string]any{"event": event, "count": 0, "hits": []any{}})
		return
	}
	l.event(map[string]any{"event": event, "count": len(hits), "hits": hits})
}

// Refs records the reference check outcome: every unresolved reference
// with its type, line, value, reason, and disclaimer flag.
func (l *RunLog) Refs(resolved, unresolved int, items []Ref) {
	list := any(items)
	if items == nil {
		list = []any{}
	}
	l.event(map[string]any{
		"event":      "refs",
		"resolved":   resolved,
		"unresolved": unresolved,
		"items":      list,
	})
}

// MechFindings records the mechanical findings produced before any seat
// runs: seat "refs", evidence mechanical, verdicts unreachable by votes.
func (l *RunLog) MechFindings(fs []Finding) {
	list := any(fs)
	if fs == nil {
		list = []any{}
	}
	l.event(map[string]any{"event": "mech_findings", "count": len(fs), "findings": list})
}

// SeatDone records one seat instance's parsed output: the full findings
// list exactly as the seat delivered it, before clustering. idx is the
// roster-order instance slot.
func (l *RunLog) SeatDone(idx int, seat, model string, findings []Finding) {
	list := any(findings)
	if findings == nil {
		list = []any{}
	}
	l.event(map[string]any{
		"event": "seat_done", "idx": idx, "seat": seat, "model": model,
		"count": len(findings), "findings": list,
	})
}

// SeatError records a seat instance whose vote was discarded.
func (l *RunLog) SeatError(idx int, seat, model string, err error) {
	l.event(map[string]any{
		"event": "seat_error", "idx": idx, "seat": seat, "model": model,
		"error": err.Error(),
	})
}

// GateClaim records what the comprehension phase produced: one entry per
// responded comprehension instance, in roster order. Entries carry the
// blocked flag, the reason, and the paraphrase — the gate routes on these.
func (l *RunLog) GateClaim(claims []map[string]any) {
	list := any(claims)
	if claims == nil {
		list = []any{}
	}
	l.event(map[string]any{
		"event": "gate_claim", "count": len(claims), "claims": list,
	})
}

// GateDecision records the gate's routing decision: which claim was
// picked and why the run goes to the judge or to the council.
func (l *RunLog) GateDecision(decision string, idx int, blocked bool, reason string) {
	l.event(map[string]any{
		"event": "gate_decision", "decision": decision, "idx": idx,
		"blocked": blocked, "reason": reason,
	})
}

// GateJudged records the gate judge's outcome on the blocked claim.
func (l *RunLog) GateJudged(verdict, rule string, stop bool) {
	l.event(map[string]any{
		"event": "gate_judged", "verdict": verdict, "rule": rule, "stop": stop,
	})
}

// ClusterNew records a finding opening a new cluster (no same-kind
// overlapping cluster accepted it).
func (l *RunLog) ClusterNew(clKind string, f Finding, id string) {
	l.event(map[string]any{
		"event": "cluster_new", "kind": clKind, "finding": f.ID, "seat": f.Seat,
		"span": []int{f.Span.FromLine, f.Span.ToLine}, "severity": f.Severity,
		"cluster": id,
	})
}

// ClusterMerge records a finding joining an overlapping same-kind
// cluster — the chairman's consensus mechanism.
func (l *RunLog) ClusterMerge(clKind string, f Finding, id string, unionFrom, unionTo int) {
	l.event(map[string]any{
		"event": "cluster_merge", "kind": clKind, "finding": f.ID, "seat": f.Seat,
		"span": []int{f.Span.FromLine, f.Span.ToLine}, "cluster": id,
		"union": []int{unionFrom, unionTo},
	})
}

// ClusterSkip records a REJECTED merge: the cluster overlaps but the
// span cap (or containment guard) refuses to grow it. First-class —
// this is where cross-confirmation can be lost.
func (l *RunLog) ClusterSkip(clKind string, f Finding, id string, reason string) {
	l.event(map[string]any{
		"event": "cluster_skip", "kind": clKind, "finding": f.ID, "seat": f.Seat,
		"cluster": id, "reason": reason,
	})
}

// VerdictRule records the verdict table's decision per cluster: why it
// confirmed mechanically, went to the judge, or stayed unverified.
func (l *RunLog) VerdictRule(id, clKind, severity, outcome, rule string, seats []string, mech bool) {
	l.event(map[string]any{
		"event": "verdict_rule", "cluster": id, "kind": clKind, "severity": severity,
		"outcome": outcome, "rule": rule, "seats": seats, "severity_mech": mech,
	})
}

// JudgeResult records one judge outcome per cluster.
func (l *RunLog) JudgeResult(id, verdict, rule string) {
	l.event(map[string]any{
		"event": "judge_result", "cluster": id, "verdict": verdict, "rule": rule,
	})
}

// JudgeSweep records the post-wave retry sweep: which clusters get one
// more judge attempt after the traffic has drained.
func (l *RunLog) JudgeSweep(ids []string) {
	list := any(ids)
	if ids == nil {
		list = []any{}
	}
	l.event(map[string]any{"event": "judge_sweep", "count": len(ids), "clusters": list})
}

// Retry records a retry decision: the failure class that triggered it,
// the chosen delay, and the attempt budget in force.
func (l *RunLog) Retry(seq, attempt int, tag, model, class string, delay time.Duration, budget int) {
	l.event(map[string]any{
		"event": "retry", "seq": seq, "attempt": attempt, "tag": tag, "model": model,
		"class": class, "delay_ms": delay.Milliseconds(), "budget": budget,
	})
}

// EngineRetry records a retry that happened INSIDE the engine — the step
// waterfall re-issuing after an idle-watchdog fire, an empty stream, or a
// transport error within one turn. Scout-level retries already have Retry;
// engine-level ones were invisible (a production run stared at a dead-quiet
// log for ten minutes while the waterfall cycled through zombie streams).
// DSH rule: nothing retries silently.
func (l *RunLog) EngineRetry(seq int, tag, code, message string, delayMs int64) {
	l.event(map[string]any{
		"event": "engine_retry", "seq": seq, "tag": tag,
		"code": code, "message": message, "delay_ms": delayMs,
	})
}

// Exhausted records a spent attempt budget: why the call gave up and
// what its last error was.
func (l *RunLog) Exhausted(seq int, tag, reason string, err error) {
	l.event(map[string]any{
		"event": "exhausted", "seq": seq, "tag": tag, "reason": reason,
		"error": err.Error(),
	})
}

// Result closes a call attempt: the raw answer, the failure if any, wall
// clock, and the tokens the attempt consumed (accounted even on failure
// paths, matching the usage ledger).
func (l *RunLog) Result(seq, attempt int, tag, model, answer string, err error, d time.Duration, in, out, cacheRead int64) {
	f := map[string]any{
		"event":             "result",
		"seq":               seq,
		"attempt":           attempt,
		"tag":               tag,
		"model":             model,
		"duration_ms":       d.Milliseconds(),
		"input_tokens":      in,
		"output_tokens":     out,
		"cache_read_tokens": cacheRead,
		"ok":                err == nil,
		"answer":            answer,
	}
	if err != nil {
		f["error"] = err.Error()
	}
	l.event(f)
}

// Progress reports live stream activity while a call is in flight: how much
// reasoning and answer text has arrived so far, plus the tail of the active
// stream (which side is talking and its latest text). Delta events are
// throttled by the caller (first mark immediately, then every few seconds) —
// a healthy long stream shows counters rising; a zombie stream (bytes flow,
// content never comes) shows a single mark and then silence, visible without
// waiting for the turn event that only logs at stream end.
func (l *RunLog) Progress(seq int, tag, active string, thinkChars, contentChars int, tail string) {
	f := map[string]any{
		"event":         "progress",
		"seq":           seq,
		"tag":           tag,
		"active":        active,
		"think_chars":   thinkChars,
		"content_chars": contentChars,
		"tail":          tail,
	}
	l.event(f)
}
