package scout

import (
	"fmt"
	"strings"
	"time"
)

// asInt reads a numeric field from an in-memory event map (int, int64 or
// float64 — these raw maps never round-trip through JSON encoding).
func asInt(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	default:
		return 0
	}
}

// appendTail keeps the last ~160 runes of accumulated stream text so the
// console line shows what the model is thinking RIGHT NOW, not the whole
// reasoning history.
func appendTail(tail, delta string) string {
	tail += delta
	if len(tail) > 640 {
		if r := []rune(tail); len(r) > 160 {
			tail = string(r[len(r)-160:])
		}
	}
	return tail
}

// oneLine flattens text onto a single console line, capped at maxRunes.
func oneLine(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if r := []rune(s); len(r) > maxRunes {
		s = string(r[len(r)-maxRunes:])
	}
	return s
}

// humanChars renders a char count compactly: 823, 63.9K, 1.2M.
func humanChars(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// humanEvent renders one run-log event as a single human-readable console
// line: who called, which model, what was sent, what the tools did, what
// the model is thinking right now. The JSONL trace stays the machine
// source of truth; this mirror is for the person tailing the run — every
// role may span several models, so every line names both.
// Returned "" means the event has no console rendering (skipped).
func humanEvent(t time.Time, ev map[string]any) string {
	kind, _ := ev["event"].(string)
	stamp := t.Format("15:04:05")
	seq := asInt(ev["seq"])
	att := asInt(ev["attempt"])
	tag, _ := ev["tag"].(string)
	model, _ := ev["model"].(string)
	prefix := fmt.Sprintf("[%s]", stamp)
	at := func() string {
		s := fmt.Sprintf("%s %s#%d", prefix, tag, seq)
		if att > 0 {
			s += fmt.Sprintf(" att=%d", att)
		}
		if model != "" {
			s += " model=" + model
		}
		return s
	}

	switch kind {
	case "run_start":
		artifact, _ := ev["artifact"].(string)
		return fmt.Sprintf("%s RUN %s (%d lines) — bat dau\n", prefix, artifact, asInt(ev["lines"]))
	case "call":
		user, _ := ev["user"].(string)
		return fmt.Sprintf("%s | user: %s\n", at(), oneLine(user, 140))
	case "progress":
		active, _ := ev["active"].(string)
		tail, _ := ev["tail"].(string)
		return fmt.Sprintf("%s %s %s/%s | %s\n", at(), active,
			humanChars(int(asInt(ev["think_chars"]))), humanChars(int(asInt(ev["content_chars"]))),
			oneLine(tail, 120))
	case "turn":
		finish, _ := ev["finish"].(string)
		tools, _ := ev["tools"].([]any)
		line := fmt.Sprintf("%s finish=%s steps=%d tools=%d\n", at(), finish, asInt(ev["steps"]), len(tools))
		for _, tl := range tools {
			tr, ok := tl.(map[string]any)
			if !ok {
				continue
			}
			name, _ := tr["name"].(string)
			args, _ := tr["arguments"].(string)
			detail := oneLine(tr["result"].(string), 80)
			if errS, _ := tr["error"].(string); errS != "" {
				detail = "ERROR: " + oneLine(errS, 80)
			}
			line += fmt.Sprintf("%s   tool %s(%s) %dms -> %s\n", prefix, name, oneLine(args, 100), asInt(tr["durationMs"]), detail)
		}
		return line
	case "result":
		ok, _ := ev["ok"].(bool)
		status := "OK"
		if !ok {
			status = "FAIL"
		}
		line := fmt.Sprintf("%s %s in=%s out=%s cache=%s %.1fs",
			at(), status,
			humanChars(int(asInt(ev["input_tokens"]))), humanChars(int(asInt(ev["output_tokens"]))),
			humanChars(int(asInt(ev["cache_read_tokens"]))),
			float64(asInt(ev["duration_ms"]))/1000)
		if !ok {
			errS, _ := ev["error"].(string)
			line += " | " + oneLine(errS, 120)
		}
		return line + "\n"
	case "retry":
		class, _ := ev["class"].(string)
		return fmt.Sprintf("%s retry class=%s delay=%.1fs\n", at(), class, float64(asInt(ev["delay_ms"]))/1000)
	case "engine_retry":
		code, _ := ev["code"].(string)
		msg, _ := ev["message"].(string)
		return fmt.Sprintf("%s engine-retry %s delay=%.1fs | %s\n", at(), code, float64(asInt(ev["delay_ms"]))/1000, oneLine(msg, 100))
	case "exhausted":
		reason, _ := ev["reason"].(string)
		errS, _ := ev["error"].(string)
		return fmt.Sprintf("%s EXHAUSTED reason=%s | %s\n", at(), reason, oneLine(errS, 120))
	case "seat_done":
		seat, _ := ev["seat"].(string)
		return fmt.Sprintf("%s SEAT %s#%d xong: %d findings\n", prefix, seat, asInt(ev["idx"]), asInt(ev["count"]))
	case "seat_error":
		seat, _ := ev["seat"].(string)
		errS, _ := ev["error"].(string)
		return fmt.Sprintf("%s SEAT %s#%d LOI: %s\n", prefix, seat, asInt(ev["idx"]), oneLine(errS, 120))
	case "gate_decision":
		decision, _ := ev["decision"].(string)
		reason, _ := ev["reason"].(string)
		return fmt.Sprintf("%s GATE %s | %s\n", prefix, decision, oneLine(reason, 120))
	case "gate_judged":
		verdict, _ := ev["verdict"].(string)
		return fmt.Sprintf("%s GATE judged=%s\n", prefix, verdict)
	case "run_end":
		return fmt.Sprintf("%s RUN END exit=%d seats=%d/%d clusters=%d open_major=%d\n",
			prefix, asInt(ev["exit_code"]), asInt(ev["seats"]), asInt(ev["seats_total"]),
			asInt(ev["clusters"]), asInt(ev["open_major"]))
	default:
		// Refs/hits/cluster/judge bookkeeping: named but not rendered —
		// the report is their human surface. Adding lines here later is
		// additive and safe.
		return ""
	}
}
