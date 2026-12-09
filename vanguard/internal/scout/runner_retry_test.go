package scout

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// rateLimitStormMock answers provider-shaped rate-limit errors for the
// first failures calls, then serves one SSE answer.
func rateLimitStormMock(t *testing.T, failures int, calls *int, answer string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		if *calls <= failures {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `[500 status=500] RATE_LIMIT Remaining: -931471 (reset after 0s)`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": answer}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// emptyAnswerMock always answers HTTP 200 with empty content.
func emptyAnswerMock(t *testing.T, calls *int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": ""}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func fastRateLimitFloor(t *testing.T) {
	t.Helper()
	old := rateLimitFloor
	rateLimitFloor = time.Millisecond
	t.Cleanup(func() { rateLimitFloor = old })
}

func stormCaller(t *testing.T, baseURL string) *modelCaller {
	t.Helper()
	t.Setenv("SCOUT_TEST_KEY", "test-key")
	cfg := scoutTestConfig(baseURL)
	cfg.defaults()
	return newModelCaller(cfg, nil, &UsageTotals{}, &[]string{})
}

// A seat call must ride out a rate-limit storm: the old three-attempt
// budget burned out inside one red window and silenced whole seats (4/9
// councils on the shared router). The wide budget lets the last attempt
// land in the green gap the storm's tail opens.
func TestAskSurvivesRateLimitStorm(t *testing.T) {
	fastRateLimitFloor(t)
	calls := 0
	baseURL := rateLimitStormMock(t, 2*rateLimitAttempts-1, &calls, `{"findings":[]}`)
	caller := stormCaller(t, baseURL)
	answer, err := caller.ask(context.Background(), ModelRef{Provider: "mock", Model: "m1"}, "system", "user", "seat-storm")
	if err != nil {
		t.Fatalf("attempt %d must land after the storm, got error: %v", rateLimitAttempts, err)
	}
	if !strings.Contains(answer, "findings") {
		t.Fatalf("unexpected answer: %q", answer)
	}
	if calls != 2*rateLimitAttempts {
		t.Fatalf("expected exactly %d provider calls (%d outer attempts x the 2-call inner layer), got %d", 2*rateLimitAttempts, rateLimitAttempts, calls)
	}
}

// Empty answers spend tokens and are not cured by waiting: the wide
// rate-limit budget must not leak into the empty-answer class.
func TestEmptyAnswerBudgetStaysTight(t *testing.T) {
	calls := 0
	baseURL := emptyAnswerMock(t, &calls)
	caller := stormCaller(t, baseURL)
	_, lastErr := caller.ask(context.Background(), ModelRef{Provider: "mock", Model: "m1"}, "system", "user", "seat-empty")
	if lastErr == nil {
		t.Fatal("empty answers must fail, got nil error")
	}
	if calls != 2*emptyAttempts {
		t.Fatalf("empty answers must keep the tight budget (%d provider calls), got %d (lastErr=%v)", 2*emptyAttempts, calls, lastErr)
	}
}

// A rate-limited call without a parseable reset window must wait the
// floor, not the 300ms base that dies inside the red window.
func TestRetryDelayRateLimitFloor(t *testing.T) {
	d := retryDelay(fmt.Errorf("[500 status=500] RATE_LIMIT Remaining: -1 (reset after 0s)"), 0)
	if d != 2*time.Second {
		t.Fatalf("rate limit without usable reset must wait the floor, got %s", d)
	}
	d = retryDelay(fmt.Errorf("model call m1: [429 status=429] too many requests"), 3)
	if d != 2*time.Second {
		t.Fatalf("status=429 without reset must wait the floor, got %s", d)
	}
	d = retryDelay(fmt.Errorf("connection refused"), 0)
	if d != 300*time.Millisecond {
		t.Fatalf("plain errors keep the base delay, got %s", d)
	}
}

func fastRateLimitWindow(t *testing.T) {
	t.Helper()
	old := rateLimitWindow
	rateLimitWindow = 20 * time.Millisecond
	t.Cleanup(func() { rateLimitWindow = old })
}

// Riding red windows has a total wall-clock bound: a pool that stays red
// past the window must hand the seat's vote back instead of hanging the
// run past 25 attempts x the 30s delay cap.
func TestRateLimitWindowBound(t *testing.T) {
	fastRateLimitFloor(t)
	fastRateLimitWindow(t)
	calls := 0
	baseURL := rateLimitStormMock(t, 2*rateLimitAttempts-1, &calls, `{"findings":[]}`)
	caller := stormCaller(t, baseURL)
	start := time.Now()
	_, err := caller.ask(context.Background(), ModelRef{Provider: "mock", Model: "m1"}, "system", "user", "seat-window")
	if err == nil {
		t.Fatal("a red pool past the window must fail the call")
	}
	if !strings.Contains(err.Error(), "rate-limit window exceeded") {
		t.Fatalf("deadline must name itself, got: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("deadline must bound the wait, took %s", elapsed)
	}
}

// A storm that raises the budget must not turn interleaved validation
// failures into full-token retries out to 25: malformed answers keep the
// tight budget even mid-ride (the deadline itself is checked at the top of
// every attempt, so no error class rides past the window).
func TestValidationBudgetStaysTightMidStorm(t *testing.T) {
	fastRateLimitFloor(t)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `[500 status=500] RATE_LIMIT Remaining: -931471 (reset after 0s)`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": "oops not json"}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	caller := stormCaller(t, srv.URL)
	validate := func(a string) error {
		_, _, _, err := parseFindingsStrict(a, "clarity", 20)
		return err
	}
	_, err := caller.askValidated(context.Background(), ModelRef{Provider: "mock", Model: "m1"}, "sys", "user-msg", "seat-storm", validate)
	if err == nil {
		t.Fatal("persistently invalid answers must exhaust")
	}
	// 1 rate-limited (no tokens) + 3 validation attempts; the old ride
	// burned 25 full-token calls.
	if calls != 1+otherAttempts {
		t.Fatalf("validation must keep the tight budget mid-storm, got %d calls", calls)
	}
}

// Per-class budgets are counted in their own failures: two rate-limited
// attempts before the first malformed answer must not eat the validation
// budget — the seat still gets its repair-context retries.
func TestValidationBudgetNotSpentByEarlierStorm(t *testing.T) {
	fastRateLimitFloor(t)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls <= 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `[500 status=500] RATE_LIMIT Remaining: -931471 (reset after 0s)`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{"co" + "ntent": "oops not json"}, ""))
		_, _ = fmt.Fprintf(w, "data: %s\n\n", sseChunk(map[string]any{}, "stop"))
		_, _ = fmt.Fprint(w, "data: [DO"+"NE]\n\n")
	}))
	t.Cleanup(srv.Close)
	caller := stormCaller(t, srv.URL)
	validate := func(a string) error {
		_, _, _, err := parseFindingsStrict(a, "clarity", 20)
		return err
	}
	_, err := caller.askValidated(context.Background(), ModelRef{Provider: "mock", Model: "m1"}, "sys", "user-msg", "seat-storm2", validate)
	if err == nil {
		t.Fatal("persistently invalid answers must exhaust")
	}
	// 2 rate-limited + 3 validation attempts; a shared counter would have
	// cut the seat off after a single malformed answer.
	if calls != 2+otherAttempts {
		t.Fatalf("earlier rate-limits must not spend the validation budget, got %d calls", calls)
	}
}
