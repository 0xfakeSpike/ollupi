// Package rsi is the outer loop that reads the runtime's conversation history
// and workspace history and records what happened. It has its own database and
// process: the runtime never imports it, and an RSI failure cannot fail a
// turn.
package rsi

import "time"

// Label is how a turn's outcome looks from the outside.
type Label string

const (
	// Accepted is a completed turn the user did not correct.
	Accepted Label = "accepted"
	// Corrected is a turn the user had to correct, by editing or by asking.
	Corrected Label = "corrected"
	// Failed is a turn that failed or was interrupted.
	Failed Label = "failed"
	// Unknown is a turn with no signal either way.
	Unknown Label = "unknown"
)

var Labels = []Label{Accepted, Corrected, Failed, Unknown}

// Outcome is one labeled turn.
type Outcome struct {
	Turn       string
	Thread     string
	User       string
	Label      Label
	Confidence float64
	Layer      string
	Evidence   Evidence
	At         time.Time
}

// Evidence is what the label was decided from.
type Evidence struct {
	Status           string   `json:"status,omitempty"`
	NextTurn         string   `json:"nextTurn,omitempty"`
	MessageClass     Class    `json:"messageClass,omitempty"`
	WorkspaceChanged bool     `json:"workspaceChanged,omitempty"`
	Snapshots        bool     `json:"snapshots,omitempty"`
	Paths            []string `json:"paths,omitempty"`
	End              string   `json:"end,omitempty"`
	NextStart        string   `json:"nextStart,omitempty"`
}
