package llm

import (
	"context"
	"fmt"
)

type effortKey struct{}

// WithReasoningEffort sets an OpenAI-compatible endpoint's reasoning_effort
// for a run, including recovery, compaction and subagent requests. Without
// an override the deployment keeps its own defaults.
func WithReasoningEffort(ctx context.Context, effort string) (context.Context, error) {
	switch effort {
	case "", "default":
		effort = ""
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		return ctx, fmt.Errorf("unknown reasoning effort %q", effort)
	}
	return context.WithValue(ctx, effortKey{}, effort), nil
}
