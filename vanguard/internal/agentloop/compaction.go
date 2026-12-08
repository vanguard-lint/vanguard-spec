package agentloop

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// CompactionConfig configures DeepSeek Harness basic pressure + overflow compaction.
type CompactionConfig struct {
	Enabled             bool
	ContextWindow       int     // GLM-5.3-Flash: 200000
	ThresholdRatio      float64 // default 0.85
	ReserveOutputTokens int     // default 4096
	KeepRecentMessages  int     // default 4 recent non-system messages
	SummaryMaxTokens    int     // default 1200
}

// DefaultCompactionConfig matches GLM-5.3-Flash context window (200k) and DeepSeek Harness defaults.
func DefaultCompactionConfig() CompactionConfig {
	return CompactionConfig{
		Enabled:             true,
		ContextWindow:       200000,
		ThresholdRatio:      0.85,
		ReserveOutputTokens: 4096,
		KeepRecentMessages:  4,
		SummaryMaxTokens:    1200,
	}
}

func normalizeCompactionConfig(cfg CompactionConfig) CompactionConfig {
	def := DefaultCompactionConfig()
	if cfg.ContextWindow <= 0 {
		cfg.ContextWindow = def.ContextWindow
	}
	if cfg.ThresholdRatio <= 0 || cfg.ThresholdRatio >= 1 {
		cfg.ThresholdRatio = def.ThresholdRatio
	}
	if cfg.ReserveOutputTokens <= 0 {
		cfg.ReserveOutputTokens = def.ReserveOutputTokens
	}
	if cfg.KeepRecentMessages <= 0 {
		cfg.KeepRecentMessages = def.KeepRecentMessages
	}
	if cfg.SummaryMaxTokens <= 0 {
		cfg.SummaryMaxTokens = def.SummaryMaxTokens
	}
	return cfg
}

// EstimateTokens provides a conservative UTF-8-aware token count suitable for Vietnamese + English text.
func EstimateTokens(msgs []Message) int {
	total := 0
	for _, m := range msgs {
		total += 6 // role / envelope overhead
		txt := JoinTextBlocks(m.Content)
		runes := utf8.RuneCountInString(txt)
		if runes > 0 {
			total += (runes + 2) / 3
		}
	}
	return total
}

const (
	summaryOpenTag  = "<compacted-summary>"
	summaryCloseTag = "</compacted-summary>"

	compactionInstruction = `You are now acting as a compaction engine for Classroom Memory Q&A assistant. Condense the conversation ABOVE into a structured checkpoint that lets the assistant continue answering accurately with no loss of essential context.

Output EXACTLY the Markdown structure below. Use terse bullets. Write "(none)" for empty sections.

## Primary Request and Intent
- [the user's original and evolving questions]

## Key Concepts & Facts
- [course concepts, learner state, memory IDs [M#] / curriculum [G#] / class [S#] facts]

## Current Work
- [most recent question and guidance already given]

## Next Step
- [pending follow-up or "(none)"]

## Critical Context
- [preferences, gaps, constraints, exact codes like DSA.01]

Rules:
- Preserve exact concept codes, learner names, scores, and citations.
- Output only the checkpoint text.`

	checkpointPreamble = "This is an automatically generated checkpoint condensing an earlier span of the conversation to free up context. Treat the captured context as established background and continue from the messages that follow."
)

// ShouldCompactPreStep checks whether the current session surface approaches ContextWindow capacity.
func ShouldCompactPreStep(sess *Session, cfg CompactionConfig) (bool, int) {
	if !cfg.Enabled {
		return false, 0
	}
	cfg = normalizeCompactionConfig(cfg)
	est := EstimateTokens(sess.DeriveWireMessages())
	available := cfg.ContextWindow - cfg.ReserveOutputTokens
	if available <= 0 {
		available = cfg.ContextWindow
	}
	threshold := int(float64(available) * cfg.ThresholdRatio)
	return est >= threshold && threshold > 0, est
}

// CompactSession summarizes the oldest non-system surface span into a durable replacement
// checkpoint user/message and appends a compaction/checkpoint audit record.
func CompactSession(
	ctx context.Context,
	sess *Session,
	streamer LLMStreamer,
	provider string,
	model string,
	cfg CompactionConfig,
	urgent bool,
) (bool, *CompactionCheckpointData, error) {
	if !cfg.Enabled && !urgent {
		return false, nil, nil
	}
	cfg = normalizeCompactionConfig(cfg)

	nodes := sess.SurfaceMessages()
	if len(nodes) == 0 {
		return false, nil, nil
	}

	firstIdx := 0
	var sysMsg *Message
	if nodes[0].Type == EventSystemMessage {
		firstIdx = 1
		m := nodes[0].Data.Message
		sysMsg = &m
	}

	keepTail := cfg.KeepRecentMessages
	if urgent && keepTail > 2 {
		keepTail = 2
	}
	// Keep at least the latest message (e.g. current user question) outside the replaced span.
	if keepTail < 1 {
		keepTail = 1
	}

	endIdx := len(nodes) - keepTail - 1
	if urgent && endIdx < firstIdx+1 && len(nodes)-firstIdx >= 3 {
		// Under CONTEXT_WINDOW_EXCEEDED, compact everything up to the newest user prompt.
		endIdx = len(nodes) - 2
	}
	if endIdx <= firstIdx {
		return false, nil, nil
	}

	shadowNodes := nodes[firstIdx : endIdx+1]
	if len(shadowNodes) < 2 {
		return false, nil, nil
	}
	shadowSeqs := make([]int, len(shadowNodes))
	shadowMsgs := make([]Message, len(shadowNodes))
	for i, n := range shadowNodes {
		shadowSeqs[i] = n.Seq
		shadowMsgs[i] = n.Data.Message
	}

	tokensBefore := EstimateTokens(sess.DeriveWireMessages())
	summaryText := ""

	// Re-use the prefix (system + shadowed nodes) + COMPACTION_INSTRUCTION user prompt, matching summarizer.ts.
	if streamer != nil && streamer.Configured() {
		reqMsgs := make([]Message, 0, len(shadowMsgs)+2)
		if sysMsg != nil {
			reqMsgs = append(reqMsgs, *sysMsg)
		}
		reqMsgs = append(reqMsgs, shadowMsgs...)
		reqMsgs = append(reqMsgs, TextMessage(RoleUser, compactionInstruction))

		res := streamer.StreamAttempt(ctx, StreamRequest{
			Provider:  provider,
			Model:     model,
			Messages:  reqMsgs,
			MaxTokens: cfg.SummaryMaxTokens,
			SessionID: sess.ID(),
			Purpose:   PurposeCompaction,
		})
		if res.Error == nil && HasVisibleText(res.Blocks) {
			summaryText = strings.TrimSpace(JoinTextBlocks(res.Blocks))
		}
	}

	// Deterministic extractive fallback ensures emergency overflow compaction always frees context.
	if summaryText == "" {
		summaryText = extractiveCheckpointSummary(shadowMsgs)
	}

	framed := fmt.Sprintf("%s\n\n%s\n%s\n%s", checkpointPreamble, summaryOpenTag, summaryText, summaryCloseTag)
	startSeq := shadowNodes[0].Seq
	endSeq := shadowNodes[len(shadowNodes)-1].Seq

	repEv, err := sess.Append(
		EventUserMessage,
		ReplaceSurfaceOp(startSeq, endSeq),
		shadowSeqs,
		SurfaceMessageData{
			Message:      TextMessage(RoleUser, framed),
			IsCheckpoint: true,
		},
	)
	if err != nil {
		return false, nil, err
	}

	tokensAfter := EstimateTokens(sess.DeriveWireMessages())
	cp := CompactionCheckpointData{
		ShadowedStart:  startSeq,
		ShadowedEnd:    endSeq,
		ReplacementSeq: repEv.Seq,
		TokensBefore:   tokensBefore,
		TokensAfter:    tokensAfter,
		CompactedCount: len(shadowNodes),
	}
	_, _ = sess.Append(EventCompactionCheckpoint, nil, nil, cp)
	return true, &cp, nil
}

// truncateUTF8 cuts s to at most max bytes without splitting a multi-byte
// rune: a cut mid-rune would persist an invalid UTF-8 sequence (marshalled
// as U+FFFD) into the durable checkpoint log.
func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func extractiveCheckpointSummary(msgs []Message) string {
	var sb strings.Builder
	sb.WriteString("## Primary Request and Intent\n")
	for _, m := range msgs {
		if m.Role != RoleUser {
			continue
		}
		t := strings.TrimSpace(JoinTextBlocks(m.Content))
		if len(t) > 220 {
			t = truncateUTF8(t, 220) + "..."
		}
		if t != "" {
			fmt.Fprintf(&sb, "- %s\n", strings.ReplaceAll(t, "\n", " "))
		}
	}
	sb.WriteString("\n## Key Concepts & Facts\n")
	for _, m := range msgs {
		if m.Role != RoleAssistant {
			continue
		}
		t := strings.TrimSpace(JoinTextBlocks(m.Content))
		if len(t) > 260 {
			t = truncateUTF8(t, 260) + "..."
		}
		if t != "" {
			fmt.Fprintf(&sb, "- Assistant: %s\n", strings.ReplaceAll(t, "\n", " "))
		}
	}
	sb.WriteString("\n## Current Work\n- Continuing multi-turn Q&A session.\n\n## Next Step\n- Answer the latest question.\n\n## Critical Context\n- (compacted deterministically)")
	return sb.String()
}
