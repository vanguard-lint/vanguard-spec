package agentloop

import (
	"context"
	"testing"
	"time"
)

// WaitIdle must return immediately for an idle agent, and only after the
// running phase clears for a busy one — the guarantee ResetSession relies on
// before deleting the session store.
func TestWaitIdle(t *testing.T) {
	a := NewReactLoopAgent(DefaultAgentConfig(), nil, nil)

	// Idle: returns at once.
	done := make(chan struct{})
	go func() { a.WaitIdle(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("WaitIdle blocked on an idle agent")
	}

	// Busy: blocks until the phase clears.
	a.mu.Lock()
	a.phase = PhaseRunning
	a.mu.Unlock()
	go func() {
		time.Sleep(50 * time.Millisecond)
		a.mu.Lock()
		a.phase = PhaseIdle
		a.mu.Unlock()
	}()
	done2 := make(chan struct{})
	go func() { a.WaitIdle(context.Background()); close(done2) }()
	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("WaitIdle did not return after the phase cleared")
	}

	// Cancelled context: bounded, never hangs.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.mu.Lock()
	a.phase = PhaseRunning
	a.mu.Unlock()
	done3 := make(chan struct{})
	go func() { a.WaitIdle(ctx); close(done3) }()
	select {
	case <-done3:
	case <-time.After(time.Second):
		t.Fatal("WaitIdle ignored the cancelled context")
	}
}
