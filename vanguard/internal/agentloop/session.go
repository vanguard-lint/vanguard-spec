package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"
)

// SessionEventType enumerates all append-only log event kinds (zero tool events).
type SessionEventType string

const (
	EventTurnStart            SessionEventType = "turn/start"
	EventTurnEnd              SessionEventType = "turn/end"
	EventStepStart            SessionEventType = "step/start"
	EventStepEnd              SessionEventType = "step/end"
	EventRequestHeader        SessionEventType = "request/header"
	EventSystemMessage        SessionEventType = "system/message"
	EventUserMessage          SessionEventType = "user/message"
	EventAssistantAttempt     SessionEventType = "assistant/attempt"
	EventAssistantMessage     SessionEventType = "assistant/message"
	EventLLMRetry             SessionEventType = "llm/retry"
	EventLLMRetryStarted      SessionEventType = "llm/retry-started"
	EventCompactionCheckpoint SessionEventType = "compaction/checkpoint"
	EventToolCall             SessionEventType = "tool/call"
	EventToolResult           SessionEventType = "tool/result"
)

// SurfaceOp describes whether a message-producing event appends or shadows a prior span.
type SurfaceOp struct {
	Op       string `json:"op"` // "append" or "replace"
	StartSeq int    `json:"startSeq,omitempty"`
	EndSeq   int    `json:"endSeq,omitempty"`
}

func AppendSurfaceOp() *SurfaceOp {
	return &SurfaceOp{Op: "append"}
}

func ReplaceSurfaceOp(startSeq, endSeq int) *SurfaceOp {
	return &SurfaceOp{Op: "replace", StartSeq: startSeq, EndSeq: endSeq}
}

func isSurfaceEligibleType(t SessionEventType) bool {
	switch t {
	case EventSystemMessage, EventUserMessage, EventAssistantMessage:
		return true
	default:
		return false
	}
}

// SessionHeader holds immutable storage metadata outside the event log.
type SessionHeader struct {
	Version       int               `json:"version"`
	ID            string            `json:"id"`
	CreatedAtMs   int64             `json:"createdAt"`
	ParentSession string            `json:"parentSession,omitempty"`
	IsSeeded      bool              `json:"isSeeded"`
	AgentPreset   string            `json:"agentPreset,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// SessionEvent is one immutable record in the append-only conversation log.
type SessionEvent struct {
	Seq             int              `json:"seq"`
	Type            SessionEventType `json:"type"`
	TimestampMs     int64            `json:"ts"`
	SurfaceOp       *SurfaceOp       `json:"surfaceOp,omitempty"`
	SourceEventSeqs []int            `json:"sourceEventSeqs,omitempty"`
	Data            json.RawMessage  `json:"data"`
}

// TurnEndReason captures why a turn finished.
type TurnEndReason struct {
	Kind   string      `json:"kind"` // completed, aborted, error, max-tokens, interrupted, blocked
	Reason CancelCause `json:"reason,omitempty"`
	Error  *LlmFailure `json:"error,omitempty"`
}

type TurnStartData struct {
	Turn int `json:"turn"`
}

type TurnEndData struct {
	Turn   int           `json:"turn"`
	Reason TurnEndReason `json:"reason"`
}

type StepStartData struct {
	Turn             int  `json:"turn"`
	Step             int  `json:"step"`
	RequestHeaderSeq *int `json:"requestHeaderSeq,omitempty"`
}

type StepEndData struct {
	Turn    int         `json:"turn"`
	Step    int         `json:"step"`
	Outcome string      `json:"outcome"` // completed, max-tokens, aborted, error
	Usage   *TokenUsage `json:"usage,omitempty"`
}

type RequestHeaderData struct {
	Reason          string `json:"reason"` // initial, resume, change, series
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	MaxTokens       int    `json:"maxTokens"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}

type SurfaceMessageData struct {
	Message          Message          `json:"message"`
	IsRuntimeContext bool             `json:"isRuntimeContext,omitempty"`
	ContextKind      string           `json:"contextKind,omitempty"`
	IsCheckpoint     bool             `json:"isCheckpoint,omitempty"`
	FinishReason     FinishReasonKind `json:"finishReason,omitempty"`
	Usage            *TokenUsage      `json:"usage,omitempty"`
}

type AssistantAttemptData struct {
	Step         int              `json:"step"`
	Attempt      int              `json:"attempt"`
	Blocks       []ContentBlock   `json:"blocks,omitempty"`
	FinishReason FinishReasonKind `json:"finishReason"`
	Usage        *TokenUsage      `json:"usage,omitempty"`
	Error        *LlmFailure      `json:"error,omitempty"`
	DurationMs   int64            `json:"durationMs"`
}

type LLMRetryData struct {
	Step         int    `json:"step"`
	Attempt      int    `json:"attempt"`
	Code         string `json:"code"`
	Message      string `json:"message"`
	DelayMs      int64  `json:"delayMs"`
	RetryAfterMs int64  `json:"retryAfterMs,omitempty"`
}

type LLMRetryStartedData struct {
	Step     int   `json:"step"`
	Attempt  int   `json:"attempt"`
	WaitedMs int64 `json:"waitedMs"`
}

type CompactionCheckpointData struct {
	ShadowedStart  int `json:"shadowedStart"`
	ShadowedEnd    int `json:"shadowedEnd"`
	ReplacementSeq int `json:"replacementSeq"`
	TokensBefore   int `json:"tokensBefore"`
	TokensAfter    int `json:"tokensAfter"`
	CompactedCount int `json:"compactedCount"`
}

// ToolCallData / ToolResultData are the durable, workflow-consumable trace records
// stored in the session log (one pair per executed tool call).
type ToolCallData struct {
	Turn      int    `json:"turn"`
	Step      int    `json:"step"`
	CallID    string `json:"callId"`
	Name      string `json:"name"`
	Arguments string `json:"arguments,omitempty"`
}

type ToolResultData struct {
	Turn       int    `json:"turn"`
	Step       int    `json:"step"`
	CallID     string `json:"callId"`
	Name       string `json:"name"`
	Content    string `json:"content,omitempty"`
	IsError    bool   `json:"isError,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// Surface is the active ordered projection of message-producing event seqs.
type Surface struct {
	Nodes             []int
	ReplaceGeneration int
	ContentGeneration int
}

// FoldSurface replays a contiguous event log into the model-visible Surface view,
// enforcing DeepSeek Harness surface replacement & attribution invariants.
func FoldSurface(events []SessionEvent) (*Surface, error) {
	surf := &Surface{}
	for i, ev := range events {
		if ev.Seq != i {
			return nil, fmt.Errorf("session event seq %d is not contiguous; expected %d", ev.Seq, i)
		}
		if err := applySurfaceStep(surf, events, ev); err != nil {
			return nil, err
		}
	}
	return surf, nil
}

func applySurfaceStep(surf *Surface, prior []SessionEvent, ev SessionEvent) error {
	eligible := isSurfaceEligibleType(ev.Type)
	if !eligible {
		if ev.SurfaceOp != nil {
			return fmt.Errorf("session event %q is not surface-eligible and cannot carry surfaceOp", ev.Type)
		}
		if len(ev.SourceEventSeqs) > 0 {
			return fmt.Errorf("session event %q is not surface-eligible and cannot carry sourceEventSeqs", ev.Type)
		}
		return nil
	}
	if ev.SurfaceOp == nil {
		return fmt.Errorf("session event %q is surface-eligible and requires a surfaceOp", ev.Type)
	}
	switch ev.SurfaceOp.Op {
	case "append":
		surf.Nodes = append(surf.Nodes, ev.Seq)
		surf.ContentGeneration++
		return nil
	case "replace":
		startSeq, endSeq := ev.SurfaceOp.StartSeq, ev.SurfaceOp.EndSeq
		if startSeq < 0 || endSeq < startSeq {
			return fmt.Errorf("surface replace invalid range [%d..%d]", startSeq, endSeq)
		}
		startIdx := slices.Index(surf.Nodes, startSeq)
		endIdx := slices.Index(surf.Nodes, endSeq)
		if startIdx < 0 || endIdx < 0 || endIdx < startIdx {
			return fmt.Errorf("surface replace range [%d..%d] not active on surface", startSeq, endSeq)
		}
		shadowed := surf.Nodes[startIdx : endIdx+1]
		// System head invariant from surface.ts: node 0 system/message can only be replaced by system/message over {0}.
		if startIdx == 0 && len(prior) > surf.Nodes[0] && prior[surf.Nodes[0]].Type == EventSystemMessage {
			if ev.Type != EventSystemMessage || len(shadowed) != 1 {
				return fmt.Errorf("surface replace: node 0 holds system prompt and may only be rewritten by system/message over itself")
			}
		}
		// Require sourceEventSeqs to reference earlier events and include every shadowed node.
		if ev.Type == EventAssistantMessage && len(ev.SourceEventSeqs) > 0 {
			return fmt.Errorf("assistant/message cannot carry sourceEventSeqs")
		}
		srcSet := make(map[int]bool, len(ev.SourceEventSeqs))
		for _, s := range ev.SourceEventSeqs {
			if s < 0 || s >= ev.Seq {
				return fmt.Errorf("sourceEventSeqs must reference earlier events (< %d), got %d", ev.Seq, s)
			}
			srcSet[s] = true
		}
		for _, sh := range shadowed {
			if !srcSet[sh] {
				return fmt.Errorf("surface replace: sourceEventSeqs missing shadowed node %d", sh)
			}
		}

		updated := make([]int, 0, len(surf.Nodes)-len(shadowed)+1)
		updated = append(updated, surf.Nodes[:startIdx]...)
		updated = append(updated, ev.Seq)
		updated = append(updated, surf.Nodes[endIdx+1:]...)
		surf.Nodes = updated
		surf.ReplaceGeneration++
		surf.ContentGeneration++
		return nil
	default:
		return fmt.Errorf("unknown surfaceOp %q on event %q", ev.SurfaceOp.Op, ev.Type)
	}
}

// Session manages the append-only event log and derived model-visible surface.
type Session struct {
	mu      sync.RWMutex
	header  SessionHeader
	events  []SessionEvent
	surface *Surface
}

// NewSession constructs a Session, closing any crash-orphaned open turn in seeded logs.
func NewSession(header SessionHeader, seed []SessionEvent) (*Session, error) {
	if header.Version == 0 {
		header.Version = 4
	}
	if header.CreatedAtMs == 0 {
		header.CreatedAtMs = time.Now().UnixMilli()
	}
	copied := make([]SessionEvent, len(seed))
	copy(copied, seed)
	surf, err := FoldSurface(copied)
	if err != nil {
		return nil, err
	}
	s := &Session{
		header:  header,
		events:  copied,
		surface: surf,
	}
	return s, nil
}

func (s *Session) ID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.header.ID
}

func (s *Session) Header() SessionHeader {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.header
}

func (s *Session) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.events)
}

func (s *Session) Events() []SessionEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SessionEvent, len(s.events))
	copy(out, s.events)
	return out
}

// EventsFrom returns events starting at index start (used for incremental persistence).
func (s *Session) EventsFrom(start int) []SessionEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if start >= len(s.events) {
		return nil
	}
	out := make([]SessionEvent, len(s.events)-start)
	copy(out, s.events[start:])
	return out
}

func (s *Session) SurfaceSnapshot() Surface {
	s.mu.RLock()
	defer s.mu.RUnlock()
	nodes := make([]int, len(s.surface.Nodes))
	copy(nodes, s.surface.Nodes)
	return Surface{
		Nodes:             nodes,
		ReplaceGeneration: s.surface.ReplaceGeneration,
		ContentGeneration: s.surface.ContentGeneration,
	}
}

// Append appends one validated event to the log and advances the live surface atomically.
func (s *Session) Append(eventType SessionEventType, op *SurfaceOp, sourceSeqs []int, payload any) (SessionEvent, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return SessionEvent{}, fmt.Errorf("marshal %s event payload: %w", eventType, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLocked(eventType, op, sourceSeqs, raw)
}

// appendLocked commits one event; s.mu must be held. Append is the public
// entry — CloseInterruptedTurn scans and appends atomically under one lock,
// so the open-turn check cannot race a concurrent closer into duplicates.
func (s *Session) appendLocked(eventType SessionEventType, op *SurfaceOp, sourceSeqs []int, raw []byte) (SessionEvent, error) {
	ev := SessionEvent{
		Seq:             len(s.events),
		Type:            eventType,
		TimestampMs:     time.Now().UnixMilli(),
		SurfaceOp:       op,
		SourceEventSeqs: slices.Clone(sourceSeqs),
		Data:            raw,
	}
	// Validate transition on a copy of surface nodes before committing.
	surfCopy := Surface{
		Nodes:             slices.Clone(s.surface.Nodes),
		ReplaceGeneration: s.surface.ReplaceGeneration,
		ContentGeneration: s.surface.ContentGeneration,
	}
	if err := applySurfaceStep(&surfCopy, s.events, ev); err != nil {
		return SessionEvent{}, err
	}
	s.events = append(s.events, ev)
	s.surface = &surfCopy
	return ev, nil
}

// SurfaceMessageNode links a surface seq to its decoded payload.
type SurfaceMessageNode struct {
	Seq  int
	Type SessionEventType
	Data SurfaceMessageData
}

// SurfaceMessages returns the active ordered surface message payloads.
func (s *Session) SurfaceMessages() []SurfaceMessageNode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SurfaceMessageNode, 0, len(s.surface.Nodes))
	for _, seq := range s.surface.Nodes {
		if seq < 0 || seq >= len(s.events) {
			continue
		}
		ev := s.events[seq]
		var msgData SurfaceMessageData
		if err := json.Unmarshal(ev.Data, &msgData); err != nil {
			continue
		}
		out = append(out, SurfaceMessageNode{
			Seq:  seq,
			Type: ev.Type,
			Data: msgData,
		})
	}
	return out
}

// DeriveMessages converts active surface nodes to model-visible Messages
// (dropping empty assistant/system messages, matching deriveEventMessage in surface.ts).
func (s *Session) DeriveMessages() []Message {
	nodes := s.SurfaceMessages()
	out := make([]Message, 0, len(nodes))
	for _, n := range nodes {
		if (n.Type == EventSystemMessage || n.Type == EventAssistantMessage) && len(n.Data.Message.Content) == 0 {
			continue
		}
		out = append(out, n.Data.Message)
	}
	return out
}

// DeriveWireMessages strips thinking blocks for outgoing OpenAI Chat Completions calls
// so prior reasoning text does not inflate or confuse the next turn's prompt.
// Assistant tool-call blocks are reconstructed into wire tool_calls and each is
// followed by its role=tool result message resolved from the event log
// (mirroring deriveMessages in dsh surface.ts: tool results ride the request).
func (s *Session) DeriveWireMessages() []Message {
	msgs := s.DeriveMessages()
	s.mu.RLock()
	events := s.events
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		var textBlocks []ContentBlock
		var toolBlocks []ContentBlock
		for _, b := range m.Content {
			switch b.Type {
			case BlockText:
				if b.Text != "" {
					textBlocks = append(textBlocks, b)
				}
			case BlockToolCall:
				toolBlocks = append(toolBlocks, b)
			}
		}
		if len(toolBlocks) > 0 && m.Role == RoleAssistant {
			// Assistant turn that issued tool calls: keep text (if any) + tool_calls.
			content := textBlocks
			if content == nil {
				content = []ContentBlock{}
			}
			out = append(out, Message{Role: RoleAssistant, Content: append(content, toolBlocks...)})
			// Resolve each call's result from the event log, in call order.
			for _, tb := range toolBlocks {
				out = append(out, s.toolResultMessage(events, tb.ToolCallID))
			}
			continue
		}
		if len(textBlocks) == 0 && (m.Role == RoleAssistant || m.Role == RoleSystem) {
			continue
		}
		out = append(out, Message{Role: m.Role, Content: textBlocks})
	}
	s.mu.RUnlock()
	return out
}

// toolResultMessage scans the event log for the tool/result of one call and renders
// it as a role=tool message; a missing result degrades to an explicit placeholder
// instead of silently truncating the conversation (fail-closed).
func (s *Session) toolResultMessage(events []SessionEvent, callID string) Message {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type != EventToolResult {
			continue
		}
		var d ToolResultData
		if json.Unmarshal(events[i].Data, &d) != nil || d.CallID != callID {
			continue
		}
		content := d.Content
		if content == "" {
			content = "(empty tool result)"
		}
		return Message{
			Role:       RoleTool,
			Content:    []ContentBlock{{Type: BlockText, Text: content}},
			ToolCallID: callID,
		}
	}
	return Message{
		Role:       RoleTool,
		Content:    []ContentBlock{{Type: BlockText, Text: "(tool result not recorded)"}},
		ToolCallID: callID,
	}
}

// LatestSystemPrompt returns the latest active system prompt text on the surface.
func (s *Session) LatestSystemPrompt() (seq int, idx int, text string, ok bool) {
	nodes := s.SurfaceMessages()
	for i := len(nodes) - 1; i >= 0; i-- {
		if nodes[i].Type == EventSystemMessage {
			return nodes[i].Seq, i, JoinTextBlocks(nodes[i].Data.Message.Content), true
		}
	}
	return -1, -1, "", false
}

// LatestRuntimeContextText returns the most recent unshadowed runtime-context snapshot.
func (s *Session) LatestRuntimeContextText() (string, bool) {
	return s.latestContextText("")
}

// LatestUIContextText returns the most recent unshadowed UI-screen context snapshot.
func (s *Session) LatestUIContextText() (string, bool) {
	return s.latestContextText("ui")
}

func (s *Session) latestContextText(kind string) (string, bool) {
	nodes := s.SurfaceMessages()
	for i := len(nodes) - 1; i >= 0; i-- {
		if nodes[i].Type == EventUserMessage && nodes[i].Data.IsRuntimeContext && nodes[i].Data.ContextKind == kind {
			return JoinTextBlocks(nodes[i].Data.Message.Content), true
		}
	}
	return "", false
}

// LatestRequestHeader returns the most recent request/header seq and payload if present.
func (s *Session) LatestRequestHeader() (int, *RequestHeaderData) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := len(s.events) - 1; i >= 0; i-- {
		if s.events[i].Type == EventRequestHeader {
			var hdr RequestHeaderData
			if err := json.Unmarshal(s.events[i].Data, &hdr); err == nil {
				return s.events[i].Seq, &hdr
			}
		}
	}
	return -1, nil
}

// NextTurnNumber computes max(turn)+1 across logged turns.
func (s *Session) NextTurnNumber() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	maxTurn := 0
	for _, ev := range s.events {
		if ev.Type == EventTurnStart {
			var d TurnStartData
			if json.Unmarshal(ev.Data, &d) == nil && d.Turn > maxTurn {
				maxTurn = d.Turn
			}
		}
	}
	return maxTurn + 1
}

// CloseInterruptedTurn appends a turn/end("interrupted") closer if the last turn never closed
// (matching DeepSeek Harness crash-orphan recovery during session resume).
// The scan and the append share one write lock: a check-then-act split let
// two concurrent callers both see an open turn and both write a closer —
// or mislabel a turn that ended properly in between.
func (s *Session) CloseInterruptedTurn() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lastTurn := 0
	open := false
	for _, ev := range s.events {
		switch ev.Type {
		case EventTurnStart:
			var d TurnStartData
			if json.Unmarshal(ev.Data, &d) == nil {
				lastTurn = d.Turn
				open = true
			}
		case EventTurnEnd:
			var d TurnEndData
			if json.Unmarshal(ev.Data, &d) == nil && d.Turn == lastTurn {
				open = false
			}
		}
	}
	if !open {
		return false, nil
	}
	raw, err := json.Marshal(TurnEndData{
		Turn:   lastTurn,
		Reason: TurnEndReason{Kind: "interrupted"},
	})
	if err != nil {
		return false, fmt.Errorf("marshal %s event payload: %w", EventTurnEnd, err)
	}
	if _, err := s.appendLocked(EventTurnEnd, nil, nil, raw); err != nil {
		return false, err
	}
	return true, nil
}

// SessionStore persists and loads durable agent sessions.
type SessionStore interface {
	Load(ctx context.Context, sessionID string) (*Session, error)
	SaveEvents(ctx context.Context, header SessionHeader, events []SessionEvent) error
	Delete(ctx context.Context, sessionID string) error
}

// TranscriptTurn is one human-visible user/assistant turn reconstructed from append-origin
// events (excluding internal runtime-context injections and compaction checkpoints, per surface.ts).
type TranscriptTurn struct {
	Turn        int         `json:"turn"`
	Question    string      `json:"question"`
	Answer      string      `json:"answer"`
	Thinking    string      `json:"thinking,omitempty"`
	TimestampMs int64       `json:"timestampMs"`
	Usage       *TokenUsage `json:"usage,omitempty"`
	Compacted   bool        `json:"compacted,omitempty"`
}

// Transcript extracts the append-origin user/assistant conversation turns for the UI.
func (s *Session) Transcript() []TranscriptTurn {
	s.mu.RLock()
	events := slices.Clone(s.events)
	s.mu.RUnlock()

	var turns []TranscriptTurn
	var current *TranscriptTurn
	activeTurn := 0

	flush := func() {
		if current != nil && (current.Question != "" || current.Answer != "") {
			turns = append(turns, *current)
		}
		current = nil
	}

	for _, ev := range events {
		switch ev.Type {
		case EventTurnStart:
			var d TurnStartData
			if json.Unmarshal(ev.Data, &d) == nil {
				activeTurn = d.Turn
			}
		case EventUserMessage:
			if ev.SurfaceOp == nil || ev.SurfaceOp.Op != "append" {
				continue
			}
			var d SurfaceMessageData
			if json.Unmarshal(ev.Data, &d) != nil || d.IsRuntimeContext || d.IsCheckpoint {
				continue
			}
			txt := JoinTextBlocks(d.Message.Content)
			if txt == "" {
				continue
			}
			if current == nil || current.Answer != "" {
				flush()
				current = &TranscriptTurn{
					Turn:        activeTurn,
					Question:    txt,
					TimestampMs: ev.TimestampMs,
				}
			} else {
				current.Question += "\n" + txt
			}
		case EventCompactionCheckpoint:
			if current != nil {
				current.Compacted = true
			}
		case EventAssistantMessage:
			if ev.SurfaceOp == nil || ev.SurfaceOp.Op != "append" {
				continue
			}
			var d SurfaceMessageData
			if json.Unmarshal(ev.Data, &d) != nil {
				continue
			}
			if current == nil {
				current = &TranscriptTurn{Turn: activeTurn, TimestampMs: ev.TimestampMs}
			}
			if txt := JoinTextBlocks(d.Message.Content); txt != "" {
				if current.Answer != "" {
					current.Answer += "\n\n" + txt
				} else {
					current.Answer = txt
				}
			}
			if th := JoinThinkingBlocks(d.Message.Content); th != "" {
				if current.Thinking != "" {
					current.Thinking += "\n" + th
				} else {
					current.Thinking = th
				}
			}
			if d.Usage != nil {
				u := *d.Usage
				current.Usage = &u
			}
			current.TimestampMs = ev.TimestampMs
		case EventTurnEnd:
			flush()
		}
	}
	flush()
	return turns
}

// MemorySessionStore provides an in-memory SessionStore (ideal for tests and PG-less runs).
type MemorySessionStore struct {
	mu       sync.RWMutex
	headers  map[string]SessionHeader
	sessions map[string][]SessionEvent
}

func NewMemorySessionStore() *MemorySessionStore {
	return &MemorySessionStore{
		headers:  make(map[string]SessionHeader),
		sessions: make(map[string][]SessionEvent),
	}
}

func (m *MemorySessionStore) Load(_ context.Context, sessionID string) (*Session, error) {
	m.mu.RLock()
	hdr, ok := m.headers[sessionID]
	evs := slices.Clone(m.sessions[sessionID])
	m.mu.RUnlock()
	if !ok {
		return nil, nil
	}
	return NewSession(hdr, evs)
}

// SaveEvents appends a contiguous batch of new events, following the
// deepseek-harness persistence contract (its assertContiguous gate): the
// writer owns the authoritative chain and storage never merges, dedupes, or
// drops by seq. A batch that does not continue the stored log contiguously
// is rejected as a whole — nothing is stored and nothing is silently
// skipped — and the header materializes only together with the first events,
// so an all-events-dropped save can never leave an empty shell session
// behind (bug sweep F15).
func (m *MemorySessionStore) SaveEvents(_ context.Context, header SessionHeader, newEvents []SessionEvent) error {
	if len(newEvents) == 0 {
		// DSH lazy materialization: a session that never appended an event
		// never existed. No header-only artifact is written here.
		return nil
	}
	if header.ID == "" {
		return fmt.Errorf("save events: header id is empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	existing := m.sessions[header.ID]
	for i, ev := range newEvents {
		if want := len(existing) + i; ev.Seq != want {
			return fmt.Errorf(
				"save events for session %q: append seq mismatch: expected %d at index %d, got %d",
				header.ID, want, i, ev.Seq,
			)
		}
	}
	if _, exists := m.headers[header.ID]; !exists {
		m.headers[header.ID] = header
	}
	m.sessions[header.ID] = append(existing, newEvents...)
	return nil
}

func (m *MemorySessionStore) Delete(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.headers, sessionID)
	delete(m.sessions, sessionID)
	return nil
}
