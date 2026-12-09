package agentloop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// An empty stream completion (the degraded router mode: finish=stop, no
// content, no reasoning) must surface as classified EMPTY_RESPONSE from
// exactly ONE wire request. The removed non-stream fallback re-issued the
// request with stream=false and waited for response headers that arrive
// only after the whole generation — a router that accepted the connection
// and never responded held each attempt blind for the full timeout, twice
// in one production run, invisible to every observer (DSH lesson: one
// transport, every retry owned by the caller's visible retry policy).
func TestEmptyStreamSurfacesEMPTYResponseSingleRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		if s, ok := raw["stream"].(bool); ok && !s {
			t.Errorf("second transport detected: stream=false request must not exist")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseEmptyCompletion))
	}))
	defer srv.Close()

	streamer := NewOpenAICompatStreamer(srv.URL, "k", "m")
	req := StreamRequest{Model: "m", Messages: []Message{TextMessage(RoleUser, "hello")}}
	res := streamer.StreamAttempt(context.Background(), req)
	if res.Error == nil || res.Error.Code != ErrCodeEmptyResponse {
		t.Fatalf("empty stream must surface classified EMPTY_RESPONSE, got %+v", res.Error)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("empty stream must not re-issue in-attempt, got %d calls", got)
	}
}

var sseEmptyCompletion = strings.Join([]string{
	`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
	``,
	``,
	sseDone,
	``,
	``,
}, nl)

var sseDone = strings.Join([]string{
	`data: [`,
	`DONE]`,
}, nl)

// nl is the SSE line separator, spelled via a var so no test literal
// carries escape sequences (provider streams mangle escaped quotes).
var nl = string(rune(10))

// No error class re-issues inside an attempt: empty, transport, and HTTP
// failures all flow to the caller's retry policy untouched. The stream
// attempt is one wire request, always.
func TestStreamAttemptNeverReissuesInAttempt(t *testing.T) {
	cases := []struct {
		name    string
		respond func(w http.ResponseWriter, calls int32)
	}{
		{
			name: "empty completion",
			respond: func(w http.ResponseWriter, _ int32) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(sseEmptyCompletion))
			},
		},
		{
			name: "http 503",
			respond: func(w http.ResponseWriter, _ int32) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"overloaded"}}`))
			},
		},
		{
			name: "http 429 rate limit",
			respond: func(w http.ResponseWriter, _ int32) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`[500 status=500] RATE_LIMIT Remaining: -931471 (reset after 0s)`))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tc.respond(w, calls.Add(1))
			}))
			defer srv.Close()

			streamer := NewOpenAICompatStreamer(srv.URL, "k", "m")
			req := StreamRequest{Model: "m", Messages: []Message{TextMessage(RoleUser, "hello")}}
			res := streamer.StreamAttempt(context.Background(), req)
			if res.Error == nil {
				t.Fatalf("expected the classified error, got none")
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("retry policy belongs to the caller: got %d calls inside one attempt", got)
			}
		})
	}
}
