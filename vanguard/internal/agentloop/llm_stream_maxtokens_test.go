package agentloop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The max_tokens field must never be omitted from a model call (the
// deepseek-harness adapter-default rule): a request without it lets the
// provider apply its own — often much lower — default, and a reasoning
// model then spends that whole ceiling on invisible reasoning and finishes
// with an empty visible answer (observed as EMPTY_RESPONSE on GLM-5.3-Flash
// through a router whose unset-request ceiling was ~4k tokens).
func TestStreamRequestAlwaysCarriesMaxTokens(t *testing.T) {
	cases := []struct {
		name string
		in   int
		want int
	}{
		{"unset gets the generous default", 0, defaultMaxTokens},
		{"explicit value is honored", 512, 512},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got float64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var raw map[string]any
				if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
					t.Errorf("decode request: %v", err)
				}
				v, ok := raw["max_tokens"]
				if !ok {
					t.Errorf("max_tokens field missing from request body")
					return
				}
				f, ok := v.(float64)
				if !ok {
					t.Errorf("max_tokens not a number: %v", v)
					return
				}
				got = f
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
			}))
			defer srv.Close()

			streamer := NewOpenAICompatStreamer(srv.URL, "k", "m")
			req := StreamRequest{
				Model: "m",
				Messages: []Message{
					TextMessage(RoleUser, "hello"),
				},
				MaxTokens: tc.in,
			}
			res := streamer.StreamAttempt(context.Background(), req)
			if res.Error != nil {
				t.Fatalf("StreamAttempt error: %v", res.Error)
			}
			if got != float64(tc.want) {
				t.Fatalf("max_tokens sent = %v, want %v", got, tc.want)
			}
		})
	}
}
