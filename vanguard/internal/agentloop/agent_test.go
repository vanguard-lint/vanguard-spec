package agentloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testFastConfig() AgentConfig {
	cfg := DefaultAgentConfig()
	cfg.Retry.InitialDelay = 5 * time.Millisecond
	cfg.Retry.MaxDelay = 20 * time.Millisecond
	cfg.Retry.JitterRatio = 0
	cfg.Retry.MaxRetries = 4
	return cfg
}

func TestSSEStreamingNoToolsWithGLMThinking(t *testing.T) {
	var sawToolsField atomic.Bool
	var authHeader atomic.Value
	var reqCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		authHeader.Store(r.Header.Get("Authorization"))

		var rawMap map[string]any
		if err := json.NewDecoder(r.Body).Decode(&rawMap); err != nil {
			t.Fatalf("decode request JSON: %v", err)
		}
		if _, hasTools := rawMap["tools"]; hasTools {
			sawToolsField.Store(true)
		}
		if _, hasToolChoice := rawMap["tool_choice"]; hasToolChoice {
			sawToolsField.Store(true)
		}
		if rawMap["model"] != "netmind/zai-org/GLM-5.3-Flash" {
			t.Fatalf("expected GLM-5.3-Flash model, got %v", rawMap["model"])
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"delta":{"reasoning_content":"Phân tích nguồn [M1]..."}}]}`,
			`{"choices":[{"delta":{"content":"Xin chào Minh, "}}]}`,
			`{"choices":[{"delta":{"content":"em nên ôn [M1] Đệ quy trước."},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":45,"total_tokens":165,"completion_tokens_details":{"reasoning_tokens":20},"prompt_tokens_details":{"cached_tokens":64}}}`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	streamer := NewOpenAICompatStreamer(srv.URL, "sk-test-key", "netmind/zai-org/GLM-5.3-Flash")
	store := NewMemorySessionStore()
	mgr := NewAgentManager(testFastConfig(), streamer, store)

	res, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:      "student:sv-minh:course-dsa",
		SystemPrompt:   "Bạn là trợ giảng AI.",
		RuntimeContext: "[M1] Điểm yếu ở Đệ quy.",
		Prompt:         "Mình nên ôn gì tiếp theo?",
	}, false)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if sawToolsField.Load() {
		t.Fatal("request body illegally included tools/tool_choice in no-tools agent loop")
	}
	if authHeader.Load() != "Bearer sk-test-key" {
		t.Fatalf("unexpected auth header: %v", authHeader.Load())
	}
	if res.Answer != "Xin chào Minh, em nên ôn [M1] Đệ quy trước." {
		t.Fatalf("unexpected answer: %q", res.Answer)
	}
	if res.Thinking != "Phân tích nguồn [M1]..." {
		t.Fatalf("expected reasoning_content captured separately, got %q", res.Thinking)
	}
	if res.Usage.InputTokens != 120 || res.Usage.ReasoningTokens != 20 {
		t.Fatalf("unexpected token usage: %+v", res.Usage)
	}
	if res.Usage.CacheReadTokens != 64 {
		t.Fatalf("cached input tokens must surface in usage, got %+v", res.Usage)
	}
	if res.Retries != 0 || res.Steps != 1 {
		t.Fatalf("unexpected counts: steps=%d retries=%d", res.Steps, res.Retries)
	}
}

func TestRetryWaterfallTransientAndEmptyResponse(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		switch n {
		case 1:
			w.Header().Set("Retry-After", "0.01")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit hit"}}`))
		case 2:
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream temporary failure"}}`))
		case 3:
			// Degenerate EMPTY_RESPONSE (stop with empty text) must trigger retry.
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Đã phục hồi sau retry!\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}
	}))
	defer srv.Close()

	store := NewMemorySessionStore()
	mgr := NewAgentManager(testFastConfig(), NewOpenAICompatStreamer(srv.URL, "sk-key", "netmind/zai-org/GLM-5.3-Flash"), store)

	res, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:    "retry-session",
		SystemPrompt: "System",
		Prompt:       "Test retry waterfall",
	}, false)
	if err != nil {
		t.Fatalf("expected retry waterfall to succeed on attempt 4, got: %v", err)
	}
	if res.Retries != 3 || res.Answer != "Đã phục hồi sau retry!" {
		t.Fatalf("unexpected retry outcome: retries=%d answer=%q", res.Retries, res.Answer)
	}

	sess, err := store.Load(context.Background(), "retry-session")
	if err != nil || sess == nil {
		t.Fatalf("load persisted session failed: %v", err)
	}
	retryEvCount := 0
	attemptEvCount := 0
	for _, ev := range sess.Events() {
		if ev.Type == EventLLMRetry {
			retryEvCount++
		}
		if ev.Type == EventAssistantAttempt {
			attemptEvCount++
		}
	}
	if retryEvCount != 3 || attemptEvCount != 4 {
		t.Fatalf("expected 3 llm/retry and 4 assistant/attempt events, got %d / %d", retryEvCount, attemptEvCount)
	}
}

func TestSystemPromptAndRuntimeContextDeduplication(t *testing.T) {
	var seenMsgs [][]wireChatMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body wireChatRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		seenMsgs = append(seenMsgs, body.Messages)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Trả lời lượt %d\"},\"finish_reason\":\"stop\"}]}\n\n", len(seenMsgs))
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	store := NewMemorySessionStore()
	mgr := NewAgentManager(testFastConfig(), NewOpenAICompatStreamer(srv.URL, "sk-key", "netmind/zai-org/GLM-5.3-Flash"), store)

	// Turn 1: establishes system prompt + runtime context A
	if _, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:      "dedup-sess",
		SystemPrompt:   "Static system prompt",
		RuntimeContext: "Runtime context v1",
		Prompt:         "Câu hỏi 1",
	}, false); err != nil {
		t.Fatal(err)
	}

	// Turn 2: identical system prompt and identical runtime context -> neither re-appended!
	if _, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:      "dedup-sess",
		SystemPrompt:   "Static system prompt",
		RuntimeContext: "Runtime context v1",
		Prompt:         "Câu hỏi 2",
	}, false); err != nil {
		t.Fatal(err)
	}

	// Turn 3: changed runtime context -> new runtime context appended
	if _, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:      "dedup-sess",
		SystemPrompt:   "Static system prompt",
		RuntimeContext: "Runtime context v2",
		Prompt:         "Câu hỏi 3",
	}, false); err != nil {
		t.Fatal(err)
	}

	sess, _ := store.Load(context.Background(), "dedup-sess")
	sysCount, rtCount := 0, 0
	for _, n := range sess.SurfaceMessages() {
		if n.Type == EventSystemMessage {
			sysCount++
		}
		if n.Data.IsRuntimeContext {
			rtCount++
		}
	}
	if sysCount != 1 {
		t.Fatalf("expected exactly 1 system/message on surface, got %d", sysCount)
	}
	if rtCount != 2 {
		t.Fatalf("expected exactly 2 runtime-context messages (deduplicated turn 2), got %d", rtCount)
	}
	if len(seenMsgs[1]) != 4 { // system, runtime v1, user 1, assistant 1? plus user 2 => 5!
		// Wait: turn 1 = [sys, rt1, u1], turn 2 = [sys, rt1, u1, a1, u2] (5 messages)
		if len(seenMsgs[1]) != 5 {
			t.Fatalf("expected 5 wire messages in turn 2, got %d: %+v", len(seenMsgs[1]), seenMsgs[1])
		}
	}
}

func TestUIContextIndependentReconciliation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	store := NewMemorySessionStore()
	mgr := NewAgentManager(testFastConfig(), NewOpenAICompatStreamer(srv.URL, "sk-key", "netmind/zai-org/GLM-5.3-Flash"), store)

	// Turn 1: runtime A + ui 1
	if _, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:      "ui-ctx-sess",
		SystemPrompt:   "Sys",
		RuntimeContext: "Runtime A",
		UIContext:      "Tab Quiz Q1",
		Prompt:         "Q1?",
	}, false); err != nil {
		t.Fatal(err)
	}
	// Turn 2: same runtime A, changed ui 2 -> Runtime A is NOT re-appended!
	if _, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:      "ui-ctx-sess",
		SystemPrompt:   "Sys",
		RuntimeContext: "Runtime A",
		UIContext:      "Tab Quiz Q2",
		Prompt:         "Q2?",
	}, false); err != nil {
		t.Fatal(err)
	}
	// Turn 3: same runtime A, same ui 2 -> neither is appended!
	if _, err := mgr.Ask(context.Background(), TurnInput{
		SessionID:      "ui-ctx-sess",
		SystemPrompt:   "Sys",
		RuntimeContext: "Runtime A",
		UIContext:      "Tab Quiz Q2",
		Prompt:         "Q2 again?",
	}, false); err != nil {
		t.Fatal(err)
	}

	sess, _ := store.Load(context.Background(), "ui-ctx-sess")
	rtOnly, uiOnly := 0, 0
	for _, n := range sess.SurfaceMessages() {
		if !n.Data.IsRuntimeContext {
			continue
		}
		if n.Data.ContextKind == "ui" {
			uiOnly++
		} else {
			rtOnly++
		}
	}
	if rtOnly != 1 {
		t.Fatalf("expected 1 runtime context node, got %d", rtOnly)
	}
	if uiOnly != 2 {
		t.Fatalf("expected 2 ui context nodes (deduplicated turn 3), got %d", uiOnly)
	}
}

func TestPreStepCompactionAndOverflowRecovery(t *testing.T) {
	t.Run("pre-step token pressure compacts surface", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body wireChatRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			last := body.Messages[len(body.Messages)-1].Content

			w.Header().Set("Content-Type", "text/event-stream")
			if strings.Contains(last, "compaction engine") {
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"## Primary Request and Intent\\n- Summarized prior turns\"},\"finish_reason\":\"stop\"}]}\n\n")
			} else {
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Phản hồi ngắn dựa trên checkpoint.\"},\"finish_reason\":\"stop\"}]}\n\n")
			}
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srv.Close()

		cfg := testFastConfig()
		cfg.Compaction = CompactionConfig{
			Enabled:             true,
			ContextWindow:       120,
			ThresholdRatio:      0.5,
			ReserveOutputTokens: 20,
			KeepRecentMessages:  2,
			SummaryMaxTokens:    200,
		}
		store := NewMemorySessionStore()
		mgr := NewAgentManager(cfg, NewOpenAICompatStreamer(srv.URL, "sk-key", "netmind/zai-org/GLM-5.3-Flash"), store)

		longText := strings.Repeat("Kiến thức đồ thị cây nhị phân tìm kiếm BST rất quan trọng. ", 8)
		_, err := mgr.Ask(context.Background(), TurnInput{SessionID: "cmp-pre", SystemPrompt: "Sys", Prompt: longText}, false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = mgr.Ask(context.Background(), TurnInput{SessionID: "cmp-pre", SystemPrompt: "Sys", Prompt: longText}, false)
		if err != nil {
			t.Fatal(err)
		}
		res3, err := mgr.Ask(context.Background(), TurnInput{SessionID: "cmp-pre", SystemPrompt: "Sys", Prompt: "Tóm lại bước tiếp theo là gì?"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if !res3.Compacted {
			t.Fatal("expected turn 3 to trigger pre-step compaction")
		}
		sess, _ := store.Load(context.Background(), "cmp-pre")
		hasCheckpoint := false
		for _, n := range sess.SurfaceMessages() {
			if n.Data.IsCheckpoint && strings.Contains(JoinTextBlocks(n.Data.Message.Content), "<compacted-summary>") {
				hasCheckpoint = true
			}
		}
		if !hasCheckpoint {
			t.Fatal("expected replacement checkpoint node on active surface")
		}
	})

	t.Run("context window exceeded triggers urgent compaction and retries step", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body wireChatRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			last := body.Messages[len(body.Messages)-1].Content

			// Normal multi-turn replies until turn 3 triggers CONTEXT_WINDOW_EXCEEDED
			n := calls.Add(1)
			if strings.Contains(last, "compaction engine") {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"## Critical Context\\n- Compacted overflow checkpoint\"},\"finish_reason\":\"stop\"}]}\n\n")
				_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			if n == 3 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"This model's maximum context length is 200000 tokens, however your messages exceeded context_length_exceeded"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK sau nén ngữ cảnh!\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srv.Close()

		cfg := testFastConfig()
		cfg.Compaction.ContextWindow = 200000
		cfg.Compaction.KeepRecentMessages = 2
		store := NewMemorySessionStore()
		mgr := NewAgentManager(cfg, NewOpenAICompatStreamer(srv.URL, "sk-key", "netmind/zai-org/GLM-5.3-Flash"), store)

		if _, err := mgr.Ask(context.Background(), TurnInput{SessionID: "cmp-ovf", SystemPrompt: "Sys", Prompt: "Q1"}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.Ask(context.Background(), TurnInput{SessionID: "cmp-ovf", SystemPrompt: "Sys", Prompt: "Q2"}, false); err != nil {
			t.Fatal(err)
		}
		res, err := mgr.Ask(context.Background(), TurnInput{SessionID: "cmp-ovf", SystemPrompt: "Sys", Prompt: "Q3"}, false)
		if err != nil {
			t.Fatalf("expected overflow recovery to succeed, got %v", err)
		}
		if !res.Compacted || res.Answer != "OK sau nén ngữ cảnh!" {
			t.Fatalf("unexpected overflow recovery result: %+v", res)
		}
	})
}

func TestCrashOrphanResumeAndNextStepAndCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body wireChatRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		last := body.Messages[len(body.Messages)-1].Content
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(last, "Bổ sung ví dụ") {
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Ví dụ: fib(5)=5.\"},\"finish_reason\":\"stop\"}]}\n\n")
		} else {
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Bước 1 xong.\"},\"finish_reason\":\"stop\"}]}\n\n")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	store := NewMemorySessionStore()
	// Pre-seed crash-orphaned turn 1 (open turn/start without turn/end)
	seedSess, _ := NewSession(SessionHeader{Version: 4, ID: "orphan-sess", CreatedAtMs: 1000}, nil)
	_, _ = seedSess.Append(EventTurnStart, nil, nil, TurnStartData{Turn: 1})
	_, _ = seedSess.Append(EventUserMessage, AppendSurfaceOp(), nil, SurfaceMessageData{Message: TextMessage(RoleUser, "Old crashed Q")})
	_ = store.SaveEvents(context.Background(), seedSess.Header(), seedSess.Events())

	mgr := NewAgentManager(testFastConfig(), NewOpenAICompatStreamer(srv.URL, "sk-key", "netmind/zai-org/GLM-5.3-Flash"), store)
	res, err := mgr.Ask(context.Background(), TurnInput{
		SessionID: "orphan-sess",
		Prompt:    "Câu hỏi mới",
		TurnStoppingHook: func(step int, _ StreamAttemptResult) (bool, string) {
			if step == 1 {
				return true, "Bổ sung ví dụ ngắn."
			}
			return false, ""
		},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Turn != 2 || res.Steps != 2 {
		t.Fatalf("expected turn=2, steps=2, got turn=%d steps=%d", res.Turn, res.Steps)
	}
	if !strings.Contains(res.Answer, "Bước 1 xong.") || !strings.Contains(res.Answer, "Ví dụ: fib(5)=5.") {
		t.Fatalf("expected chained two-step output, got %q", res.Answer)
	}

	reloaded, _ := store.Load(context.Background(), "orphan-sess")
	foundInterrupted := false
	for _, ev := range reloaded.Events() {
		if ev.Type == EventTurnEnd {
			var te TurnEndData
			if json.Unmarshal(ev.Data, &te) == nil && te.Turn == 1 && te.Reason.Kind == "interrupted" {
				foundInterrupted = true
			}
		}
	}
	if !foundInterrupted {
		t.Fatal("expected crash-orphaned turn 1 to be closed with interrupted marker")
	}

	// Verify context cancellation aborts cleanly and returns agent to PhaseIdle.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(150 * time.Millisecond):
		}
	}))
	defer slowSrv.Close()

	slowMgr := NewAgentManager(testFastConfig(), NewOpenAICompatStreamer(slowSrv.URL, "sk-key", "netmind/zai-org/GLM-5.3-Flash"), store)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, cErr := slowMgr.Ask(ctx, TurnInput{SessionID: "cancel-sess", Prompt: "Wait"}, false)
	var llmErr *LlmError
	if !errors.As(cErr, &llmErr) || (llmErr.Code != ErrCodeTimeout && llmErr.Code != ErrCodeAborted) {
		t.Fatalf("expected timeout/aborted error, got %v", cErr)
	}
	if slowMgr.AgentFor("cancel-sess").Phase() != PhaseIdle {
		t.Fatal("expected agent phase to return to idle after abort")
	}
}

func TestStreamingCallbacksAndRetryReset(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		if n == 1 {
			// Stream a partial chunk then drop connection before [DONE] / finish_reason -> TRANSPORT retry + step_reset.
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"nửa chừng \"}}]}\n\n")
			if fl != nil {
				fl.Flush()
			}
			return
		}
		for _, c := range []string{
			`{"choices":[{"delta":{"reasoning_content":"suy nghĩ 1"}}]}`,
			`{"choices":[{"delta":{"content":"Xin "}}]}`,
			`{"choices":[{"delta":{"content":"chào!"},"finish_reason":"stop"}]}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
			if fl != nil {
				fl.Flush()
			}
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	mgr := NewAgentManager(testFastConfig(), NewOpenAICompatStreamer(srv.URL, "sk-key", "netmind/zai-org/GLM-5.3-Flash"), NewMemorySessionStore())

	var events []LoopEvent
	res, err := mgr.Ask(context.Background(), TurnInput{
		SessionID: "stream-cb-sess",
		Prompt:    "Test live deltas",
		OnEvent:   func(ev LoopEvent) { events = append(events, ev) },
	}, false)
	if err != nil {
		t.Fatalf("expected retry stream to settle cleanly, got %v", err)
	}
	if res.Answer != "Xin chào!" || res.Thinking != "suy nghĩ 1" {
		t.Fatalf("unexpected final output: answer=%q thinking=%q", res.Answer, res.Thinking)
	}
	var sawReset, sawRetry, sawThink, sawText bool
	for _, ev := range events {
		switch ev.Kind {
		case LoopEventStepReset:
			sawReset = true
		case LoopEventRetry:
			sawRetry = true
		case LoopEventThinkingDelta:
			sawThink = true
		case LoopEventTextDelta:
			sawText = true
		}
	}
	if !sawReset || !sawRetry || !sawThink || !sawText {
		t.Fatalf("expected reset=%v retry=%v think=%v text=%v, events=%+v", sawReset, sawRetry, sawThink, sawText, events)
	}
}
