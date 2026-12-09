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
	mu  sync.Mutex
	w   io.Writer
	now func() time.Time // stubbed in tests
}

// NewRunLog returns a trace writing JSON lines to w; w may be a file or
// stderr (the --log flag maps "-" to stderr for a live tail).
func NewRunLog(w io.Writer) *RunLog {
	if w == nil {
		return nil
	}
	return &RunLog{w: w, now: time.Now}
}

// event writes one JSON line under the sink lock so concurrent seats do
// not interleave bytes.
func (l *RunLog) event(fields map[string]any) {
	if l == nil {
		return
	}
	fields["ts"] = l.now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(fields)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.w.Write(append(b, '\n'))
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

// Result closes a call attempt: the raw answer, the failure if any, wall
// clock, and the tokens the attempt consumed (accounted even on failure
// paths, matching the usage ledger).
func (l *RunLog) Result(seq, attempt int, tag, model, answer string, err error, d time.Duration, in, out int64) {
	f := map[string]any{
		"event":         "result",
		"seq":           seq,
		"attempt":       attempt,
		"tag":           tag,
		"model":         model,
		"duration_ms":   d.Milliseconds(),
		"input_tokens":  in,
		"output_tokens": out,
		"ok":            err == nil,
		"answer":        answer,
	}
	if err != nil {
		f["error"] = err.Error()
	}
	l.event(f)
}
