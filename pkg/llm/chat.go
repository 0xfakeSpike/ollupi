package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type Client interface {
	Chat(ctx context.Context, req ChatRequest, onDelta func(Delta)) (ChatResponse, error)
	Limits(model string) (Limits, error)
}

// A TokenCounter measures a rendered request without generating an answer.
// It is optional, even for OpenAI-compatible connections.
type TokenCounter func(context.Context, ChatRequest) (int, error)

func CounterFor(c Client, model string) TokenCounter {
	if p, ok := c.(interface{ TokenCounter(string) TokenCounter }); ok {
		return p.TokenCounter(model)
	}
	return nil
}

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type ChatMessage struct {
	// Tools are structured declarations on a later system message.
	Tools            []ToolSpec    `json:"tools,omitempty"`
	Role             Role          `json:"role"`
	Content          string        `json:"content,omitempty"`
	Parts            []ContentPart `json:"parts,omitempty"`
	ReasoningContent string        `json:"reasoning,omitempty"`
	ToolCalls        []ToolCall    `json:"toolCalls,omitempty"`
	ToolCallID       string        `json:"toolCallId,omitempty"`
	Native           []byte        `json:"-"`
}

type PartType string

const (
	PartImage PartType = "image"
	PartText  PartType = "text"
)

func userParts[T any](m ChatMessage, text func(string) T, image func(ContentPart) T) ([]T, error) {
	var out []T
	if m.Content != "" {
		out = append(out, text(m.Content))
	}
	for _, p := range m.Parts {
		switch p.Type {
		case PartImage:
			out = append(out, image(p))
		case PartText:
			out = append(out, text(p.Text))
		default:
			return nil, fmt.Errorf("unsupported content part %q", p.Type)
		}
	}
	return out, nil
}

type ContentPart struct {
	Type     PartType `json:"type"`
	Name     string   `json:"name,omitempty"`
	MimeType string   `json:"mimeType,omitempty"`
	Tokens   int      `json:"tokens,omitempty"`
	Text     string   `json:"-"`
	Path     string   `json:"-"`
	Data     []byte   `json:"-"`

	// TextBudget bounds the excerpt when the runtime reads a text attachment for a summary.
	TextBudget int `json:"textBudget,omitempty"`
}

func Emit(onDelta func(Delta), d Delta) {
	if onDelta != nil && (d.Content != "" || d.Reasoning != "") {
		onDelta(d)
	}
}

type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolSpec struct {
	Name        string
	Description string
	Parameters  map[string]any
}

type ToolChoice string

const (
	ToolChoiceAuto ToolChoice = "auto"
	ToolChoiceNone ToolChoice = "none"
)

type Model struct {
	Name       string `json:"name"`
	Connection string `json:"connection"`
	Thinking   *bool  `json:"thinking,omitempty"`
	Images     bool   `json:"images,omitempty"`
}

func (m Model) thinkingOn() bool { return m.Thinking == nil || *m.Thinking }

func (m Model) Clone() Model {
	if m.Thinking != nil {
		t := *m.Thinking
		m.Thinking = &t
	}
	return m
}

type ChatRequest struct {
	Model       Model
	Messages    []ChatMessage
	Tools       []ToolSpec
	ToolChoice  ToolChoice
	InputTokens int
	OutputLimit int  // Optional lower ceiling for this request.
	Recovery    bool // Resuming a truncated or empty generation.
}

type Usage struct {
	PromptTokens           int64
	CachedPromptTokens     int64
	CacheWritePromptTokens int64
	CompletionTokens       int64
	ReasoningTokens        int64 // Reported subset of CompletionTokens, never added again.
}

type ChatResponse struct {
	Message         ChatMessage
	FinishReason    string
	RequestedOutput int // Actual ceiling sent to the provider after applying all limits.
	Usage           Usage
}

// OutputLimited requires an explicit provider signal. A transport failure
// or an EOF without a finish reason is not permission to retry.
func (r ChatResponse) OutputLimited() bool {
	switch strings.ToLower(strings.TrimSpace(r.FinishReason)) {
	case "length", "max_tokens", "max_output_tokens", "max_completion_tokens":
		return true
	}
	return false
}

// CutKind classifies the interrupted response even when a provider only
// reports reasoning usage and does not stream the underlying text.
func (r ChatResponse) CutKind() string {
	m := r.Message
	switch {
	case len(m.ToolCalls) > 0:
		return "tools"
	case strings.TrimSpace(m.Content) != "":
		return "text"
	case m.ReasoningContent != "" || r.Usage.ReasoningTokens > 0:
		return "reasoning"
	default:
		return "empty"
	}
}

// StoppedEmpty says the model ended its response normally and left nothing to
// act on. Other finish reasons, such as a content filter, are not its choice
// to stop and asking again would not help.
func (r ChatResponse) StoppedEmpty() bool {
	return strings.EqualFold(strings.TrimSpace(r.FinishReason), "stop") &&
		len(r.Message.ToolCalls) == 0 && strings.TrimSpace(r.Message.Content) == ""
}

type Delta struct {
	Content   string
	Reasoning string
}

type native struct {
	Provider string          `json:"provider"`
	Message  json.RawMessage `json:"message"`
	Prefix   string          `json:"prefix,omitempty"`
}

func (n native) encode() []byte {
	b, err := json.Marshal(n)
	if err != nil {
		panic(fmt.Sprintf("llm: encode native message: %v", err))
	}
	return b
}

func nativeOf(m ChatMessage, provider string) (native, bool) {
	var n native
	if len(m.Native) == 0 || json.Unmarshal(m.Native, &n) != nil || n.Provider != provider {
		return native{}, false
	}
	return n, true
}
