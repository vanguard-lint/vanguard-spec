package agentloop

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A zombie stream keeps the transport alive (keep-alive comments) while
// producing no answer payload: the router serves the SSE head and one
// role-only delta, then dribbles bytes forever. The idle watchdog must
// measure SEMANTIC progress - parsed deltas with real payload - not raw
// bytes, or the zombie pins the attempt for minutes before dying empty
// (observed: 14m23s stream, think_len=2). Ported from DSH idleWatchdog:
// the timer arms between iterator values; transport activity that yields
// no parsed event never counts as progress.
func TestIdleWatchdogReapsZombieStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(80 * time.Millisecond):
				_, _ = w.Write([]byte(": keep-alive\n\n"))
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
		}
	}))
	defer srv.Close()

	c := NewOpenAICompatStreamer(srv.URL, "k", "m")
	c.Timeout = 250 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan StreamAttemptResult, 1)
	go func() {
		done <- c.StreamAttempt(ctx, StreamRequest{Model: "m", Messages: []Message{TextMessage(RoleUser, "hi")}})
	}()
	select {
	case res := <-done:
		if res.Error == nil {
			t.Fatalf("zombie stream must surface an error, got finish=%v", res.FinishReason)
		}
		if !contains(res.Error.Error(), "idle") {
			t.Fatalf("zombie stream must fail as an idle timeout, got: %v", res.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("zombie stream was not reaped: watchdog counts raw bytes as progress")
	}
}

// The inverse contract: semantic progress spaced wider than nothing keeps a
// stream alive. Real deltas (content) arriving inside the idle bound must
// keep resetting the watchdog - only payload-free transport bytes lose it.
func TestSemanticProgressKeepsStreamAlive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f, _ := w.(http.Flusher)
		for i := 0; i < 10; i++ {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"chunk %d\"}}]}\n\n", i)
			if f != nil {
				f.Flush()
			}
			time.Sleep(60 * time.Millisecond)
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\n"))
		if f != nil {
			f.Flush()
		}
	}))
	defer srv.Close()

	c := NewOpenAICompatStreamer(srv.URL, "k", "m")
	c.Timeout = 250 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	res := c.StreamAttempt(ctx, StreamRequest{Model: "m", Messages: []Message{TextMessage(RoleUser, "hi")}})
	if res.Error != nil {
		t.Fatalf("healthy spaced deltas must complete, got: %v", res.Error)
	}
	if res.FinishReason != FinishCompleted {
		t.Fatalf("expected completion, got %v", res.FinishReason)
	}
}
