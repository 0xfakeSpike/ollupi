package llm

import (
	"context"
	"fmt"
)

type effortKey struct{}

// WithReasoningEffort sets an OpenAI-compatible endpoint's reasoning_effort
// for a run, including recovery, compaction and subagent requests. An empty
// value or "default" clears an inherited override, leaving the catalog's
// thinking switch and endpoint defaults in effect.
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

// ReasoningEffortOverride returns the explicit request setting. The endpoint's
// effective effort and thinking token budget are not known to the client.
func ReasoningEffortOverride(ctx context.Context) string {
	effort, _ := ctx.Value(effortKey{}).(string)
	return effort
}
