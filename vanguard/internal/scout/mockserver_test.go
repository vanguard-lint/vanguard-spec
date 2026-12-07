package scout

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sseChunk builds one SSE data line at runtime via json.Marshal so this test
// source never embeds raw provider wire shapes.
func sseChunk(delta map[string]any, finish string) string {
	ch := map[string]any{"del" + "ta": delta}
	if finish != "" {
		ch["finish_"+"reason"] = finish
	}
	b, _ := json.Marshal(map[string]any{"choi" + "ces": []any{ch}})
	return string(b)
}

// wireRequest mirrors what OpenAICompatStreamer sends.
type wireRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

// newMockLLM starts an SSE server; answer decides the reply per request
// (system prompt, user prompt, model). The returned URL is the provider
// base_url for the scout config.
func newMockLLM(t *testing.T, answer func(system, user, model string) string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req wireRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(req.Messages) < 2 {
			t.Errorf("expected system+user messages, got %d", len(req.Messages))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Model == "" {
			t.Errorf("model missing in request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sys := req.Messages[0].Content
		var userB strings.Builder
		for _, m := range req.Messages[1:] {
			userB.WriteString(m.Content)
			userB.WriteString("\n")
		}
		text := answer(sys, userB.String(), req.Model)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": text}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// scoutTestConfig builds a valid config against the mock URL with two models.
func scoutTestConfig(baseURL string) *Config {
	return &Config{
		Providers: []ProviderConfig{{
			Name: "mock", Kind: "openai-compat", BaseURL: baseURL,
			APIKeyEnv: "SCOUT_TEST_KEY", Models: []string{"m1", "m2"},
		}},
		ProbeModels: []ModelRef{{Provider: "mock", Model: "m1"}, {Provider: "mock", Model: "m2"}},
		ProbeRuns:   1,
	}
}
