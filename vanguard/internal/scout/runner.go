package scout

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	agentloop "github.com/vanguard-lint/vanguard/internal/agentloop"
)

// callerState is the shared accounting sink for a model caller and every
// withTools clone: one lock per sink, never per clone. A shallow clone that
// copied the mutexes would race on the shared usage totals and error slice.
type callerState struct {
	usage      *UsageTotals
	usageByTag map[string]UsageEntry
	errs       *[]string
	mu         sync.Mutex // guards usage, usageByTag, errs, callSeq
	callSeq    int
}

// modelCaller executes single-shot model calls through the agentloop engine:
// fresh in-memory session per call, one turn, optional read-only tools.
type modelCaller struct {
	cfg   *Config
	tools *agentloop.ToolRegistry
	st    *callerState
	// judgeLens is the chairman's lens from an external rule file ("" =
	// built-in); set once in Review before any call.
	judgeLens string
	// sweepDelay is how long the judge failure sweep waits before its
	// single retry pass; tests shorten it.
	sweepDelay time.Duration
	// log is the optional raw process trace (design §Output: Run log);
	// nil = off. Events never change any decision.
	log *RunLog
}

// judgeSweepDelay is the cool-down before the sweep retries clusters whose
// judge call failed: the council's seat traffic drains inside it, which is
// what usually frees the rate-limit window.
const judgeSweepDelay = 5 * time.Second

// newModelCaller wires the shared OpenAI-compatible streamer lazily per call
// (provider/base URL may differ per model ref, so streaming is built per ref).
func newModelCaller(cfg *Config, tools *agentloop.ToolRegistry, usage *UsageTotals, errs *[]string) *modelCaller {
	return &modelCaller{cfg: cfg, tools: tools, st: &callerState{usage: usage, errs: errs}, sweepDelay: judgeSweepDelay}
}

// withTools returns a shallow clone that offers a different tool registry
// (per-seat registries keep propose_fix attributed to the proposing seat)
// while sharing config and the single accounting sink.
func (c *modelCaller) withTools(tools *agentloop.ToolRegistry) *modelCaller {
	return &modelCaller{cfg: c.cfg, tools: tools, st: c.st, judgeLens: c.judgeLens, sweepDelay: c.sweepDelay, log: c.log}
}

// addUsage accounts one call under the sink lock, per tag (seat/probe/judge).
func (c *modelCaller) addUsage(tag string, in, out, cacheRead int64) {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	c.st.usage.Add(in, out, cacheRead)
	if c.st.usageByTag == nil {
		c.st.usageByTag = map[string]UsageEntry{}
	}
	e := c.st.usageByTag[tag]
	e.Calls++
	e.InputTokens += in
	e.OutputTokens += out
	e.CacheReadTokens += cacheRead
	c.st.usageByTag[tag] = e
}

// usageTags snapshots the per-tag accounting for the report.
func (c *modelCaller) usageTags() map[string]UsageEntry {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	out := make(map[string]UsageEntry, len(c.st.usageByTag))
	for k, v := range c.st.usageByTag {
		out[k] = v
	}
	return out
}

// recordError appends a non-fatal execution error for the report.
func (c *modelCaller) recordError(format string, args ...any) {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	*c.st.errs = append(*c.st.errs, fmt.Sprintf(format, args...))
}

// ask performs one single-shot call: system + user prompt → answer text.
// Tools are only offered when the caller carries a registry. Failure
// retries are class-weighted: rate-limit attempts wait out the
// provider-stated reset window (floor-delayed when none is parseable) and
// may run to a wide budget, while empty answers keep the tight rising
// backoff. Context cancellation is never retried (design §12.1).
func (c *modelCaller) ask(ctx context.Context, ref ModelRef, system, user string, sessionTag string) (string, error) {
	return c.askValidated(ctx, ref, system, user, sessionTag, nil)
}

// askValidated is ask with an optional answer validator riding a
// class-weighted attempt budget. A structurally unparseable answer is a
// transient model formatting failure, not a provider failure, but it
// burns its own tight budget: the judge must not lose a MAJOR claim to a
// malformed verdict JSON when a fresh attempt usually produces a clean
// one (rc.3: a lone seat is no reason to let a MAJOR claim die
// unverified).
func (c *modelCaller) askValidated(ctx context.Context, ref ModelRef, system, user, sessionTag string, validate func(string) error) (string, error) {
	if err := c.cfg.Validate(); err != nil {
		return "", fmt.Errorf("scout config invalid: %w", err)
	}
	prov, err := c.cfg.Provider(ref.Provider)
	if err != nil {
		return "", err
	}
	key, err := prov.APIKey()
	if err != nil {
		return "", err
	}

	c.st.mu.Lock()
	c.st.callSeq++
	seq := c.st.callSeq
	c.st.mu.Unlock()

	var lastErr error
	var lastAnswer string
	// Reasoning the last killed attempt had already produced: the wake-up
	// material for the next attempt (resumeContext).
	var lastPartialThink string
	// True once the wake-up draft is committed (session append or prompt
	// fallback): every later attempt of this call keeps the continue
	// prompt instead of resending the task, which would duplicate it.
	wakeUpActive := false
	budget := otherAttempts
	deadlineSet := false
	var deadline time.Time
	// Per-class failure counts: a shared attempt counter would let an
	// early rate-limit storm spend another class's budget in one strike.
	validationFails, emptyFails := 0, 0
	// Session-mode (DSH rule): one agent session spans every attempt of
	// this call. Retry turns append to the same history, so the original
	// task is never resent in full, repair context rides in-session, and
	// provider prompt caching sees an append-only prefix across attempts.
	sessionID := fmt.Sprintf("scout-%s-%d", sessionTag, seq)
	agent := c.newSessionAgent(ref, prov, key)
	for attempt := 0; attempt < budget; attempt++ {
		// Three steering shapes for a retry. A COMPLETED-but-malformed
		// turn steers in-session (rc.7 repair context - the failed answer
		// is right above). A KILLED attempt with substantial partial
		// reasoning wakes the model up at session level, exactly like a
		// chat session continues a truncated reply: the partial draft is
		// appended to history as the model's own assistant message and the
		// retry prompt is only a continue instruction, so the wire is
		// [system, user(task), assistant(draft), user(continue)] and each
		// request window builds on the previous one. The router kills
		// every long stream at ~180s (measured cross-client: scout
		// 176/179/181s, opencode 181s), so DSH's retract-and-reissue rule
		// can never converge here - this is the documented deviation. Once
		// the draft is in the session it STAYS there: every later attempt
		// of this call keeps the continue prompt - resending the task
		// would duplicate it per attempt (observed: a 503-storm right
		// after the wake-up piled four 184K-char task copies onto the
		// wire). If the session append fails, fall back to prompt-level
		// steering (task text + draft verbatim). Anything else resends the
		// full prompt, whose identical prefix the provider prompt cache
		// absorbs.
		attemptUser := user
		if attempt > 0 {
			var verr *validateAnswerErr
			if errors.As(lastErr, &verr) {
				attemptUser = repairContext(lastErr)
			} else if wakeUpActive || len(lastPartialThink) >= minResumeThinkChars {
				if len(lastPartialThink) >= minResumeThinkChars {
					// Chain the new segment: each killed window's continued
					// reasoning joins the draft history (the multi-truncation
					// chat shape - every segment is the model's own message).
					if werr := agent.AppendAssistantDraft(ctx, sessionID, lastPartialThink); werr == nil {
						attemptUser = continuePrompt
					} else if !wakeUpActive {
						// Nothing in history yet: carry task + draft in the prompt.
						attemptUser = resumeContext(user, lastPartialThink)
					} else {
						attemptUser = continuePrompt
					}
				} else {
					// No new reasoning (instant 503 on the wake-up turn):
					// the draft is already above, just point forward.
					attemptUser = continuePrompt
				}
				wakeUpActive = true
			}
		}
		answer, partialThink, err := c.oneTurn(ctx, ref, agent, system, attemptUser, sessionID, sessionTag, seq, attempt)
		if err == nil && validate != nil {
			if verr := validate(answer); verr != nil {
				err = &validateAnswerErr{msg: verr.Error()}
			}
		}
		if err == nil {
			return answer, nil
		}
		lastErr = err
		lastAnswer = answer
		lastPartialThink = partialThink
		if ctx.Err() != nil {
			return "", err
		}
		if deadlineSet && time.Now().After(deadline) {
			// Checked at the TOP of every attempt: a storm that raised the
			// budget must not let interleaved full-token calls ride past
			// the window too.
			ans, terr := exhaust(fmt.Errorf("rate-limit window exceeded after %d attempts: %w", attempt, lastErr), lastAnswer)
			c.log.Exhausted(seq, sessionTag, "rate-limit window exceeded", terr)
			return ans, terr
		}
		// Classify once: the retry decision, the log event, and the
		// budget math must never disagree about what happened.
		class := "other"
		var verr *validateAnswerErr
		switch {
		case isRateLimitErr(err):
			class = "rate_limit"
		case isEmptyErr(err):
			class = "empty"
		case errors.As(err, &verr):
			class = "validation"
		}
		switch {
		case class == "rate_limit":
			// Capacity failure: extend the budget once and keep riding
			// the storm — later attempts are what the wide budget is
			// for, whatever errors the pool interleaves into it. The
			// storm still has a total wall-clock bound: a pool that
			// stays red past the window keeps the seat's vote from
			// hanging the whole run.
			if !deadlineSet {
				deadlineSet = true
				deadline = time.Now().Add(rateLimitWindow)
			}
			budget = rateLimitAttempts
		case class == "empty":
			// An empty answer spends tokens, but with wake-up steering
			// each window chains its partial reasoning into the next
			// attempt - the budget buys progress, not repeated waste.
			emptyFails++
			if emptyFails >= emptyAttempts {
				ans, terr := exhaust(lastErr, lastAnswer)
				c.log.Exhausted(seq, sessionTag, "empty-answer budget spent", terr)
				return ans, terr
			}
			if budget < emptyAttempts {
				budget = emptyAttempts
			}
		default:
			if class == "validation" {
				// A malformed answer spends tokens and is not part of
				// the storm: the tight budget applies even mid-ride,
				// counted in its own failures.
				validationFails++
				if validationFails >= otherAttempts {
					ans, terr := exhaust(lastErr, lastAnswer)
					c.log.Exhausted(seq, sessionTag, "validation budget spent", terr)
					return ans, terr
				}
			} else if attempt+1 >= otherAttempts && budget < rateLimitAttempts {
				ans, terr := exhaust(lastErr, lastAnswer)
				c.log.Exhausted(seq, sessionTag, "attempt budget spent", terr)
				return ans, terr
			}
		}
		delay := retryDelay(err, attempt)
		c.log.Retry(seq, attempt, sessionTag, ref.Model, class, delay, budget)
		if attempt < budget-1 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(delay):
			}
		}
	}
	// Exhausted on answer validation: hand back the last raw answer so
	// the caller can salvage valid parts — strict seat validation is a
	// repair aid, not a veto.
	_, terr := exhaust(lastErr, lastAnswer)
	c.log.Exhausted(seq, sessionTag, "attempt loop exhausted", terr)
	return exhaust(lastErr, lastAnswer)
}

// exhaust closes an attempt budget: a validation failure hands back the
// last raw answer so the caller can salvage valid parts (strict seat
// validation is a repair aid, not a veto); every other terminal failure
// carries no answer.
func exhaust(lastErr error, lastAnswer string) (string, error) {
	var verr *validateAnswerErr
	if errors.As(lastErr, &verr) && lastAnswer != "" {
		return lastAnswer, lastErr
	}
	return "", lastErr
}

// minResumeThinkChars gates wake-up steering: below this the killed
// attempt left too little reasoning to be worth replaying, so the retry
// resends the plain prompt.
const minResumeThinkChars = 500

// continuePrompt is the wake-up user message for a session-level resume:
// the partial draft is already in session history as the model's own
// assistant message, so the prompt only points forward.
const continuePrompt = "Your previous response was interrupted mid-response by a transport failure. Your partial reasoning so far is preserved above as your own draft. Continue from exactly where you left off - do not restart the task. Finish your reasoning if needed, then return ONLY the final answer in the required format."

// resumeContext is the prompt-level fallback for wake-up steering, used
// only when the session append fails: the partial reasoning rides inside
// the retry prompt itself, after the task text.
func resumeContext(user, think string) string {
	return user + "\n\n---\n\nYour previous attempt was interrupted mid-response by a transport failure, after you had already produced substantial reasoning. Here is that reasoning verbatim (it may cut off mid-sentence):\n\n<thinking>\n" + think + "\n</thinking>\n\nContinue from exactly where you left off - do not restart the task. Finish your reasoning if needed, then return ONLY the final answer in the required format."
}

// retryDelay decides how long to wait before the next attempt: honor a
// provider-stated rate-limit reset window (a fixed 300ms retry would die
// inside the window), back off rising for empty answers, and keep the
// base delay for everything else. The reset wait is capped so a
// pathological reset value cannot stall a run.
// Attempt budgets per failure class. A rate-limited request is rejected
// before any token is spent, so retrying it is cheap in tokens and only
// costs wall clock; the shared pool's red windows run for minutes, which
// is why the wide budget is measured in tens of attempts. Empty-answer
// windows are no longer pure waste either: with wake-up steering each
// window's partial reasoning is chained into the next attempt (draft in
// session history), so a long think task needs several ~180s windows
// (measured: comprehension finished on its 6th) - hence 6. The cap still
// bounds instant-empty loops (2 inner calls per attempt). Validation and
// other failures keep the tight budget.
const (
	rateLimitAttempts = 25
	emptyAttempts     = 6
	otherAttempts     = 3
)

// rateLimitWindow is the total wall clock a rate-limited call may spend
// riding red windows: 25 attempts at the 30s delay cap could otherwise
// stretch past 12 minutes with no end in sight. A pool that stays red this
// long stays red for the run — the seat's vote is discarded and the run
// continues degraded. Tests shorten it.
var rateLimitWindow = 10 * time.Minute

// rateLimitFloor spaces out retries of a rate-limited call that carried
// no usable reset window: without it a wide attempt budget would burn out
// inside one red second. Tests shorten it.
var rateLimitFloor = 2 * time.Second

// isEmptyErr reports the retryable "model returned nothing" failure:
// scout's own empty-answer wrapper, or the engine's EMPTY_RESPONSE
// classification for a stream that ended without visible text.
func isEmptyErr(err error) bool {
	var empty *emptyAnswerErr
	if errors.As(err, &empty) {
		return true
	}
	var llmErr *agentloop.LlmError
	return errors.As(err, &llmErr) && llmErr.Code == agentloop.ErrCodeEmptyResponse
}

// isRateLimitErr classifies provider-capacity failures: the server stated
// a reset window, or the error names the rate limit in any of the wire
// shapes the router emits ("RATE_LIMIT ...", "status=429", "too many
// requests").
func isRateLimitErr(err error) bool {
	var llmErr *agentloop.LlmError
	if errors.As(err, &llmErr) && llmErr.RetryAfter > 0 {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "rate limit") || strings.Contains(s, "rate_limit") ||
		strings.Contains(s, "too many requests") || strings.Contains(s, "status=429")
}

// retryDelay decides how long to wait before the next attempt: honor a
// provider-stated rate-limit reset window (a fixed 300ms retry would die
// inside the window), fall back to the rate-limit floor when a
// rate-limited call carries no parseable reset, back off rising for empty
// answers, and keep the base delay for everything else. The reset wait is
// capped so a pathological reset value cannot stall a run.
// emptyBackoffBase scales the rising empty-answer delay (attempt 1 waits
// one base, attempt 2 two bases, capped at 30s): a congestion window that
// serves instantly-empty degraded streams outlasts sub-second retries, so
// the empty class waits real seconds — tests shrink the base to run fast.
var emptyBackoffBase = 5 * time.Second

func retryDelay(err error, attempt int) time.Duration {
	var llmErr *agentloop.LlmError
	if errors.As(err, &llmErr) && llmErr.RetryAfter > 0 {
		return capDelay(llmErr.RetryAfter + 500*time.Millisecond)
	}
	if d := agentloop.ParseRetryAfterDetail(err.Error()); d > 0 {
		return capDelay(d + 500*time.Millisecond)
	}
	if isRateLimitErr(err) {
		return rateLimitFloor
	}
	// Both empty shapes must back off identically: the classification and
	// the delay decision once disagreed (askValidated classifies the
	// engine's EMPTY_RESPONSE LlmError as empty, while this check only
	// matched scout's own emptyAnswerErr wrapper) and every empty retry
	// rode the 300ms default — burning the whole empty budget inside one
	// congestion second (live run: three attempts spent in 3s, each
	// answered by an instantly empty degraded stream).
	if isEmptyErr(err) {
		return capDelay(time.Duration(attempt+1) * emptyBackoffBase)
	}
	var empty *emptyAnswerErr
	if errors.As(err, &empty) {
		return capDelay(time.Duration(attempt+1) * emptyBackoffBase)
	}
	return 300 * time.Millisecond
}

func capDelay(d time.Duration) time.Duration {
	if d > 30*time.Second {
		return 30 * time.Second
	}
	return d
}

// emptyAnswerErr marks the retryable "model returned nothing" failure.
type emptyAnswerErr struct{ ref string }

func (e *emptyAnswerErr) Error() string {
	return fmt.Sprintf("model call %s returned an empty answer", e.ref)
}

// validateAnswerErr marks an answer that arrived but failed the caller's
// validation: unbalanced JSON, a schema violation, a contract breach.
// The provider did its job — this is a model formatting failure, so it
// burns the tight budget; what rc.7 adds is the repair context: the next
// attempt's prompt carries the validation failure, because a retry that
// resends the identical prompt reliably reproduces the identical
// malformation.
type validateAnswerErr struct{ msg string }

func (e *validateAnswerErr) Error() string { return e.msg }

// repairContext builds the corrective addendum appended to the user
// message on retries after a failed answer validation or an empty
// answer: the model must learn WHAT was wrong, or a deterministic
// malformation (trailing bracket, preamble prose, empty output) repeats
// verbatim across the whole attempt budget.
func repairContext(err error) string {
	var empty *emptyAnswerErr
	if errors.As(err, &empty) {
		return "\n\nYour previous answer was empty. Return the strict JSON object now; no prose before or after."
	}
	var verr *validateAnswerErr
	if errors.As(err, &verr) {
		return "\n\nYour previous answer failed validation: " + verr.msg +
			"\nFix exactly that problem and return ONLY the corrected strict JSON object; no prose before or after."
	}
	return ""
}

// continuationPrompt builds the retry turn's steering message for an
// in-session retry: the original task lives in the session history, so the
// retry only names what went wrong and what to produce. Validation
// failures keep the rc.7 repair text (the failed answer is in history
// right above); every other class gets a short re-issue instruction — a
// rate-limited or empty attempt left nothing to repair.
func continuationPrompt(lastErr error) string {
	if rc := repairContext(lastErr); rc != "" {
		return rc
	}
	return "The previous attempt failed before producing a usable answer. Retry the task above now and return ONLY the final answer in the required format."
}

// newSessionAgent builds the agent session one askValidated call runs on:
// every attempt is a turn on this same session (DSH session rule), so the
// task text is never resent in full and repair context rides in-session.
func (c *modelCaller) newSessionAgent(ref ModelRef, prov *ProviderConfig, key string) *agentloop.ReactLoopAgent {
	stream := agentloop.NewOpenAICompatStreamer(prov.BaseURL, key, ref.Model)
	store := agentloop.NewMemorySessionStore()

	cfg := agentloop.DefaultAgentConfig()
	cfg.Model = ref.Model
	cfg.Provider = prov.Name
	// Scout owns retry patience in askValidated (class-weighted budgets);
	// the engine waterfall must stay a minimal fast re-probe, not a second
	// retry policy. There is no "never" mode and MaxRetries=0 is normalized
	// back to the 7-retry exponential default, so one retry at a 1ms delay
	// is the smallest possible inner layer.
	cfg.Retry.Mode = agentloop.RetryNormal
	cfg.Retry.MaxRetries = 1
	cfg.Retry.InitialDelay = 1 * time.Millisecond
	cfg.Retry.MaxDelay = 1 * time.Millisecond
	// MaxTokens stays unset: 0 means the field is omitted from the
	// provider request (wireChatRequest max_tokens omitempty), so the
	// provider applies its own ceiling — same semantics as the DSH
	// agent-loop reference (agent.ts: "maxTokens === undefined ? {} :
	// { maxTokens}"). The previous hard-coded ceilings (4096, then
	// rc.8's 24576) sat inside the operating range of long documents:
	// reasoning models spend output budget before the JSON answer, so a
	// fixed cap truncated mid-JSON or returned an empty visible answer
	// (rc.6-rc.9 red-team: EMPTY_RESPONSE on every fixture of 90+ lines).
	if c.tools != nil {
		// Tool-using calls need room for tool rounds before the final answer;
		// MaxSteps=1 would end the turn on the first tool call (empty answer).
		cfg.Tools = c.tools
		cfg.MaxSteps = 4
		cfg.MaxToolSteps = 3
	} else {
		cfg.MaxSteps = 1
	}
	return agentloop.NewReactLoopAgent(cfg, stream, store)
}

// oneTurn runs one turn of the call's session against the provider and
// returns the answer text plus the reasoning produced so far (wake-up
// material when the stream is killed mid-think); usage is accounted even
// on failure paths that received tokens. The attempt is logged to the run
// trace before and after the turn (design §Output: Run log).
func (c *modelCaller) oneTurn(ctx context.Context, ref ModelRef, agent *agentloop.ReactLoopAgent, system, user, sessionID, tag string, seq, attempt int) (string, string, error) {
	c.log.Call(seq, attempt, tag, ref.Model, system, user)
	start := time.Now()
	// Live progress trace: count reasoning/answer chars as deltas arrive,
	// emitting throttled progress events (first delta immediately as proof
	// of life, then at most every 5s). A stream that emits one mark and
	// goes quiet is a zombie — visible mid-call instead of only after the
	// turn event logs at stream end. The active-side tail rides along so
	// the console mirror shows what the model is thinking RIGHT NOW.
	var thinkChars, contentChars int
	var thinkTail, contentTail string
	// Full reasoning text of the attempt: when the stream is killed
	// mid-think, this is the wake-up material for the next attempt
	// (resumeContext) - progress carried across request windows.
	var thinkAll strings.Builder
	var lastProgress time.Time
	firstProgress := true
	result, err := agent.RunTurn(ctx, agentloop.TurnInput{
		SessionID:    sessionID,
		SystemPrompt: system,
		Prompt:       user,
		OnEvent: func(ev agentloop.LoopEvent) {
			switch ev.Kind {
			case agentloop.LoopEventRetry:
				// Engine-internal retries (watchdog fires, empty streams,
				// transport errors inside one turn) used to be invisible:
				// a production run stared at a dead-quiet log for ten
				// minutes while the step waterfall cycled through zombie
				// streams. DSH rule: nothing retries silently.
				c.log.EngineRetry(seq, tag, ev.Code, ev.Message, ev.DelayMs)
				return
			case agentloop.LoopEventStepReset:
				c.log.EngineRetry(seq, tag, "step_reset", "partial content discarded on retry", 0)
				return
			case agentloop.LoopEventThinkingDelta:
				thinkChars += len(ev.Delta)
				thinkAll.WriteString(ev.Delta)
				thinkTail = appendTail(thinkTail, ev.Delta)
			case agentloop.LoopEventTextDelta:
				contentChars += len(ev.Delta)
				contentTail = appendTail(contentTail, ev.Delta)
			default:
				return
			}
			now := time.Now()
			if !firstProgress && now.Sub(lastProgress) < 5*time.Second {
				return
			}
			firstProgress = false
			lastProgress = now
			active, tail := "think", thinkTail
			if contentChars > 0 {
				active, tail = "answer", contentTail
			}
			c.log.Progress(seq, tag, active, thinkChars, contentChars, oneLine(tail, 120))
		},
	})
	var in, out, cacheRead int64
	if result != nil {
		// Account first: a failed turn (rate limit, mid-stream abort) still
		// consumed tokens - executeTurn reports the running totals on its
		// error paths, and skipping them silently skewed the per-seat report.
		in = int64(result.Usage.InputTokens)
		out = int64(result.Usage.OutputTokens)
		cacheRead = int64(result.Usage.CacheReadTokens)
		c.addUsage(tag, in, out, cacheRead)
	}
	answer := ""
	var terr error
	switch {
	case err != nil:
		terr = fmt.Errorf("model call %s: %w", ref.String(), err)
	case result == nil:
		terr = fmt.Errorf("model call %s returned no result", ref.String())
	default:
		answer = strings.TrimSpace(result.Answer)
		if answer == "" {
			terr = &emptyAnswerErr{ref: ref.String()}
		}
	}
	if result != nil {
		c.log.Turn(seq, attempt, tag, ref.Model, result.Thinking, result.Steps,
			result.Retries, string(result.FinishReason), result.ToolCalls)
	}
	c.log.Result(seq, attempt, tag, ref.Model, answer, terr, time.Since(start), in, out, cacheRead)
	return answer, thinkAll.String(), terr
}

// runSeat invokes one seat instance (a seat role staffed by the given
// model ref) and parses its findings JSON. Parse or schema failures are
// recorded and the instance's vote is discarded (fail-closed). The
// comprehension seat's top-level deliverables (paraphrase, blocked claim)
// travel with the findings; other seats return a nil claim.
func runSeat(ctx context.Context, caller *modelCaller, seat SeatName, ref ModelRef, lens, artifact string,
	lint *LintResult, refs *RefReport, lineCount int) ([]Finding, []string, *CompClaim, error) {
	system := seatPrompt(seat, caller.cfg.Language, lens)
	user := seatUserPrompt(artifact, lint, refs)
	// The seat's answer validates inside the same class-weighted budget
	// as its transport (rc.7): an answer that arrives but violates the
	// closed schema is a model formatting failure the next attempt can
	// fix, and the repair context carries the violation back. The old
	// path validated after the budget — a seat died on its first
	// malformed answer (observed: implementer, "no balanced JSON";
	// completeness, trailing bracket).
	answer, err := caller.askValidated(ctx, ref, system, user, string(seat),
		func(a string) error {
			_, _, _, perr := parseFindingsStrict(a, string(seat), lineCount)
			return perr
		})
	if err != nil {
		// Budget spent on validation failures: salvage what the answer
		// does contain (the lenient parse drops the invalid findings and
		// keeps the valid ones) before giving up the seat's vote.
		var verr *validateAnswerErr
		if errors.As(err, &verr) && answer != "" {
			caller.recordError("seat %s: %v; salvaging valid findings", seat, err)
			return parseFindings(answer, string(seat), lineCount)
		}
		return nil, nil, nil, err
	}
	findings, warnings, claim, err := parseFindings(answer, string(seat), lineCount)
	if err != nil {
		return nil, warnings, nil, err
	}
	return findings, warnings, claim, nil
}

// parseFindings decodes and validates a seat answer. Individual invalid
// findings are skipped and reported as warnings; a fully unparseable answer
// is an error (the seat's vote is discarded upstream). The comprehension
// seat's top-level deliverables travel alongside the findings; other seats
// return a nil claim.
func parseFindings(answer, seat string, lineCount int) ([]Finding, []string, *CompClaim, error) {
	return parseFindingsMode(answer, seat, lineCount, false)
}

// parseFindingsStrict is parseFindings with the closed schema enforced on
// the whole answer: any invalid finding fails the parse instead of being
// dropped. It exists so the retry budget can carry the contract violation
// back to the model (rc.7); callers fall back to the lenient parse only
// after the budget is spent.
func parseFindingsStrict(answer, seat string, lineCount int) ([]Finding, []string, *CompClaim, error) {
	return parseFindingsMode(answer, seat, lineCount, true)
}

func parseFindingsMode(answer, seat string, lineCount int, strict bool) ([]Finding, []string, *CompClaim, error) {
	raw, err := extractJSON(answer)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("seat %s: %w", seat, err)
	}
	var parsed struct {
		Findings      *[]Finding `json:"findings"`
		Paraphrase    string     `json:"paraphrase"`
		Blocked       bool       `json:"blocked"`
		BlockedReason string     `json:"blocked_reason"`
	}
	if err := decodeLenient(raw, &parsed); err != nil {
		return nil, nil, nil, fmt.Errorf("seat %s: %w", seat, err)
	}
	// A missing findings key is malformed, not "clean": extractJSON may
	// return a balanced INNER object of a truncated answer, and decoding
	// that into the wrapper silently yields zero findings. Error here so
	// the repair-context retry can fix the shape.
	if parsed.Findings == nil {
		return nil, nil, nil, fmt.Errorf("seat %s: answer JSON has no findings array", seat)
	}
	var out []Finding
	var warnings []string
	var claim *CompClaim
	// The paraphrase and the blocked claim are comprehension-seat
	// deliverables: another seat writing them is dropped here, not only
	// omitted in the prompt.
	if seat == string(SeatComprehension) {
		claim = &CompClaim{
			Paraphrase: strings.TrimSpace(parsed.Paraphrase),
			Blocked:    parsed.Blocked,
			Reason:     strings.TrimSpace(parsed.BlockedReason),
		}
	}
	for i, f := range *parsed.Findings {
		f.Seat = seat
		// Seats may claim at most quoted evidence: mechanical and reproduced
		// are reserved for code gates (lint, refs, probe). A seat writing
		// "mechanical" is claiming the chairman's authority — cap it
		// (design §13.3; a seat cannot auto-confirm itself).
		if f.Evidence.Rank() > EvidenceQuoted.Rank() {
			f.Evidence = EvidenceQuoted
		}
		if err := validateFinding(&f, lineCount); err != nil {
			if strict {
				return nil, nil, nil, fmt.Errorf("finding %d: %w", i, err)
			}
			warnings = append(warnings, fmt.Sprintf("seat %s finding %d dropped: %v", seat, i, err))
			continue
		}
		// §13.4: a MAJOR finding needs a quote and a concrete failure
		// scenario; without them it is at most MINOR — enforced here, not
		// only in the prompt.
		if f.Severity == SeverityMajor && (strings.TrimSpace(f.Quote) == "" || strings.TrimSpace(f.FailureScenario) == "") {
			f.Severity = SeverityMinor
			warnings = append(warnings, fmt.Sprintf(
				"seat %s finding %d downgraded to MINOR: MAJOR requires a quote and a failure_scenario", seat, i))
		}
		f.ID = ""
		out = append(out, f)
	}
	return out, warnings, claim, nil
}
