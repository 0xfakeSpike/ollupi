package main

import (
	"errors"
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
)

func TestTaskCost(t *testing.T) {
	ended := &conversation.Ending{Status: conversation.Completed}
	view := func(id, child string) conversation.View {
		v := conversation.View{
			Turns:     []conversation.Turn{{ID: id, Ended: ended}},
			Responses: []conversation.Response{{Turn: id, Usage: conversation.Usage{InputTokens: 20, CachedInputTokens: 12, OutputTokens: 3}}},
			Items:     []conversation.Item{{Turn: id, Kind: conversation.ItemToolCall, Child: child}},
		}
		if child != "" {
			v.Items = append(v.Items, conversation.Item{Turn: id, Kind: conversation.ItemReport, Child: child})
		}
		return v
	}
	root := view("one", "a")
	root.Turns = append(root.Turns, conversation.Turn{ID: "two", Ended: ended})
	root.Responses = append(root.Responses, conversation.Response{Turn: "two", Compaction: true, Usage: conversation.Usage{InputTokens: 100}})
	root.Items = append(root.Items, conversation.Item{Turn: "unrelated", Kind: conversation.ItemToolCall, Child: "skip"})
	views := map[string]conversation.View{"a": view("child", "b"), "b": view("nested", "")}
	read := func(id string) (conversation.View, error) {
		v, ok := views[id]
		if !ok {
			return v, errors.New("missing child")
		}
		return v, nil
	}
	turns := []string{"one", "two"}
	want := taskCost{Children: 2, Responses: 4, Calls: 3, Input: 160, Cached: 36, Output: 9, Complete: true}
	if got := measureTask(root, turns, read); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	views["b"].Responses[0].Usage = conversation.Usage{}
	if measureTask(root, turns, read).Complete {
		t.Fatal("response without usage counted as free")
	}
	delete(views, "b")
	if measureTask(root, turns, read).Complete {
		t.Fatal("missing child counted as free")
	}
}
