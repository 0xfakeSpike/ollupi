package outputs

import (
	"context"
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
)

// The output reader needs exactly one item. No full view is available.
type itemStore struct{ store.Store }

func (itemStore) Read(_ context.Context, fn func(store.Reader) error) error { return fn(itemReader{}) }

type itemReader struct{ store.Reader }

func (itemReader) LookupItem(thread, id string) (conversation.Item, bool, error) {
	if thread != "mine" || id == "missing" {
		return conversation.Item{}, false, nil
	}
	return conversation.Item{ID: id, Kind: conversation.ItemKind(id), Result: &conversation.Result{Output: []byte(`"a中文b"`)}}, true, nil
}

func TestReadOutputUsesTheCallersThreadAndCharacterOffsets(t *testing.T) {
	p := New(itemStore{})
	invoke := func(thread, id string) (any, error) {
		res, err := p.Invoke(t.Context(), tool.Call{Caller: tool.Caller{Thread: thread}, Arguments: map[string]any{"output_id": id, "offset": 1, "length": 2}})
		return res.Output, err
	}
	for _, kind := range []conversation.ItemKind{conversation.ItemToolCall, conversation.ItemReport} {
		if got, err := invoke("mine", string(kind)); err != nil || got != "Characters 1-3 of 4:\n中文" {
			t.Fatalf("%s: %v, %v", kind, got, err)
		}
	}
	for _, tc := range []struct{ thread, id string }{{"other", string(conversation.ItemToolCall)}, {"mine", "missing"}, {"mine", string(conversation.ItemUserMessage)}} {
		if _, err := invoke(tc.thread, tc.id); err == nil {
			t.Errorf("read invalid output %+v", tc)
		}
	}
}
