package tool

import (
	"context"
	"encoding/json"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/policy"
)

type Tools func(ctx context.Context, user string) (Set, error)

type Set interface {
	Specs() []Spec
	Unavailable() []string
	Content(ctx context.Context, c Call) (policy.Content, error)
	Prepare(ctx context.Context, c Call) (Plan, error)
	Invoke(ctx context.Context, c Call) Result
}

func Toolbox(s Set) policy.Toolbox {
	box := policy.Toolbox{Unavailable: s.Unavailable()}
	for _, t := range s.Specs() {
		box.Tools = append(box.Tools, policy.Tool{Name: t.Name, Provider: t.Provider, Content: t.Content})
	}
	return box
}

type Spec struct {
	Name        string
	Provider    string
	Description string
	Schema      map[string]any
	Annotations Annotations
	Content     bool
	Serial      bool
	Background  Background
	// Client is a tool one of the user's devices runs; Content then means the
	// device describes a call before it is judged. Files are the arguments
	// that name files in the caller's environment.
	Client bool
	Files  []string
}

type Background string

const (
	BackgroundNever    Background = ""
	BackgroundOptional Background = "optional"
	BackgroundAlways   Background = "always"
)

const BackgroundArgument = "background"

func (s Spec) InBackground(args map[string]any) bool {
	return s.Background == BackgroundAlways || s.Background == BackgroundOptional && args[BackgroundArgument] == true
}

type Annotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  bool   `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

func (a Annotations) OpenWorld() bool { return a.OpenWorldHint == nil || *a.OpenWorldHint }

type Caller struct {
	User         string
	Thread       string
	Workspace    string
	Environment  string
	Root         string
	Subagent     bool
	Role         string
	Item         string
	FullAccess   bool     `json:"-"` // Trusted command default at preparation. The frozen plan records actual access.
	Offered      []string `json:"-"` // Authorized names already visible when loading tools.
	Deferred     []string
	DeferredInfo map[string]string `json:"-"`
	Images       bool              `json:",omitempty"`
	Task         string            `json:"-"`
	ActiveSkills []string          `json:",omitempty"`
}

type Call struct {
	Caller
	Tool      string
	Arguments map[string]any
	Prepared  json.RawMessage
}

type Plan struct {
	Data      json.RawMessage
	Sandboxed bool
	Escalated bool
}

type Result struct {
	Attachments []conversation.Attachment
	Output      json.RawMessage
	Artifacts   []conversation.Artifact
	Error       string
	Ask         json.RawMessage
	Launch      *Launch
}

type Launch struct {
	// Background lets the parent continue after launch. The child always reports.
	Background bool
	Role       string
	Title      string
	Task       string
}
