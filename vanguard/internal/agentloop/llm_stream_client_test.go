package agentloop

import (
	"net/http"
	"testing"
	"time"
)

// A zero-value streamer (HTTP nil) must get the same no-overall-timeout
// client the constructor builds: http.Client.Timeout spans the entire
// request including the SSE body read, so the old fallback's 120s cap
// amputated long reasoning streams that the constructor had deliberately
// un-capped (bug sweep).
func TestFallbackStreamClientHasNoOverallTimeout(t *testing.T) {
	s := &OpenAICompatStreamer{}
	if s.HTTP != nil {
		t.Fatal("precondition: zero-value streamer must have a nil HTTP client")
	}
	cl := fallbackStreamClient()
	if cl.Timeout != 0 {
		t.Fatalf("fallback client must carry no overall timeout, got %v", cl.Timeout)
	}
	tr, ok := cl.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("fallback transport must be *http.Transport, got %#v", cl.Transport)
	}
	if tr.ResponseHeaderTimeout != 120*time.Second {
		t.Fatalf("fallback transport must keep the 120s response-header bound, got %v", tr.ResponseHeaderTimeout)
	}
}

// The constructor's client keeps its contract: no overall timeout, idle
// watchdog bound unchanged.
func TestConstructorClientHasNoOverallTimeout(t *testing.T) {
	s := NewOpenAICompatStreamer("http://127.0.0.1:1/v1", "k", "m")
	if s.HTTP.Timeout != 0 {
		t.Fatalf("constructor client must have no overall timeout, got %v", s.HTTP.Timeout)
	}
	if s.Timeout != 120*time.Second {
		t.Fatalf("idle watchdog bound must stay 120s, got %v", s.Timeout)
	}
	tr, ok := s.HTTP.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout != 120*time.Second {
		t.Fatalf("constructor transport must keep the response-header bound, got %#v", s.HTTP.Transport)
	}
}
