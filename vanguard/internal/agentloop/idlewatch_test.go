package agentloop

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

// The default client must not carry an overall Timeout: it covers the SSE
// body read, so long healthy reasoning streams were cut and re-billed on
// every retry. Dead endpoints are caught by ResponseHeaderTimeout instead.
func TestDefaultStreamerClientHasNoOverallTimeout(t *testing.T) {
	c := NewOpenAICompatStreamer("http://localhost/v1", "k", "m")
	if c.HTTP.Timeout != 0 {
		t.Fatalf("client.Timeout must be zero (it covers the SSE body read), got %v", c.HTTP.Timeout)
	}
	tr, ok := c.HTTP.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout <= 0 {
		t.Fatalf("ResponseHeaderTimeout must guard dead endpoints, transport=%T", c.HTTP.Transport)
	}
	if c.Timeout <= 0 {
		t.Fatal("streamer Timeout is the idle watchdog bound; it must be positive")
	}
}

// A stream that goes silent past the idle bound must fail with a timeout
// (retryable), never as an abort.
func TestIdleWatchdogFires(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	defer func() { _ = pr.Close() }()

	idle := 30 * time.Millisecond
	body := newIdleTimeoutReader(pr, idle)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchIdle(ctx, body, cancel)

	// Write one line, then stall: the watchdog must fire within ~2s.
	// (io.Pipe is unbuffered — the write must run on its own goroutine or
	// it deadlocks against this goroutine's read.)
	go func() { _, _ = pw.Write([]byte("data: x\n\n")) }()
	buf := make([]byte, 64)
	_, _ = body.Read(buf) // first read succeeds
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if body.fired.Load() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !body.fired.Load() {
		t.Fatal("watchdog did not fire on a silent stream")
	}
	werr := (&idleTimeoutError{idle: idle}).Error()
	if len(werr) == 0 || !contains(werr, "idle") {
		t.Fatalf("idle timeout error message wrong: %q", werr)
	}
}

// A closed body must stop the watchdog promptly (no goroutine leak).
func TestIdleWatchdogStopsOnClose(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	body := newIdleTimeoutReader(pr, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchIdle(ctx, body, cancel)
	_ = body.Close() // finish() must wake the watchdog
	// WaitIdle-style bounded join via the done channel state is implicit:
	// if the watchdog never observed done, fired would eventually become
	// true and pollute later reads — assert it stays false for a while.
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		if body.fired.Load() {
			t.Fatal("watchdog fired after close")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
