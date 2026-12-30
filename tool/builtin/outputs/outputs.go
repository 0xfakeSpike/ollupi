package outputs

import (
	"cmp"
	"context"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

const (
	defaultReadRunes = 8000
	maxReadRunes     = 20000
)

type Provider struct{ st store.Store }

func New(st store.Store) Provider { return Provider{st: st} }

func (Provider) Name() (string, string) {
	return agent.OutputsProvider, "Reads tool output that was shortened in this conversation."
}

type readArgs struct {
	OutputID string `json:"output_id" jsonschema:"Copy the output_id from the omission marker."`
	Offset   int    `json:"offset" jsonschema:"First character to read, counted from 0."`
	Length   int    `json:"length,omitempty"`
}

func (readArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["output_id"].MinLength = jsonschema.Ptr(1)
	s.Properties["offset"].Minimum = jsonschema.Ptr(0.0)
	s.Properties["length"].Minimum, s.Properties["length"].Maximum = jsonschema.Ptr(1.0), jsonschema.Ptr(float64(maxReadRunes))
	s.Properties["length"].Description = fmt.Sprintf("Characters to read; default %d.", defaultReadRunes)
}

func (Provider) Tools(context.Context) ([]kit.Spec, error) {
	return []kit.Spec{{
		Name: agent.ReadOutputTool,
		Description: "Reads characters of a tool output that the conversation shows shortened. " +
			"Use the output_id and offset in the omission marker. Ranges are zero-based, end exclusive. Only saved text can be read.",
		InputSchema: kit.InputSchema[readArgs](),
		Annotations: tool.Annotations{Title: "Read tool output", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)},
	}}, nil
}

func (p Provider) Invoke(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[readArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	var it conversation.Item
	var ok bool
	if err := p.st.Read(ctx, func(r store.Reader) (err error) {
		it, ok, err = r.LookupItem(c.Thread, args.OutputID)
		return err
	}); err != nil {
		return kit.Result{}, err
	}
	if !ok || it.Result == nil || (it.Kind != conversation.ItemToolCall && it.Kind != conversation.ItemReport) {
		return kit.Result{}, fmt.Errorf("this conversation has no tool output %q", args.OutputID)
	}
	text := []rune(prompt.OutputText(it.Result.Output))
	start := args.Offset
	if start >= len(text) {
		return kit.Result{}, fmt.Errorf("offset %d is past the end of the output, which has %d characters", start, len(text))
	}
	end := min(len(text), start+cmp.Or(args.Length, defaultReadRunes))
	return kit.Result{Output: fmt.Sprintf("Characters [%d,%d) of %d:\n%s", start, end, len(text), string(text[start:end]))}, nil
}
