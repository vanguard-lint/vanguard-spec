package agentloop

import "sync"

// LoopEventKind names live streaming/lifecycle events emitted during a Turn.
type LoopEventKind string

const (
	LoopEventTurnStart     LoopEventKind = "turn_start"
	LoopEventStepStart     LoopEventKind = "step_start"
	LoopEventThinkingDelta LoopEventKind = "thinking_delta"
	LoopEventTextDelta     LoopEventKind = "text_delta"
	LoopEventRetry         LoopEventKind = "retry"
	LoopEventStepReset     LoopEventKind = "step_reset"
	LoopEventCompaction    LoopEventKind = "compaction"
	LoopEventStepEnd       LoopEventKind = "step_end"
	LoopEventToolStart     LoopEventKind = "tool_start"
	LoopEventToolEnd       LoopEventKind = "tool_end"
)

// LoopEvent delivers incremental token deltas and loop status updates to callers.
type LoopEvent struct {
	Kind           LoopEventKind    `json:"kind"`
	SessionID      string           `json:"sessionId,omitempty"`
	Turn           int              `json:"turn,omitempty"`
	Step           int              `json:"step,omitempty"`
	Attempt        int              `json:"attempt,omitempty"`
	Delta          string           `json:"delta,omitempty"`
	Code           string           `json:"code,omitempty"`
	Message        string           `json:"message,omitempty"`
	DelayMs        int64            `json:"delayMs,omitempty"`
	CompactedCount int              `json:"compactedCount,omitempty"`
	FinishReason   FinishReasonKind `json:"finishReason,omitempty"`
	// Tool progress (LoopEventToolStart / LoopEventToolEnd).
	ToolName   string `json:"toolName,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	ToolArgs   string `json:"toolArgs,omitempty"`
}

// TurnInput supplies a user prompt plus optional system/runtime context for one loop turn.
type TurnInput struct {
	SessionID      string
	Prompt         string
	RuntimeContext string
	UIContext      string
	SystemPrompt   string
	SystemSections []PromptSection
	SystemContexts []PromptContext
	PromptVars     map[string]string
	MaxTokens      int
	// Thinking is the per-turn reasoning level: "off", "low", "medium" or "high".
	// Empty keeps the agent's configured default.
	Thinking         string
	OnEvent          func(LoopEvent)
	TurnStoppingHook func(step int, res StreamAttemptResult) (continueTurn bool, steeringPrompt string)
}

// ReactLoopInbox mirrors packages/core/agent-loop/src/inbox.ts:
// durable next-turn (idle handoff) and next-step (intra-turn steering) queues.
type ReactLoopInbox struct {
	mu       sync.Mutex
	nextTurn []TurnInput
	nextStep []TurnInput
}

func NewReactLoopInbox() *ReactLoopInbox {
	return &ReactLoopInbox{}
}

// EnqueueTurn queues an input to run as the next turn when the driver reaches idle.
func (q *ReactLoopInbox) EnqueueTurn(in TurnInput) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.nextTurn = append(q.nextTurn, in)
}

// EnqueueNextStep queues steering/follow-up input injected before the next step of the active turn.
func (q *ReactLoopInbox) EnqueueNextStep(in TurnInput) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.nextStep = append(q.nextStep, in)
}

// ClaimTurn pops the oldest queued next-turn entry.
func (q *ReactLoopInbox) ClaimTurn() (TurnInput, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.nextTurn) == 0 {
		return TurnInput{}, false
	}
	first := q.nextTurn[0]
	q.nextTurn = q.nextTurn[1:]
	return first, true
}

// ClaimNextStep claims all pending next-step entries atomically.
func (q *ReactLoopInbox) ClaimNextStep() []TurnInput {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.nextStep) == 0 {
		return nil
	}
	out := q.nextStep
	q.nextStep = nil
	return out
}

// HasPendingTurn reports whether queued turns await execution.
func (q *ReactLoopInbox) HasPendingTurn() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.nextTurn) > 0
}
