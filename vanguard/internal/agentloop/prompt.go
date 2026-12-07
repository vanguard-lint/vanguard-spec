package agentloop

import (
	"regexp"
	"sort"
	"strings"
)

// PromptSection is an ordered static instruction fragment for system prompt assembly.
type PromptSection struct {
	ID       string
	Order    int
	Template string
}

// PromptContext is an ordered situational context fragment appended after sections.
type PromptContext struct {
	ID       string
	Order    int
	Template string
}

// SystemPromptUpdateMode controls how changed system prompts land on the session surface.
type SystemPromptUpdateMode string

const (
	// SystemUpdateHead rewrites surface node 0 in place (default DeepSeek Harness behavior).
	SystemUpdateHead SystemPromptUpdateMode = "head"
	// SystemUpdateInHistory appends a new system/message to preserve prior KV prefix cache.
	SystemUpdateInHistory SystemPromptUpdateMode = "in-history"
)

// SystemPromptBuilder mirrors @deepseek-ai/dsh-system-prompt section + {{var}} composition.
type SystemPromptBuilder struct {
	sections []PromptSection
	contexts []PromptContext
}

func NewSystemPromptBuilder(sections []PromptSection, contexts []PromptContext) *SystemPromptBuilder {
	sec := append([]PromptSection(nil), sections...)
	ctx := append([]PromptContext(nil), contexts...)
	sort.SliceStable(sec, func(i, j int) bool {
		if sec[i].Order != sec[j].Order {
			return sec[i].Order < sec[j].Order
		}
		return sec[i].ID < sec[j].ID
	})
	sort.SliceStable(ctx, func(i, j int) bool {
		if ctx[i].Order != ctx[j].Order {
			return ctx[i].Order < ctx[j].Order
		}
		return ctx[i].ID < ctx[j].ID
	})
	return &SystemPromptBuilder{sections: sec, contexts: ctx}
}

var reTemplateVar = regexp.MustCompile(`\{\{([a-zA-Z0-9_.-]+)\}\}`)

// Render builds the final system prompt by substituting {{variable}} placeholders and joining blocks.
func (b *SystemPromptBuilder) Render(vars map[string]string) string {
	var parts []string
	interpolate := func(tpl string) string {
		if len(vars) == 0 {
			return strings.TrimSpace(tpl)
		}
		out := reTemplateVar.ReplaceAllStringFunc(tpl, func(match string) string {
			sub := reTemplateVar.FindStringSubmatch(match)
			if len(sub) < 2 {
				return match
			}
			if v, ok := vars[sub[1]]; ok {
				return v
			}
			return ""
		})
		return strings.TrimSpace(out)
	}
	for _, s := range b.sections {
		if rendered := interpolate(s.Template); rendered != "" {
			parts = append(parts, rendered)
		}
	}
	for _, c := range b.contexts {
		if rendered := interpolate(c.Template); rendered != "" {
			parts = append(parts, rendered)
		}
	}
	return strings.Join(parts, "\n\n")
}

// ReconcileSystemPrompt mirrors SystemPromptProjection in runtime-context.ts:
// leaves the session untouched when identical (preserving prefix KV cache),
// appends when absent or in-history mode, or rewrites surface node 0 when changed.
func ReconcileSystemPrompt(sess *Session, rendered string, mode SystemPromptUpdateMode) (changed bool, seq int, err error) {
	rendered = strings.TrimSpace(rendered)
	if rendered == "" {
		return false, -1, nil
	}
	existingSeq, existingIdx, existingText, hasSys := sess.LatestSystemPrompt()
	if hasSys && existingText == rendered {
		return false, existingSeq, nil
	}
	msg := TextMessage(RoleSystem, rendered)
	payload := SurfaceMessageData{Message: msg}

	if !hasSys {
		ev, err := sess.Append(EventSystemMessage, AppendSurfaceOp(), nil, payload)
		if err != nil {
			return false, -1, err
		}
		return true, ev.Seq, nil
	}
	if mode == SystemUpdateInHistory {
		ev, err := sess.Append(EventSystemMessage, AppendSurfaceOp(), nil, payload)
		if err != nil {
			return false, -1, err
		}
		return true, ev.Seq, nil
	}
	// Replace existing system prompt node cleanly if it sits at node 0 or directly in surface.
	_ = existingIdx
	ev, err := sess.Append(
		EventSystemMessage,
		ReplaceSurfaceOp(existingSeq, existingSeq),
		[]int{existingSeq},
		payload,
	)
	if err != nil {
		return false, -1, err
	}
	return true, ev.Seq, nil
}

// ReconcileRuntimeContext mirrors RuntimeContextProjection in runtime-context.ts:
// only appends dynamic retrieved RAG / memory / skill-graph context when it changed
// from the latest active runtime-context message on the surface.
func ReconcileRuntimeContext(sess *Session, snapshot string) (appended bool, seq int, err error) {
	return reconcileContextKind(sess, snapshot, "")
}

// ReconcileUIContext appends lightweight UI-screen context independently of RuntimeContext
// so tab/question changes do not force re-appending full RAG/memory/skill-map snapshots,
// while preserving append-only KV prefix cache for prior turns.
func ReconcileUIContext(sess *Session, snapshot string) (appended bool, seq int, err error) {
	return reconcileContextKind(sess, snapshot, "ui")
}

func reconcileContextKind(sess *Session, snapshot, kind string) (appended bool, seq int, err error) {
	snapshot = strings.TrimSpace(snapshot)
	if snapshot == "" {
		return false, -1, nil
	}
	if prev, ok := sess.latestContextText(kind); ok && prev == snapshot {
		return false, -1, nil
	}
	msg := TextMessage(RoleUser, snapshot)
	ev, err := sess.Append(EventUserMessage, AppendSurfaceOp(), nil, SurfaceMessageData{
		Message:          msg,
		IsRuntimeContext: true,
		ContextKind:      kind,
	})
	if err != nil {
		return false, -1, err
	}
	return true, ev.Seq, nil
}
