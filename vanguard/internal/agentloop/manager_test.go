package agentloop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// queueGateStreamer satisfies LLMStreamer so RunTurn passes its configured
// gate and reaches the idle-queue; StreamAttempt must never fire in these
// tests (the turn never starts).
type queueGateStreamer struct{}

func (queueGateStreamer) Configured() bool     { return true }
func (queueGateStreamer) ProviderName() string { return "gate" }
func (queueGateStreamer) ModelName() string    { return "gate-model" }
func (queueGateStreamer) StreamAttempt(ctx context.Context, req StreamRequest) StreamAttemptResult {
	// Non-retryable: the second test lets the turn actually start, and a
	// retryable code would park it in the retry waterfall past the timeout.
	return StreamAttemptResult{Error: &LlmError{Code: ErrCodeInvalidCredential, Message: "must not be called"}}
}

// Regression (bug sweep F6/F7): a turn queued behind a running one must be
// REJECTED — not executed — when ResetSession lands in between. Running it
// would load the just-deleted session, execute, and resurrect the deleted
// conversation with its final persist.
func TestQueuedTurnRejectedAfterReset(t *testing.T) {
	store := NewMemorySessionStore()
	a := NewReactLoopAgent(DefaultAgentConfig(), queueGateStreamer{}, store)

	// Simulate a running turn: the queue slot is held.
	a.mu.Lock()
	a.phase = PhaseRunning
	a.mu.Unlock()

	type result struct {
		err error
	}
	done := make(chan result, 1)
	go func() {
		_, err := a.RunTurn(context.Background(), TurnInput{SessionID: "s1", Prompt: "queued prompt"})
		done <- result{err}
	}()

	// Give RunTurn time to reach the idle wait, then simulate what
	// ResetSession does: cancel, epoch bump, then the turn unwinds to idle.
	time.Sleep(50 * time.Millisecond)
	a.mu.Lock()
	a.epoch++
	a.phase = PhaseIdle
	a.idleCond.Broadcast()
	a.mu.Unlock()

	select {
	case r := <-done:
		var llmErr *LlmError
		if !errors.As(r.err, &llmErr) || llmErr.Code != ErrCodeAborted ||
			!strings.Contains(llmErr.Message, "reset") {
			t.Fatalf("queued turn must be rejected as aborted/reset, got: %v", r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued turn neither rejected nor returned")
	}

	// The rejected turn must not have touched the store.
	sess, err := store.Load(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if sess != nil {
		t.Fatalf("rejected turn must not create a session, got %d events", sess.Len())
	}
}

// A turn queued behind a NORMAL finish (no reset) still runs.
func TestQueuedTurnRunsWhenNoReset(t *testing.T) {
	a := NewReactLoopAgent(DefaultAgentConfig(), queueGateStreamer{}, nil)
	a.mu.Lock()
	a.phase = PhaseRunning
	a.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		_, err := a.RunTurn(context.Background(), TurnInput{SessionID: "s2", Prompt: "queued prompt"})
		done <- err
	}()

	time.Sleep(50 * time.Millisecond)
	a.mu.Lock()
	a.phase = PhaseIdle
	a.idleCond.Broadcast()
	a.mu.Unlock()

	select {
	case err := <-done:
		// The streamer stub returns a SERVER error once the turn starts —
		// anything except the reset-abort rejection is fine here.
		var llmErr *LlmError
		if errors.As(err, &llmErr) && strings.Contains(llmErr.Message, "reset") {
			t.Fatalf("queued turn must run when no reset happened, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued turn neither ran nor returned")
	}
}

// Regression (bug sweep): the agents map only shrank via ResetSession, so
// a long-running host leaked one agent per session forever. A turn's lease
// must evict the idle agent after it releases.
func TestManagerEvictsIdleAgentAfterAsk(t *testing.T) {
	m := NewAgentManager(DefaultAgentConfig(), queueGateStreamer{}, NewMemorySessionStore())
	// The stub fails the turn immediately, but the lease mechanics are the
	// same: acquire → turn → release → evict-if-idle.
	if _, err := m.Ask(context.Background(), TurnInput{SessionID: "evict-sess", Prompt: "one"}, false); err == nil {
		t.Fatal("stub streamer must fail the turn (precondition)")
	}
	m.mu.Lock()
	_, alive := m.agents["evict-sess"]
	leases := len(m.leases)
	m.mu.Unlock()
	if alive {
		t.Fatal("idle agent must be evicted after its last lease releases")
	}
	if leases != 0 {
		t.Fatalf("no lease may outlive its release, got %d", leases)
	}
}

// Concurrent holders share the session's agent; eviction happens only
// after the LAST holder releases.
func TestManagerLeaseRefCounting(t *testing.T) {
	m := NewAgentManager(DefaultAgentConfig(), queueGateStreamer{}, NewMemorySessionStore())
	ag, release1 := m.acquireAgent("lease-sess")
	ag2, release2 := m.acquireAgent("lease-sess")
	if ag2 != ag {
		t.Fatal("concurrent holders must share the session's agent")
	}
	m.mu.Lock()
	l := m.leases[ag]
	m.mu.Unlock()
	if l == nil || l.holders != 2 {
		t.Fatalf("two holders must refcount to 2, got %+v", l)
	}
	release1()
	m.mu.Lock()
	_, alive := m.agents["lease-sess"]
	m.mu.Unlock()
	if !alive {
		t.Fatal("agent must stay registered while another holder is active")
	}
	release2()
	m.mu.Lock()
	_, alive = m.agents["lease-sess"]
	m.mu.Unlock()
	if alive {
		t.Fatal("agent must be evicted after the last holder releases")
	}
}

// A mid-turn agent (phase != idle) is not evicted on release: a queued
// turn keeps its agent.
func TestManagerLeaseKeepsBusyAgent(t *testing.T) {
	m := NewAgentManager(DefaultAgentConfig(), queueGateStreamer{}, NewMemorySessionStore())
	ag, release := m.acquireAgent("busy-sess")
	ag.mu.Lock()
	ag.phase = PhaseRunning // simulate a turn still executing
	ag.mu.Unlock()
	release()
	m.mu.Lock()
	_, alive := m.agents["busy-sess"]
	m.mu.Unlock()
	if !alive {
		t.Fatal("a busy agent must not be evicted by a release")
	}
	// Let it settle idle again so the test leaves no goroutine surprises.
	ag.mu.Lock()
	ag.phase = PhaseIdle
	ag.idleCond.Broadcast()
	ag.mu.Unlock()
}
