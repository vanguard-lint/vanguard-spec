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
	return &modelCaller{cfg: c.cfg, tools: tools, st: c.st, judgeLens: c.judgeLens, sweepDelay: c.sweepDelay}
}

// addUsage accounts one call under the sink lock, per tag (seat/probe/judge).
func (c *modelCaller) addUsage(tag string, in, out int64) {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	c.st.usage.Add(in, out)
	if c.st.usageByTag == nil {
		c.st.usageByTag = map[string]UsageEntry{}
	}
	e := c.st.usageByTag[tag]
	e.Calls++
	e.InputTokens += in
	e.OutputTokens += out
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
	budget := otherAttempts
	for attempt := 0; attempt < budget; attempt++ {
		sessionID := fmt.Sprintf("scout-%s-%d", sessionTag, seq)
		if attempt > 0 {
			sessionID += "-retry"
		}
		answer, err := c.oneTurn(ctx, ref, prov, key, system, user, sessionID, sessionTag)
		if err == nil && validate != nil {
			err = validate(answer)
		}
		if err == nil {
			return answer, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return "", err
		}
		switch {
		case isRateLimitErr(err):
			// Capacity failure: extend the budget once and keep riding
			// the storm — later attempts are what the wide budget is
			// for, whatever errors the pool interleaves into it.
			budget = rateLimitAttempts
		case isEmptyErr(err):
			// An empty answer spends tokens and is not cured by
			// waiting: never extend for it.
			if attempt+1 >= emptyAttempts {
				return "", lastErr
			}
		default:
			if attempt+1 >= otherAttempts && budget < rateLimitAttempts {
				return "", lastErr
			}
		}
		if attempt < budget-1 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(retryDelay(err, attempt)):
			}
		}
	}
	return "", lastErr
}

// retryDelay decides how long to wait before the next attempt: honor a
// provider-stated rate-limit reset window (a fixed 300ms retry would die
// inside the window), back off rising for empty answers, and keep the
// base delay for everything else. The reset wait is capped so a
// pathological reset value cannot stall a run.
// Attempt budgets per failure class. A rate-limited request is rejected
// before any token is spent, so retrying it is cheap in tokens and only
// costs wall clock; the shared pool's red windows run for minutes, which
// is why the wide budget is measured in tens of attempts. Everything else
// keeps the tight budget.
const (
	rateLimitAttempts = 25
	emptyAttempts     = 3
	otherAttempts     = 3
)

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
	var empty *emptyAnswerErr
	if errors.As(err, &empty) {
		return time.Duration(attempt+1) * time.Second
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

// oneTurn executes exactly one RunTurn against the provider and returns the
// answer text; usage is accounted even on failure paths that received tokens.
func (c *modelCaller) oneTurn(ctx context.Context, ref ModelRef, prov *ProviderConfig, key, system, user, sessionID, tag string) (string, error) {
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
	// Reasoning models spend output budget before the JSON answer; 4096
	// truncates mid-JSON (GLM-5.3-Flash via 9Router) and 8192 consumes the
	// whole budget on thinking alone (MiniMax-M3), returning an empty
	// content with ~8k reasoning tokens spent.
	cfg.MaxTokens = 16384
	if c.tools != nil {
		// Tool-using calls need room for tool rounds before the final answer;
		// MaxSteps=1 would end the turn on the first tool call (empty answer).
		cfg.Tools = c.tools
		cfg.MaxSteps = 4
		cfg.MaxToolSteps = 3
	} else {
		cfg.MaxSteps = 1
	}

	agent := agentloop.NewReactLoopAgent(cfg, stream, store)
	result, err := agent.RunTurn(ctx, agentloop.TurnInput{
		SessionID:    sessionID,
		SystemPrompt: system,
		Prompt:       user,
	})
	if result != nil {
		// Account first: a failed turn (rate limit, mid-stream abort) still
		// consumed tokens — executeTurn reports the running totals on its
		// error paths, and skipping them silently skewed the per-seat report.
		c.addUsage(tag, int64(result.Usage.InputTokens), int64(result.Usage.OutputTokens))
	}
	if err != nil {
		return "", fmt.Errorf("model call %s: %w", ref.String(), err)
	}
	if result == nil {
		return "", fmt.Errorf("model call %s returned no result", ref.String())
	}
	answer := strings.TrimSpace(result.Answer)
	if answer == "" {
		return "", &emptyAnswerErr{ref: ref.String()}
	}
	return answer, nil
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
	answer, err := caller.ask(ctx, ref, system, user, string(seat))
	if err != nil {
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
	raw, err := extractJSON(answer)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("seat %s: %w", seat, err)
	}
	var parsed struct {
		Findings      []Finding `json:"findings"`
		Paraphrase    string    `json:"paraphrase"`
		Blocked       bool      `json:"blocked"`
		BlockedReason string    `json:"blocked_reason"`
	}
	if err := decodeLenient(raw, &parsed); err != nil {
		return nil, nil, nil, fmt.Errorf("seat %s: %w", seat, err)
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
	for i, f := range parsed.Findings {
		f.Seat = seat
		// Seats may claim at most quoted evidence: mechanical and reproduced
		// are reserved for code gates (lint, refs, probe). A seat writing
		// "mechanical" is claiming the chairman's authority — cap it
		// (design §13.3; a seat cannot auto-confirm itself).
		if f.Evidence.Rank() > EvidenceQuoted.Rank() {
			f.Evidence = EvidenceQuoted
		}
		if err := validateFinding(&f, lineCount); err != nil {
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
