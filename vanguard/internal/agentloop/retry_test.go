package agentloop

import (
	"testing"
)

// Deep attempt indexes must not overflow the float64→Duration conversion:
// RetryAlways has no attempt ceiling, so an overflowing backoff would wrap
// to a negative duration, defeat the MaxDelay clamp, and hot-loop the
// provider with zero backoff.
func TestEvaluateRetryOverflowClampsToMaxDelay(t *testing.T) {
	cfg := DefaultRetryPolicy()
	cfg.Mode = RetryAlways
	cfg.MaxRetries = 0 // unbounded
	for _, attempt := range []int{2, 10, 40, 1000} {
		ok, _, delay := EvaluateRetry(cfg, &LlmError{Code: ErrCodeRateLimit}, attempt)
		if !ok {
			t.Fatalf("attempt %d: expected retry", attempt)
		}
		if delay <= 0 || delay > cfg.MaxDelay {
			t.Fatalf("attempt %d: delay %v outside (0, MaxDelay]", attempt, delay)
		}
	}
}
