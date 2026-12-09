package agentloop

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// AgentPhase reflects the ReactLoopAgent driver state machine from agent.ts.
type AgentPhase string

const (
	PhaseIdle        AgentPhase = "idle"
	PhaseRunning     AgentPhase = "running"
	PhaseMaintenance AgentPhase = "maintenance"
)

// AgentConfig configures one ReactLoopAgent instance.
// Tools nil = legacy no-tools mode (byte-identical behavior); non-nil = tool-using ReAct loop.
type AgentConfig struct {
	Provider         string
	Model            string
	MaxTokens        int
	MaxSteps         int
	SystemUpdateMode SystemPromptUpdateMode
	ReasoningEffort  string
	Retry            RetryPolicyConfig
	Compaction       CompactionConfig
	// Tools enables tool declaration + execution when non-nil.
	Tools *ToolRegistry
	// ToolTimeout bounds one tool Execute call (default 30s).
	ToolTimeout time.Duration
	// MaxToolSteps caps tool rounds per turn (default 6). After the cap the next
	// request omits tool declarations so the model must answer without tools.
	MaxToolSteps int
	// ToolTracer receives one ToolTraceRecord per executed tool call (workflow hook).
	ToolTracer ToolTracer
}

// DefaultAgentConfig sets sensible defaults tuned for GLM-5.3-Flash reasoning + Q&A.
func DefaultAgentConfig() AgentConfig {
	return AgentConfig{
		Provider:         "openai-compat",
		Model:            "netmind/zai-org/GLM-5.3-Flash",
		MaxSteps:         8,
		SystemUpdateMode: SystemUpdateHead,
		Retry:            DefaultRetryPolicy(),
		Compaction:       DefaultCompactionConfig(),
	}
}

// StepTrace provides lightweight observability over one step in a completed turn.
type StepTrace struct {
	Step         int              `json:"step"`
	Attempts     int              `json:"attempts"`
	Retries      int              `json:"retries"`
	Compacted    bool             `json:"compacted,omitempty"`
	FinishReason FinishReasonKind `json:"finishReason"`
	DurationMs   int64            `json:"durationMs"`
}

// TurnResult returns the settled outcome and trace metrics of a run turn.
type TurnResult struct {
	SessionID    string           `json:"sessionId"`
	Turn         int              `json:"turn"`
	Steps        int              `json:"steps"`
	Retries      int              `json:"retries"`
	Compacted    bool             `json:"compacted"`
	Answer       string           `json:"answer"`
	Thinking     string           `json:"thinking,omitempty"`
	FinishReason FinishReasonKind `json:"finishReason"`
	Provider     string           `json:"provider"`
	Model        string           `json:"model"`
	Usage        TokenUsage       `json:"usage"`
	DurationMs   int64            `json:"durationMs"`
	EventsCount  int              `json:"eventsCount"`
	Traces       []StepTrace      `json:"traces,omitempty"`
	// ToolCalls is the per-call tool trace of this turn (workflow-consumable).
	ToolCalls []ToolTraceRecord `json:"toolCalls,omitempty"`
}

// TurnSummary omits duplicate Answer text when embedded inside Q&A HTTP JSON responses.
type TurnSummary struct {
	SessionID    string           `json:"sessionId"`
	Turn         int              `json:"turn"`
	Steps        int              `json:"steps"`
	Retries      int              `json:"retries"`
	Compacted    bool             `json:"compacted"`
	FinishReason FinishReasonKind `json:"finishReason"`
	Provider     string           `json:"provider"`
	Model        string           `json:"model"`
	Usage        TokenUsage       `json:"usage"`
	DurationMs   int64            `json:"durationMs"`
	EventsCount  int              `json:"eventsCount"`
	Traces       []StepTrace      `json:"traces,omitempty"`
	NoTools      bool             `json:"noTools"`
}

// Summary returns lightweight execution telemetry without duplicating the full answer text.
func (r *TurnResult) Summary() *TurnSummary {
	if r == nil {
		return nil
	}
	return &TurnSummary{
		SessionID:    r.SessionID,
		Turn:         r.Turn,
		Steps:        r.Steps,
		Retries:      r.Retries,
		Compacted:    r.Compacted,
		FinishReason: r.FinishReason,
		Provider:     r.Provider,
		Model:        r.Model,
		Usage:        r.Usage,
		DurationMs:   r.DurationMs,
		EventsCount:  r.EventsCount,
		Traces:       r.Traces,
		NoTools:      r.ToolCalls == nil,
	}
}

// ReactLoopAgent implements DeepSeek Harness's session-backed ReAct turn/step driver.
// With Tools nil it runs legacy no-tools mode; with a ToolRegistry it declares tools,
// executes model tool_calls serially and feeds results back (dsh agent.ts tool branch).
type ReactLoopAgent struct {
	mu          sync.Mutex
	phase       AgentPhase
	cfg         AgentConfig
	streamer    LLMStreamer
	store       SessionStore
	inbox       *ReactLoopInbox
	executor    *ToolExecutor
	cancelFn    context.CancelCauseFunc
	idleCond    *sync.Cond
	epoch       uint64         // bumped by ResetSession: queued turns from before the reset must not run
	headerReady map[string]int // sessionID -> last ReplaceGeneration recorded for series header
	turnEffort  string         // reasoning level for the running turn (guarded by the phase lock)
}

// NormalizeThinking maps a client-supplied level to a known value, or "" when unknown.
func NormalizeThinking(level string) string {
	switch l := strings.ToLower(strings.TrimSpace(level)); l {
	case "off", "low", "medium", "high":
		return l
	}
	return ""
}

// effort is the reasoning level for the running turn: the turn's own choice, else the config.
func (a *ReactLoopAgent) effort() string {
	if a.turnEffort != "" {
		return a.turnEffort
	}
	return a.cfg.ReasoningEffort
}

func NewReactLoopAgent(cfg AgentConfig, streamer LLMStreamer, store SessionStore) *ReactLoopAgent {
	// MaxTokens 0 = field omitted from the provider request (json omitempty):
	// the provider applies its own default ceiling. No client-side constant.
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 8
	}
	if cfg.SystemUpdateMode == "" {
		cfg.SystemUpdateMode = SystemUpdateHead
	}
	if cfg.Model == "" && streamer != nil {
		cfg.Model = streamer.ModelName()
	}
	if cfg.Provider == "" && streamer != nil {
		cfg.Provider = streamer.ProviderName()
	}
	if store == nil {
		store = NewMemorySessionStore()
	}
	var executor *ToolExecutor
	if cfg.Tools != nil {
		// Build whenever a registry is wired — even if still empty, because tools
		// may be registered after construction (late wiring in main.go).
		executor = NewToolExecutor(cfg.Tools, cfg.ToolTracer)
		if cfg.ToolTimeout > 0 {
			executor.Timeout = cfg.ToolTimeout
		}
		if cfg.MaxToolSteps <= 0 {
			cfg.MaxToolSteps = 6
		}
	}
	a := &ReactLoopAgent{
		phase:       PhaseIdle,
		cfg:         cfg,
		streamer:    streamer,
		store:       store,
		inbox:       NewReactLoopInbox(),
		executor:    executor,
		headerReady: make(map[string]int),
	}
	a.idleCond = sync.NewCond(&a.mu)
	return a
}

func (a *ReactLoopAgent) Phase() AgentPhase {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.phase
}

func (a *ReactLoopAgent) Inbox() *ReactLoopInbox {
	return a.inbox
}

// SubmitNextStep queues intra-turn steering input while a turn is active.
func (a *ReactLoopAgent) SubmitNextStep(in TurnInput) {
	a.inbox.EnqueueNextStep(in)
}

// Cancel aborts any active running turn with cause.
func (a *ReactLoopAgent) Cancel(cause CancelCause) {
	a.mu.Lock()
	fn := a.cancelFn
	a.mu.Unlock()
	if fn != nil {
		fn(fmt.Errorf("%w: %s", errCancelCause{cause: cause}, cause))
	}
}

type errCancelCause struct {
	cause CancelCause
}

func (e errCancelCause) Error() string {
	return "cancelled by " + string(e.cause)
}

func extractCancelCause(err error) CancelCause {
	var ce errCancelCause
	if errors.As(err, &ce) {
		return ce.cause
	}
	return CancelUser
}

// WhenIdle waits until the agent phase returns to PhaseIdle or ctx is cancelled.
func (a *ReactLoopAgent) WhenIdle(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		a.mu.Lock()
		for a.phase != PhaseIdle {
			if ctx.Err() != nil {
				break
			}
			a.idleCond.Wait()
		}
		a.mu.Unlock()
		close(done)
	}()
	select {
	case <-done:
		return ctx.Err()
	case <-ctx.Done():
		a.mu.Lock()
		a.idleCond.Broadcast()
		a.mu.Unlock()
		return ctx.Err()
	}
}

// RunMaintenance executes a critical section only when idle, mirroring ReactLoopAgent.runMaintenance.
func (a *ReactLoopAgent) RunMaintenance(ctx context.Context, fn func(context.Context) error) error {
	a.mu.Lock()
	for a.phase != PhaseIdle {
		if ctx.Err() != nil {
			a.mu.Unlock()
			return ctx.Err()
		}
		a.idleCond.Wait()
	}
	a.phase = PhaseMaintenance
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		a.phase = PhaseIdle
		a.idleCond.Broadcast()
		a.mu.Unlock()
	}()
	return fn(ctx)
}

// WaitIdle blocks until the agent is not executing a turn (or ctx is done).
// Used before deleting a session: the running turn's final persist uses a
// Background context and must have landed BEFORE the store delete, or the
// "deleted" conversation is resurrected by its own last write.
func (a *ReactLoopAgent) WaitIdle(ctx context.Context) {
	for {
		a.mu.Lock()
		idle := a.phase == PhaseIdle
		a.mu.Unlock()
		if idle || ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// RunTurn loads (or creates) sessionID, executes one full DeepSeek-Harness turn/step loop
// (including pre-step compaction, request/header tracking, streaming, retry waterfall, and inbox next-step draining),
// persists newly generated session events, and returns the settled assistant response.
func (a *ReactLoopAgent) RunTurn(ctx context.Context, input TurnInput) (*TurnResult, error) {
	if a.streamer == nil || !a.streamer.Configured() {
		return nil, &LlmError{Code: ErrCodeInvalidCredential, Message: "LLM streamer is not configured"}
	}
	if strings.TrimSpace(input.Prompt) == "" {
		return nil, &LlmError{Code: ErrCodeBadRequest, Message: "prompt is required"}
	}
	sessionID := strings.TrimSpace(input.SessionID)
	if sessionID == "" {
		sessionID = fmt.Sprintf("ephemeral-%d", time.Now().UnixNano())
	}

	// Transition idle -> running (serialize active driver turns like agent.ts)
	a.mu.Lock()
	myEpoch := a.epoch
	for a.phase != PhaseIdle {
		if ctx.Err() != nil {
			a.mu.Unlock()
			return nil, ctx.Err()
		}
		a.idleCond.Wait()
	}
	if a.epoch != myEpoch {
		// A ResetSession landed while this turn waited in the queue: its
		// session was deleted, so running here would resurrect the deleted
		// conversation from this turn's final persist (bug sweep F6/F7).
		// The caller re-issues the prompt against the fresh session.
		a.mu.Unlock()
		return nil, &LlmError{Code: ErrCodeAborted, Message: "session was reset while this turn was queued"}
	}
	runCtx, cancelCause := context.WithCancelCause(ctx)
	a.phase = PhaseRunning
	a.cancelFn = cancelCause
	a.mu.Unlock()

	defer func() {
		cancelCause(nil)
		a.mu.Lock()
		a.cancelFn = nil
		a.phase = PhaseIdle
		a.idleCond.Broadcast()
		a.mu.Unlock()
	}()

	a.turnEffort = NormalizeThinking(input.Thinking)
	startedAt := time.Now()
	sess, isResume, err := a.loadOrCreateSession(runCtx, sessionID)
	if err != nil {
		return nil, err
	}
	initialStoredCount := sess.Len()
	// Close crash-orphaned open turn if resumed from disk/DB before starting a new turn.
	if isResume {
		_, _ = sess.CloseInterruptedTurn()
	}

	res, turnErr := a.executeTurn(runCtx, sess, isResume, input)

	// Persist any appended events atomically even if the turn ended with error/abort.
	newEvents := sess.EventsFrom(initialStoredCount)
	if len(newEvents) > 0 {
		// Bounded save + visible failure: a silent drop lost the whole turn's
		// history, and an unbounded context could wedge the session's idle cond.
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := a.store.SaveEvents(saveCtx, sess.Header(), newEvents); err != nil {
			log.Printf("agentloop: persist %d session events (session %s): %v", len(newEvents), input.SessionID, err)
		}
		saveCancel()
	}
	if res != nil {
		res.DurationMs = time.Since(startedAt).Milliseconds()
		res.EventsCount = sess.Len()
	}
	return res, turnErr
}

func (a *ReactLoopAgent) loadOrCreateSession(ctx context.Context, sessionID string) (*Session, bool, error) {
	if a.store != nil {
		sess, err := a.store.Load(ctx, sessionID)
		if err != nil {
			return nil, false, err
		}
		if sess != nil {
			return sess, true, nil
		}
	}
	preset := "skilltree-qa-no-tools"
	if a.executor != nil {
		preset = "skilltree-qa-tools"
	}
	sess, err := NewSession(SessionHeader{
		Version:     4,
		ID:          sessionID,
		CreatedAtMs: time.Now().UnixMilli(),
		AgentPreset: preset,
	}, nil)
	return sess, false, err
}

// AppendAssistantDraft commits an assistant text message into the named
// session - the driver's wake-up steering after a killed stream. The
// model's own partial output stays in session history and the next wire
// request carries [system, user(task), assistant(draft), user(continue)],
// exactly the shape of a chat session continuing a truncated reply.
func (a *ReactLoopAgent) AppendAssistantDraft(ctx context.Context, sessionID, text string) error {
	if a.store == nil {
		return fmt.Errorf("append assistant draft: agent %s has no session store", sessionID)
	}
	sess, err := a.store.Load(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("append assistant draft: load session %s: %w", sessionID, err)
	}
	if sess == nil {
		return fmt.Errorf("append assistant draft: session %s does not exist", sessionID)
	}
	before := sess.Len()
	if _, err := sess.Append(EventAssistantMessage, AppendSurfaceOp(), nil, SurfaceMessageData{
		Message: TextMessage(RoleAssistant, text),
	}); err != nil {
		return fmt.Errorf("append assistant draft: session %s: %w", sessionID, err)
	}
	if err := a.store.SaveEvents(ctx, sess.Header(), sess.EventsFrom(before)); err != nil {
		return fmt.Errorf("append assistant draft: save session %s: %w", sessionID, err)
	}
	return nil
}

func (a *ReactLoopAgent) executeTurn(ctx context.Context, sess *Session, isResume bool, input TurnInput) (*TurnResult, error) {
	turnNum := sess.NextTurnNumber()
	if _, err := sess.Append(EventTurnStart, nil, nil, TurnStartData{Turn: turnNum}); err != nil {
		return nil, err
	}
	emitLoop := func(ev LoopEvent) {
		if input.OnEvent != nil {
			ev.SessionID = sess.ID()
			ev.Turn = turnNum
			input.OnEvent(ev)
		}
	}
	emitLoop(LoopEvent{Kind: LoopEventTurnStart})

	// 1. Reconcile SystemPromptProjection (preserves KV cache when unchanged).
	sysPrompt := strings.TrimSpace(input.SystemPrompt)
	if sysPrompt == "" && (len(input.SystemSections) > 0 || len(input.SystemContexts) > 0) {
		sysPrompt = NewSystemPromptBuilder(input.SystemSections, input.SystemContexts).Render(input.PromptVars)
	}
	if _, _, err := ReconcileSystemPrompt(sess, sysPrompt, a.cfg.SystemUpdateMode); err != nil {
		return nil, err
	}

	// 2. Reconcile RuntimeContextProjection (injects dynamic RAG/memory/graph snapshot only if changed).
	if _, _, err := ReconcileRuntimeContext(sess, input.RuntimeContext); err != nil {
		return nil, err
	}
	// 2b. Reconcile lightweight UIContext independently at the tail (preserves KV prefix cache).
	if _, _, err := ReconcileUIContext(sess, input.UIContext); err != nil {
		return nil, err
	}

	// 3. Append user prompt node.
	if _, err := sess.Append(EventUserMessage, AppendSurfaceOp(), nil, SurfaceMessageData{
		Message: TextMessage(RoleUser, strings.TrimSpace(input.Prompt)),
	}); err != nil {
		return nil, err
	}

	maxTokens := input.MaxTokens
	if maxTokens <= 0 {
		maxTokens = a.cfg.MaxTokens
	}

	var totalUsage TokenUsage
	var traces []StepTrace
	var toolTraces []ToolTraceRecord
	var finalAnswer strings.Builder
	var finalThinking strings.Builder
	totalRetries := 0
	anyCompacted := false
	sawMaxTokens := false
	omitTools := false
	toolRounds := 0
	lastFinish := FinishCompleted
	resumedPending := isResume

	for stepNum := 1; stepNum <= a.cfg.MaxSteps; stepNum++ {
		if ctx.Err() != nil {
			cause := extractCancelCause(context.Cause(ctx))
			_, _ = sess.Append(EventTurnEnd, nil, nil, TurnEndData{
				Turn:   turnNum,
				Reason: TurnEndReason{Kind: "aborted", Reason: cause},
			})
			return nil, ClassifyTransportError(ctx.Err())
		}

		// Pre-step hook: check context window pressure & run basic compaction if needed.
		stepCompacted := false
		if needCompact, _ := ShouldCompactPreStep(sess, a.cfg.Compaction); needCompact {
			compacted, cpData, _ := CompactSession(ctx, sess, a.streamer, a.cfg.Provider, a.cfg.Model, a.cfg.Compaction, false)
			if compacted {
				stepCompacted = true
				anyCompacted = true
				if cpData != nil {
					emitLoop(LoopEvent{Kind: LoopEventCompaction, Step: stepNum, CompactedCount: cpData.CompactedCount})
				}
			}
		}

		// Ensure canonical request/header snapshot (initial / resume / change / series on surface replacement).
		hdrSeq, err := a.ensureRequestHeader(sess, resumedPending, maxTokens)
		if err != nil {
			return nil, err
		}
		resumedPending = false

		if _, err := sess.Append(EventStepStart, nil, nil, StepStartData{
			Turn:             turnNum,
			Step:             stepNum,
			RequestHeaderSeq: &hdrSeq,
		}); err != nil {
			return nil, err
		}
		emitLoop(LoopEvent{Kind: LoopEventStepStart, Step: stepNum, Attempt: 1})

		// Run step with retry waterfall + CONTEXT_WINDOW_EXCEEDED overflow recovery.
		stepRes, attempts, stepRetries, overflowCompacted, stepErr := a.runStepWithRetry(ctx, sess, stepNum, maxTokens, omitTools, emitLoop)
		totalRetries += stepRetries
		if overflowCompacted {
			stepCompacted = true
			anyCompacted = true
		}

		if stepErr != nil {
			f := failureFromError(stepErr)
			outcome := "error"
			reason := TurnEndReason{Kind: "error", Error: &f}
			if f.Code == ErrCodeAborted {
				outcome = "aborted"
				reason = TurnEndReason{Kind: "aborted", Reason: extractCancelCause(context.Cause(ctx))}
			}
			_, _ = sess.Append(EventStepEnd, nil, nil, StepEndData{
				Turn:    turnNum,
				Step:    stepNum,
				Outcome: outcome,
				Usage:   stepRes.Usage,
			})
			_, _ = sess.Append(EventTurnEnd, nil, nil, TurnEndData{
				Turn:   turnNum,
				Reason: reason,
			})
			traces = append(traces, StepTrace{
				Step:         stepNum,
				Attempts:     attempts,
				Retries:      stepRetries,
				Compacted:    stepCompacted,
				FinishReason: stepRes.FinishReason,
				DurationMs:   stepRes.DurationMs,
			})
			return &TurnResult{
				SessionID:    sess.ID(),
				Turn:         turnNum,
				Steps:        stepNum,
				Retries:      totalRetries,
				Compacted:    anyCompacted,
				FinishReason: stepRes.FinishReason,
				Provider:     a.cfg.Provider,
				Model:        a.cfg.Model,
				Usage:        totalUsage,
				Traces:       traces,
			}, stepErr
		}

		// Step succeeded: append assistant/message on surface & step/end.
		msg := Message{Role: RoleAssistant, Content: stepRes.Blocks}
		_, _ = sess.Append(EventAssistantMessage, AppendSurfaceOp(), nil, SurfaceMessageData{
			Message:      msg,
			FinishReason: stepRes.FinishReason,
			Usage:        stepRes.Usage,
		})
		stepOutcome := "completed"
		if stepRes.FinishReason == FinishMaxTokens {
			stepOutcome = "max-tokens"
			sawMaxTokens = true
		}
		_, _ = sess.Append(EventStepEnd, nil, nil, StepEndData{
			Turn:    turnNum,
			Step:    stepNum,
			Outcome: stepOutcome,
			Usage:   stepRes.Usage,
		})
		emitLoop(LoopEvent{Kind: LoopEventStepEnd, Step: stepNum, FinishReason: stepRes.FinishReason})

		totalUsage.Add(stepRes.Usage)
		lastFinish = stepRes.FinishReason
		if txt := strings.TrimSpace(JoinTextBlocks(stepRes.Blocks)); txt != "" {
			if finalAnswer.Len() > 0 {
				finalAnswer.WriteString("\n\n")
			}
			finalAnswer.WriteString(txt)
		}
		if th := strings.TrimSpace(JoinThinkingBlocks(stepRes.Blocks)); th != "" {
			if finalThinking.Len() > 0 {
				finalThinking.WriteString("\n")
			}
			finalThinking.WriteString(th)
		}

		// Record every successful LLM step (incl. tool-issuing rounds) so Steps,
		// attempts, retries and finish reasons stay complete in the turn trace.
		traces = append(traces, StepTrace{
			Step:         stepNum,
			Attempts:     attempts,
			Retries:      stepRetries,
			Compacted:    stepCompacted,
			FinishReason: stepRes.FinishReason,
			DurationMs:   stepRes.DurationMs,
		})

		// Tool branch (dsh agent.ts:486-492): assistant issued tool calls → execute
		// serially, persist call/result events, trace, then continue the same turn.
		if a.executor != nil && hasToolCallBlocks(stepRes.Blocks) {
			toolRounds++
			if toolRounds > a.cfg.MaxToolSteps {
				// Budget exhausted: drop declarations next request; model must answer now.
				omitTools = true
				_, _ = sess.Append(EventUserMessage, AppendSurfaceOp(), nil, SurfaceMessageData{
					Message: TextMessage(RoleUser, "(tool budget exhausted — answer from the information gathered so far)"),
				})
				continue
			} else {
				calls := blocksToToolCalls(stepRes.Blocks)
				for _, call := range calls {
					emitLoop(LoopEvent{Kind: LoopEventToolStart, Step: stepNum, ToolName: call.Name, ToolCallID: call.ID, ToolArgs: call.Arguments})
				}
				results, records := a.executor.Execute(ctx, turnNum, stepNum, calls)
				toolTraces = append(toolTraces, records...)
				for i, r := range results {
					call := calls[i]
					_, _ = sess.Append(EventToolCall, nil, nil, ToolCallData{
						Turn: turnNum, Step: stepNum, CallID: call.ID, Name: call.Name, Arguments: call.Arguments,
					})
					var durMs int64
					if i < len(records) {
						durMs = records[i].DurationMs
					}
					_, _ = sess.Append(EventToolResult, nil, nil, ToolResultData{
						Turn: turnNum, Step: stepNum, CallID: r.CallID, Name: r.Name,
						Content: r.Content, IsError: r.IsError, DurationMs: durMs,
					})
					emitLoop(LoopEvent{
						Kind: LoopEventToolEnd, Step: stepNum,
						ToolName: r.Name, ToolCallID: r.CallID,
						Message: r.Content, Delta: boolLabel(r.IsError),
					})
				}
				continue
			}
		}

		// Without tools, continue inside the same turn ONLY if inbox next-step has queued steering
		// OR an optional TurnStoppingHook injects a continuation prompt.
		queuedSteps := a.inbox.ClaimNextStep()
		if len(queuedSteps) > 0 {
			for _, q := range queuedSteps {
				_, _ = sess.Append(EventUserMessage, AppendSurfaceOp(), nil, SurfaceMessageData{
					Message: TextMessage(RoleUser, strings.TrimSpace(q.Prompt)),
				})
			}
			continue
		}
		if input.TurnStoppingHook != nil {
			if cont, steer := input.TurnStoppingHook(stepNum, stepRes); cont && strings.TrimSpace(steer) != "" {
				_, _ = sess.Append(EventUserMessage, AppendSurfaceOp(), nil, SurfaceMessageData{
					Message: TextMessage(RoleUser, strings.TrimSpace(steer)),
				})
				continue
			}
		}
		break
	}

	endReason := TurnEndReason{Kind: "completed"}
	if sawMaxTokens {
		endReason.Kind = "max-tokens"
		lastFinish = FinishMaxTokens
	}
	_, _ = sess.Append(EventTurnEnd, nil, nil, TurnEndData{
		Turn:   turnNum,
		Reason: endReason,
	})

	return &TurnResult{
		SessionID:    sess.ID(),
		Turn:         turnNum,
		Steps:        len(traces),
		Retries:      totalRetries,
		Compacted:    anyCompacted,
		Answer:       strings.TrimSpace(finalAnswer.String()),
		Thinking:     strings.TrimSpace(finalThinking.String()),
		FinishReason: lastFinish,
		Provider:     a.cfg.Provider,
		Model:        a.cfg.Model,
		Usage:        totalUsage,
		Traces:       traces,
		ToolCalls:    toolTraces,
	}, nil
}

// requestTools returns tool declarations for one step request; omitTools forces
// none (tool budget exhausted — the model must answer from what it has).
// An empty registry also yields none so a no-tool wiring stays wire-identical.
func (a *ReactLoopAgent) requestTools(omit bool) []ToolSchema {
	if a.executor == nil || omit || a.executor.Registry.Len() == 0 {
		return nil
	}
	return a.executor.Registry.Schemas()
}

func (a *ReactLoopAgent) ensureRequestHeader(sess *Session, isResume bool, maxTokens int) (int, error) {
	lastSeq, lastHdr := sess.LatestRequestHeader()
	surf := sess.SurfaceSnapshot()
	reason := ""
	switch {
	case lastHdr == nil:
		reason = "initial"
	case isResume:
		reason = "resume"
	case lastHdr.Provider != a.cfg.Provider || lastHdr.Model != a.cfg.Model || lastHdr.MaxTokens != maxTokens || lastHdr.ReasoningEffort != a.effort():
		reason = "change"
	default:
		if prevGen, ok := a.headerReady[sess.ID()]; !ok || prevGen != surf.ReplaceGeneration {
			if surf.ReplaceGeneration > 0 {
				reason = "series"
			}
		}
	}
	if reason == "" && lastSeq >= 0 {
		a.headerReady[sess.ID()] = surf.ReplaceGeneration
		return lastSeq, nil
	}
	if reason == "" {
		reason = "initial"
	}
	ev, err := sess.Append(EventRequestHeader, nil, nil, RequestHeaderData{
		Reason:          reason,
		Provider:        a.cfg.Provider,
		Model:           a.cfg.Model,
		MaxTokens:       maxTokens,
		ReasoningEffort: a.effort(),
	})
	if err != nil {
		return -1, err
	}
	a.headerReady[sess.ID()] = surf.ReplaceGeneration
	return ev.Seq, nil
}

func (a *ReactLoopAgent) runStepWithRetry(
	ctx context.Context,
	sess *Session,
	stepNum int,
	maxTokens int,
	omitTools bool,
	emitLoop func(LoopEvent),
) (res StreamAttemptResult, attempts int, retries int, overflowCompacted bool, err error) {
	retryAttemptCount := 0
	overflowRecovered := false

	for attempt := 1; ; attempt++ {
		attempts = attempt
		msgs := sess.DeriveWireMessages()
		emittedPartial := false

		res = a.streamer.StreamAttempt(ctx, StreamRequest{
			Provider:        a.cfg.Provider,
			Model:           a.cfg.Model,
			Messages:        msgs,
			Tools:           a.requestTools(omitTools),
			MaxTokens:       maxTokens,
			ReasoningEffort: a.effort(),
			SessionID:       sess.ID(),
			Purpose:         PurposeAgent,
			OnChunk: func(ch StreamChunk) {
				if ch.ThinkingDelta != "" {
					emittedPartial = true
					emitLoop(LoopEvent{
						Kind:    LoopEventThinkingDelta,
						Step:    stepNum,
						Attempt: attempt,
						Delta:   ch.ThinkingDelta,
					})
				}
				if ch.TextDelta != "" {
					emittedPartial = true
					emitLoop(LoopEvent{
						Kind:    LoopEventTextDelta,
						Step:    stepNum,
						Attempt: attempt,
						Delta:   ch.TextDelta,
					})
				}
			},
		})

		var failPtr *LlmFailure
		if res.Error != nil {
			f := failureFromError(res.Error)
			failPtr = &f
		}
		_, _ = sess.Append(EventAssistantAttempt, nil, nil, AssistantAttemptData{
			Step:         stepNum,
			Attempt:      attempt,
			Blocks:       res.Blocks,
			FinishReason: res.FinishReason,
			Usage:        res.Usage,
			Error:        failPtr,
			DurationMs:   res.DurationMs,
		})

		if res.Error == nil {
			return res, attempts, retries, overflowCompacted, nil
		}
		if emittedPartial {
			emitLoop(LoopEvent{Kind: LoopEventStepReset, Step: stepNum, Attempt: attempt})
		}

		// Handle CONTEXT_WINDOW_EXCEEDED via urgent compaction recovery (once per step),
		// matching compaction-basic error recovery in agent-loop.
		if res.Error.Code == ErrCodeContextWindowExceeded && !overflowRecovered {
			compacted, cpData, cpErr := CompactSession(ctx, sess, a.streamer, a.cfg.Provider, a.cfg.Model, a.cfg.Compaction, true)
			if cpErr == nil && compacted {
				overflowRecovered = true
				overflowCompacted = true
				if cpData != nil {
					emitLoop(LoopEvent{Kind: LoopEventCompaction, Step: stepNum, CompactedCount: cpData.CompactedCount})
				}
				_, _ = a.ensureRequestHeader(sess, false, maxTokens)
				continue
			}
		}

		// Otherwise evaluate dsh-llm-retry policy.
		retryAttemptCount++
		shouldRetry, llmErr, delay := EvaluateRetry(a.cfg.Retry, res.Error, retryAttemptCount)
		if !shouldRetry {
			return res, attempts, retries, overflowCompacted, llmErr
		}

		retries++
		emitLoop(LoopEvent{
			Kind:    LoopEventRetry,
			Step:    stepNum,
			Attempt: retryAttemptCount,
			Code:    llmErr.Code,
			Message: llmErr.Message,
			DelayMs: delay.Milliseconds(),
		})
		_, _ = sess.Append(EventLLMRetry, nil, nil, LLMRetryData{
			Step:         stepNum,
			Attempt:      retryAttemptCount,
			Code:         llmErr.Code,
			Message:      llmErr.Message,
			DelayMs:      delay.Milliseconds(),
			RetryAfterMs: llmErr.RetryAfter.Milliseconds(),
		})
		waitStart := time.Now()
		if waitErr := WaitRetry(ctx, delay); waitErr != nil {
			return res, attempts, retries, overflowCompacted, ClassifyTransportError(waitErr)
		}
		_, _ = sess.Append(EventLLMRetryStarted, nil, nil, LLMRetryStartedData{
			Step:     stepNum,
			Attempt:  retryAttemptCount,
			WaitedMs: time.Since(waitStart).Milliseconds(),
		})
	}
}
