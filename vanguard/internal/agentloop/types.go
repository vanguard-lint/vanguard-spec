// Package agentloop ports the DeepSeek Harness ReAct/session agent loop
// into Go without tool execution ("no-tools mode") for Classroom Memory's Q&A backend.
package agentloop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Role identifies a canonical message participant (no tool role).
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// BlockType identifies a piece of structured message content.
type BlockType string

const (
	BlockText     BlockType = "text"
	BlockThinking BlockType = "thinking"
	BlockToolCall BlockType = "tool-call"
)

// ContentBlock holds visible response text, model reasoning text, or one tool call
// issued by the assistant (Type BlockToolCall: ToolCallID/ToolName set, Text = raw JSON args).
type ContentBlock struct {
	Type       BlockType `json:"type"`
	Text       string    `json:"text"`
	Signature  string    `json:"signature,omitempty"`
	ToolCallID string    `json:"toolCallId,omitempty"`
	ToolName   string    `json:"toolName,omitempty"`
}

// Message is the canonical provider-neutral conversation turn stored in session history.
// ToolCallID is set on RoleTool messages to link a tool result back to its call.
type Message struct {
	Role       Role           `json:"role"`
	Content    []ContentBlock `json:"content"`
	ToolCallID string         `json:"toolCallId,omitempty"`
}

// TextMessage constructs a message with a single visible text block.
func TextMessage(role Role, text string) Message {
	if text == "" {
		return Message{Role: role, Content: []ContentBlock{}}
	}
	return Message{
		Role: role,
		Content: []ContentBlock{
			{Type: BlockText, Text: text},
		},
	}
}

// JoinTextBlocks concatenates all visible text blocks in order.
func JoinTextBlocks(blocks []ContentBlock) string {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == BlockText && b.Text != "" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// JoinThinkingBlocks concatenates all reasoning/thinking blocks in order.
func JoinThinkingBlocks(blocks []ContentBlock) string {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == BlockThinking && b.Text != "" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// HasVisibleText reports whether any text block has non-whitespace content.
func HasVisibleText(blocks []ContentBlock) bool {
	return strings.TrimSpace(JoinTextBlocks(blocks)) != ""
}

// TokenUsage captures provider-reported token counts for a step or turn.
type TokenUsage struct {
	InputTokens     int `json:"inputTokens,omitempty"`
	OutputTokens    int `json:"outputTokens,omitempty"`
	TotalTokens     int `json:"totalTokens,omitempty"`
	ReasoningTokens int `json:"reasoningTokens,omitempty"`
	// CacheRead/Write report provider-side prompt-cache accounting
	// (openai-compat: prompt_tokens_details.cached_tokens). Read saves
	// input billing on shared prefixes; write is Anthropic-shaped and
	// stays zero on openai-compat paths.
	CacheReadTokens  int `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int `json:"cacheWriteTokens,omitempty"`
}

// Add accumulates usage metrics from another TokenUsage struct.
func (u *TokenUsage) Add(other *TokenUsage) {
	if u == nil || other == nil {
		return
	}
	u.InputTokens += other.InputTokens
	u.OutputTokens += other.OutputTokens
	if other.TotalTokens > 0 {
		u.TotalTokens += other.TotalTokens
	} else {
		u.TotalTokens += other.InputTokens + other.OutputTokens
	}
	u.ReasoningTokens += other.ReasoningTokens
	u.CacheReadTokens += other.CacheReadTokens
	u.CacheWriteTokens += other.CacheWriteTokens
}

// FinishReasonKind classifies how a model completion ended.
type FinishReasonKind string

const (
	FinishCompleted FinishReasonKind = "completed"
	FinishMaxTokens FinishReasonKind = "max-tokens"
	FinishToolCalls FinishReasonKind = "tool_calls"
	FinishAborted   FinishReasonKind = "aborted"
	FinishError     FinishReasonKind = "error"
)

// CancelCause classifies why a running turn was interrupted.
type CancelCause string

const (
	CancelUser     CancelCause = "user"
	CancelParent   CancelCause = "parent"
	CancelHook     CancelCause = "hook"
	CancelDisposed CancelCause = "disposed"
	CancelLegacy   CancelCause = "legacy"
)

// Canonical provider-neutral failure codes ported from @deepseek-ai/dsh-llm/error.
const (
	ErrCodeContextWindowExceeded = "CONTEXT_WINDOW_EXCEEDED"
	ErrCodeQuotaExceeded         = "QUOTA"
	ErrCodeEmptyResponse         = "EMPTY_RESPONSE"
	ErrCodeInvalidCredential     = "INVALID_CREDENTIAL"
	ErrCodeRateLimit             = "RATE_LIMIT"
	ErrCodeServer                = "SERVER"
	ErrCodeTimeout               = "TIMEOUT"
	ErrCodeTransport             = "TRANSPORT"
	ErrCodeBadRequest            = "BAD_REQUEST"
	ErrCodeAborted               = "ABORTED"
	ErrCodeUnknown               = "UNKNOWN"
)

// LlmError represents a classified LLM / streaming error with machine-routable Code.
type LlmError struct {
	Code       string        `json:"code"`
	Message    string        `json:"message"`
	Status     int           `json:"status,omitempty"`
	RetryAfter time.Duration `json:"-"`
	Cause      error         `json:"-"`
}

func (e *LlmError) Error() string {
	if e == nil {
		return ""
	}
	if e.Status > 0 {
		return fmt.Sprintf("[%s status=%d] %s", e.Code, e.Status, e.Message)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

func (e *LlmError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsRetryable reports whether this error code belongs to the default retryable set.
func (e *LlmError) IsRetryable() bool {
	if e == nil {
		return false
	}
	return IsRetryableCode(e.Code)
}

// IsRetryableCode checks whether a machine code is safe to retry.
func IsRetryableCode(code string) bool {
	switch code {
	case ErrCodeEmptyResponse, ErrCodeRateLimit, ErrCodeServer, ErrCodeTimeout, ErrCodeTransport:
		return true
	default:
		return false
	}
}

var (
	reStructuredOverflow = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])context[\s_-](?:length|window)[\s_-](?:exceed(?:ed|s)?|overflow(?:ed)?|limit[\s_-]exceeded)(?:$|[^a-z0-9])`)
	reMaxContext         = regexp.MustCompile(`(?i)\b(?:maximum|max)(?:\s+(?:allowed|supported))?\s+context\s+(?:length|window)\b`)
	reTooLargeForContext = regexp.MustCompile(`(?i)\b(?:request|prompt|input|messages?)\s+(?:is\s+|are\s+)?too\s+(?:large|long)\s+for\s+(?:(?:this|the)\s+)?(?:model(?:'s)?\s+)?context(?:\s+window)?\b`)
	reTooLongForModel    = regexp.MustCompile(`(?i)\b(?:input|prompt|request)\s+(?:is\s+)?too\s+(?:long|large)\s+for\s+(?:this|the)\s+model\b`)
	reExceedsContext     = regexp.MustCompile(`(?i)\b(?:input|prompt|request|messages?)\b.{0,40}\b(?:exceed(?:s|ed)?|overflows?|is\s+larger\s+than)\b.{0,40}\b(?:the\s+)?(?:model(?:'s)?\s+)?context(?:\s+(?:length|window))?\b`)

	reInsufficientQuota = regexp.MustCompile(`(?i)\binsufficient[\s_-]+(?:quota|balance|credits?)\b`)
	reQuotaExceeded     = regexp.MustCompile(`(?i)\b(?:quota|usage[\s_-]+limit)[\s_-]+(?:exceeded|exhausted|reached)\b`)
	reExceededQuota     = regexp.MustCompile(`(?i)\bexceed(?:ed|s)?[\s_-]+(?:(?:your|the)[\s_-]+)?(?:current[\s_-]+)?quota\b`)
	reBalanceDepleted   = regexp.MustCompile(`(?i)\b(?:balance|credits?)[\s_-]+(?:exhausted|depleted)\b`)
	reOutOfBudget       = regexp.MustCompile(`(?i)\bout[\s_-]+of[\s_-]+(?:credits?|budget)\b`)
	reResetAfter        = regexp.MustCompile(`(?i)reset after (\d+)s`)
	reRemainingCounter  = regexp.MustCompile(`(?i)\bRemaining:\s*-?\d+`)
)

// IsContextWindowExceededError recognizes OpenAI-compatible context-overflow wording.
func IsContextWindowExceededError(detail string) bool {
	return reStructuredOverflow.MatchString(detail) ||
		reMaxContext.MatchString(detail) ||
		reTooLargeForContext.MatchString(detail) ||
		reTooLongForModel.MatchString(detail) ||
		reExceedsContext.MatchString(detail)
}

// IsQuotaExceededError recognizes exhausted account balance / quota wording.
func IsQuotaExceededError(detail string) bool {
	return reInsufficientQuota.MatchString(detail) ||
		reQuotaExceeded.MatchString(detail) ||
		reExceededQuota.MatchString(detail) ||
		reBalanceDepleted.MatchString(detail) ||
		reOutOfBudget.MatchString(detail)
}

// HasRateLimitResetWindow reports whether the detail names a provider-side
// reset window or a Remaining counter: the error describes a rate-limit
// bucket that refills, not a hard quota depletion. Gateways word these
// "rate limit exceeded" or "usage limit exceeded" alike —
// "usage limit exceeded for org netmind on model ...: Remaining: -23784
// (reset after 1s)" is a waitable 429, never QUOTA (bug sweep: the quota
// regexes ran first, the loop read QUOTA as permanent and gave up instead
// of waiting out the stated window).
func HasRateLimitResetWindow(detail string) bool {
	return reResetAfter.MatchString(detail) || reRemainingCounter.MatchString(detail)
}

// ParseRetryAfter parses an HTTP Retry-After header (seconds or HTTP-date).
func ParseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(raw, 64); err == nil && secs > 0 {
		return time.Duration(secs * float64(time.Second))
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := t.Sub(now)
		if d > 0 {
			return d
		}
	}
	return 0
}

// ParseRetryAfterDetail extracts gateway-embedded rate-limit delays such as "(reset after 2s)".
func ParseRetryAfterDetail(detail string) time.Duration {
	m := reResetAfter.FindStringSubmatch(detail)
	if len(m) < 2 {
		return 0
	}
	secs, err := strconv.Atoi(m[1])
	if err != nil || secs < 0 {
		return 0
	}
	if secs == 0 {
		return 1500 * time.Millisecond
	}
	return time.Duration(secs)*time.Second + 300*time.Millisecond
}

// ClassifyHTTPStatusError maps HTTP error responses into canonical LlmError codes.
func ClassifyHTTPStatusError(status int, detail string, retryAfter time.Duration) *LlmError {
	msg := strings.TrimSpace(detail)
	if msg == "" {
		msg = http.StatusText(status)
	}
	// A provider-stated reset window wins over quota-looking wording: the
	// bucket refills, so the retry loop can wait it out (see
	// HasRateLimitResetWindow). True quota depletion never names a window.
	if HasRateLimitResetWindow(msg) {
		if retryAfter <= 0 {
			retryAfter = ParseRetryAfterDetail(msg)
		}
		return &LlmError{Code: ErrCodeRateLimit, Message: msg, Status: status, RetryAfter: retryAfter}
	}
	if IsQuotaExceededError(msg) {
		return &LlmError{Code: ErrCodeQuotaExceeded, Message: msg, Status: status}
	}
	if IsContextWindowExceededError(msg) {
		return &LlmError{Code: ErrCodeContextWindowExceeded, Message: msg, Status: status}
	}
	if retryAfter <= 0 {
		retryAfter = ParseRetryAfterDetail(msg)
	}
	lowerMsg := strings.ToLower(msg)
	if status == http.StatusTooManyRequests ||
		(status >= 500 && (strings.Contains(msg, "[429]") || strings.Contains(lowerMsg, "rate limit exceeded"))) {
		return &LlmError{Code: ErrCodeRateLimit, Message: msg, Status: status, RetryAfter: retryAfter}
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &LlmError{Code: ErrCodeInvalidCredential, Message: msg, Status: status}
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		return &LlmError{Code: ErrCodeTimeout, Message: msg, Status: status, RetryAfter: retryAfter}
	case status >= 500:
		return &LlmError{Code: ErrCodeServer, Message: msg, Status: status, RetryAfter: retryAfter}
	case status == http.StatusRequestEntityTooLarge:
		return &LlmError{Code: ErrCodeContextWindowExceeded, Message: msg, Status: status}
	default:
		return &LlmError{Code: ErrCodeBadRequest, Message: msg, Status: status}
	}
}

// ClassifyTransportError converts network/stream/context errors into LlmError.
func ClassifyTransportError(err error) *LlmError {
	if err == nil {
		return nil
	}
	var llmErr *LlmError
	if errors.As(err, &llmErr) {
		return llmErr
	}
	if errors.Is(err, context.Canceled) {
		return &LlmError{Code: ErrCodeAborted, Message: err.Error(), Cause: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &LlmError{Code: ErrCodeTimeout, Message: err.Error(), Cause: err}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &LlmError{Code: ErrCodeTimeout, Message: err.Error(), Cause: err}
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded") {
		return &LlmError{Code: ErrCodeTimeout, Message: err.Error(), Cause: err}
	}
	if IsContextWindowExceededError(err.Error()) {
		return &LlmError{Code: ErrCodeContextWindowExceeded, Message: err.Error(), Cause: err}
	}
	return &LlmError{Code: ErrCodeTransport, Message: err.Error(), Cause: err}
}

// LlmFailure is the serializable subset stored in Session events.
type LlmFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status,omitempty"`
}

func failureFromError(err error) LlmFailure {
	var llmErr *LlmError
	if errors.As(err, &llmErr) {
		return LlmFailure{Code: llmErr.Code, Message: llmErr.Message, Status: llmErr.Status}
	}
	return LlmFailure{Code: ErrCodeUnknown, Message: err.Error()}
}
