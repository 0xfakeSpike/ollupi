package memory

import (
	"context"

	"github.com/ollupi/ollupi/conversation"
)

// Recaller supplies a bounded snapshot for one conversation.
type Recaller interface {
	Recall(context.Context, RecallRequest) (conversation.Recalled, error)
}

type RecallRequest struct {
	User, Workspace, Query string
	TokenBudget            int
}

// Searcher is scoped to the current workspace and the user's global notes.
// An empty workspace never grants access to other workspaces.
type Searcher interface {
	Search(context.Context, SearchRequest) ([]Memory, error)
}

type SearchRequest struct {
	User, Workspace, Query string
	Limit                  int
}
