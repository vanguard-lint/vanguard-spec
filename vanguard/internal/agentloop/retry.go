package agentloop

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"time"
)

// RetryMode determines retry ceiling behavior (ported from @deepseek-ai/dsh-llm-retry).
type RetryMode string

const (
	RetryNormal RetryMode = "normal"
	RetryAlways RetryMode = "always"
)

// RetryPolicyConfig matches DeepSeek Harness's default retry parameters.
type RetryPolicyConfig struct {
	Mode              RetryMode
	MaxRetries        int
	InitialDelay      time.Duration
	MaxDelay          time.Duration
	BackoffMultiplier float64
	JitterRatio       float64
	RandFloat64       func() float64
}

// DefaultRetryPolicy returns default retry backoff parameters
// (7 retries, 500ms initial delay, 20s max delay, 2x backoff, 0.1 jitter).
func DefaultRetryPolicy() RetryPolicyConfig {
	return RetryPolicyConfig{
		Mode:              RetryNormal,
		MaxRetries:        7,
		InitialDelay:      500 * time.Millisecond,
		MaxDelay:          20 * time.Second,
		BackoffMultiplier: 2.0,
		JitterRatio:       0.1,
	}
}

func normalizeRetryPolicy(cfg RetryPolicyConfig) RetryPolicyConfig {
	def := DefaultRetryPolicy()
	if cfg.Mode == "" {
		cfg.Mode = def.Mode
	}
	if cfg.MaxRetries <= 0 && cfg.Mode == RetryNormal {
		cfg.MaxRetries = def.MaxRetries
	}
	if cfg.InitialDelay <= 0 {
		cfg.InitialDelay = def.InitialDelay
	}
	if cfg.MaxDelay <= 0 {
		cfg.MaxDelay = def.MaxDelay
	}
	if cfg.BackoffMultiplier <= 0 {
		cfg.BackoffMultiplier = def.BackoffMultiplier
	}
	if cfg.JitterRatio < 0 {
		cfg.JitterRatio = 0
	}
	return cfg
}

// EvaluateRetry decides whether attempt (1-indexed failure count within the step) should retry
// and computes the jittered exponential backoff duration honoring Retry-After headers.
func EvaluateRetry(cfg RetryPolicyConfig, err error, attempt int) (shouldRetry bool, llmErr *LlmError, delay time.Duration) {
	if err == nil {
		return false, nil, 0
	}
	var le *LlmError
	if !errors.As(err, &le) {
		le = ClassifyTransportError(err)
	}
	if !le.IsRetryable() {
		return false, le, 0
	}
	cfg = normalizeRetryPolicy(cfg)
	if cfg.Mode == RetryNormal && attempt > cfg.MaxRetries {
		return false, le, 0
	}

	exp := math.Pow(cfg.BackoffMultiplier, float64(max(attempt-1, 0)))
	// Clamp in the float domain before the conversion: with unbounded
	// attempts (RetryAlways, or an oversized MaxRetries) the product
	// overflows int64 and wraps to a negative duration, which defeats the
	// MaxDelay clamp below and turns the backoff into a hot retry loop.
	baseF := float64(cfg.InitialDelay) * exp
	if baseF > float64(cfg.MaxDelay) || baseF < 0 || math.IsInf(baseF, 0) {
		baseF = float64(cfg.MaxDelay)
	}
	base := time.Duration(baseF)
	randFn := cfg.RandFloat64
	if randFn == nil {
		randFn = rand.Float64
	}
	jitter := 1.0 + randFn()*cfg.JitterRatio
	delay = time.Duration(float64(base) * jitter)
	if delay > cfg.MaxDelay {
		delay = cfg.MaxDelay
	}
	if le.RetryAfter > delay {
		delay = le.RetryAfter
		maxServerWait := cfg.MaxDelay
		if cfg.MaxDelay >= time.Second && maxServerWait < 65*time.Second {
			maxServerWait = 65 * time.Second
		}
		if delay > maxServerWait {
			delay = maxServerWait
		}
	}
	return true, le, delay
}

// WaitRetry sleeps for delay unless ctx is cancelled first.
func WaitRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
