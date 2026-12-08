package agentloop

import (
	"net/http"
	"testing"
	"time"
)

// netmind 9Router words its 429s as "usage limit exceeded" with a reset
// window. The quota regexes used to run first and classify it QUOTA — a
// non-retryable code — so the loop gave up on a waitable rate limit
// (bug sweep: the exact captured string must stay retryable RATE_LIMIT).
func TestUsageLimitWithResetWindowIsRateLimit(t *testing.T) {
	detail := "usage limit exceeded for org netmind on model netmind/zai-org/GLM-5.3-Flash: Remaining: -23784 (reset after 1s)"
	err := ClassifyHTTPStatusError(http.StatusTooManyRequests, detail, 0)
	if err.Code != ErrCodeRateLimit {
		t.Fatalf("usage-limit 429 with a reset window must be %s, got %s (%v)", ErrCodeRateLimit, err.Code, err)
	}
	if !err.IsRetryable() {
		t.Fatal("rate-limit with a reset window must be retryable")
	}
	if err.RetryAfter < 1*time.Second {
		t.Fatalf("RetryAfter must honor the stated window, got %v", err.RetryAfter)
	}
}

// The Remaining counter alone (without "reset after") still marks a
// refilling bucket, not a depleted quota.
func TestRemainingCounterMarksRateLimit(t *testing.T) {
	detail := "rate limit exceeded for org netmind on model netmind/zai-org/GLM-5.3-Flash: Remaining: -23784"
	err := ClassifyHTTPStatusError(http.StatusTooManyRequests, detail, 0)
	if err.Code != ErrCodeRateLimit {
		t.Fatalf("Remaining-counter 429 must be %s, got %s", ErrCodeRateLimit, err.Code)
	}
	if !HasRateLimitResetWindow(detail) {
		t.Fatal("HasRateLimitResetWindow must match the Remaining counter")
	}
}

// True quota depletion keeps the QUOTA classification: OpenAI's wording
// names no reset window.
func TestOpenAICurrentQuotaStaysQuota(t *testing.T) {
	detail := "You exceeded your current quota, please check your plan and billing details."
	err := ClassifyHTTPStatusError(http.StatusTooManyRequests, detail, 0)
	if err.Code != ErrCodeQuotaExceeded {
		t.Fatalf("hard quota exhaustion must stay %s, got %s", ErrCodeQuotaExceeded, err.Code)
	}
	if err.IsRetryable() {
		t.Fatal("quota exhaustion must not be retryable")
	}
}

// The same reset-window shape arriving inside an SSE error envelope must
// classify RATE_LIMIT too (the envelope chain used to check quota wording
// first).
func TestEnvelopeResetWindowIsRateLimit(t *testing.T) {
	detail := "429 usage_limit_exceeded usage limit exceeded for org netmind on model netmind/zai-org/GLM-5.3-Flash: Remaining: -23784 (reset after 1s)"
	attempt := NewAssistantStreamAttempt()
	consumeEnvelope(attempt, &sseChunkEnvelope{Error: &struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	}{Message: detail, Type: "usage_limit_exceeded", Code: "usage_limit_exceeded"}}, nil)
	if attempt.err == nil || attempt.err.Code != ErrCodeRateLimit {
		t.Fatalf("envelope usage-limit error with a reset window must be %s, got %+v", ErrCodeRateLimit, attempt.err)
	}
	if attempt.err.RetryAfter < 1*time.Second {
		t.Fatalf("envelope RetryAfter must honor the stated window, got %v", attempt.err.RetryAfter)
	}
}
