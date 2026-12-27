package llm

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
)

// RequestMetrics never includes provider strings, prompts, responses or arguments.
// Attempts contains HTTP statuses in SDK order (zero means no HTTP response).
type RequestMetrics struct {
	ID             uint64 `json:"id"`
	StartMS        int64  `json:"start_ms"`
	DurationMS     int64  `json:"duration_ms"`
	FirstChunkMS   *int64 `json:"first_chunk_ms,omitempty"`
	Attempts       []int  `json:"attempts,omitempty"`
	MaxTokens      int    `json:"max_tokens"`
	ThinkingBudget int    `json:"thinking_budget,omitempty"`
	EstimatedInput int    `json:"estimated_input"`
	Recovery       bool   `json:"recovery"`
	Outcome        string `json:"outcome"`
	Input          int64  `json:"input_tokens"`
	Cached         int64  `json:"cached_tokens"`
	Output         int64  `json:"output_tokens"`
	Reasoning      int64  `json:"reasoning_tokens"`
	ToolCalls      int    `json:"tool_calls"`
}

type metricsKey struct{}
type requestObserver struct {
	start time.Time
	next  atomic.Uint64
	emit  func(RequestMetrics)
}

// WithRequestMetrics observes OpenAI-compatible generations, including subagents.
// The callback can run concurrently. A start without a completion is useful if
// the entire evaluation is killed by an external deadline.
func WithRequestMetrics(ctx context.Context, emit func(RequestMetrics)) context.Context {
	return context.WithValue(ctx, metricsKey{}, &requestObserver{start: time.Now(), emit: emit})
}

func (m *RequestMetrics) attempt(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	res, err := next(r)
	code := 0
	if res != nil {
		code = res.StatusCode
	}
	m.Attempts = append(m.Attempts, code)
	return res, err
}

func requestOutcome(r ChatResponse, err error) string {
	if err != nil {
		var api *openai.Error
		switch {
		case errors.Is(err, errIdle):
			return "idle"
		case errors.Is(err, context.Canceled):
			return "cancelled"
		case errors.Is(err, context.DeadlineExceeded):
			return "deadline"
		case errors.As(err, &api):
			for _, code := range []string{api.Code, api.Type} {
				switch strings.ToLower(code) {
				case "insufficient_quota", "insufficient_balance", "balance_insufficient", "billing_hard_limit_reached":
					return "quota"
				}
			}
			if api.StatusCode == 429 {
				return "rate_limit"
			}
			if api.StatusCode == 402 {
				return "payment_required"
			}
			return "http_error"
		default:
			return "request_error"
		}
	}
	switch {
	case r.OutputLimited():
		return "cut_" + r.CutKind()
	case r.StoppedEmpty():
		return "empty"
	case r.FinishReason == "stop" || r.FinishReason == "tool_calls" || r.FinishReason == "content_filter":
		return r.FinishReason
	default:
		return "other"
	}
}
