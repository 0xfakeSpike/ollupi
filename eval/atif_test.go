package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestTrajectory(t *testing.T) {
	root := conversation.View{
		Turns: []conversation.Turn{{ID: "one", Model: llm.Model{Name: "example"}}},
		Responses: []conversation.Response{
			{Seq: 2, ID: "cut", Truncated: &conversation.Truncation{Kind: "reasoning", ReasoningTokens: 15}, Usage: conversation.Usage{OutputTokens: 15}},
			{Seq: 3, ID: "resume", Recovery: true, Usage: conversation.Usage{InputTokens: 123, CachedInputTokens: 80, OutputTokens: 5}},
		},
		Items: []conversation.Item{
			{Seq: 1, Kind: conversation.ItemUserMessage, Text: "task"},
			{Seq: 4, Kind: conversation.ItemReasoning, Response: "resume", Text: "PRIVATE"},
			{Seq: 5, Kind: conversation.ItemAgentMessage, Response: "resume", Text: "visible"},
			{Seq: 6, Kind: conversation.ItemToolCall, Response: "resume", Call: &conversation.ToolCall{Call: "a", Tool: "one", Arguments: `{"n":9007199254740993}`}, Status: conversation.Done, Result: &conversation.Result{Output: json.RawMessage(`{"result":"key-secret-123"}`)}},
			{Seq: 7, Kind: conversation.ItemToolCall, Response: "resume", Call: &conversation.ToolCall{Call: "b", Tool: "two", Arguments: "invalid"}, Child: "child", Status: conversation.InProgress},
		},
	}
	child := conversation.View{Turns: root.Turns, Items: []conversation.Item{{Seq: 1, Kind: conversation.ItemUserMessage, Text: "subtask"}}}
	view := func(id string) (conversation.View, error) {
		if id != "child" {
			t.Fatalf("unexpected thread %s", id)
		}
		return child, nil
	}
	prompt := func(id, call string) (store.Prompt, error) { return store.Prompt{System: []string{"rules"}}, nil }
	doc, err := buildTrajectory("main", root, "high", view, prompt)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Steps) != 4 || doc.Steps[2].Extra["truncated"] != "reasoning" || doc.Final != (atifTotals{4, 123, 80, 20}) {
		t.Fatalf("unexpected trace: %+v", doc)
	}
	s := doc.Steps[3]
	if s.ID != 4 || s.Effort != "high" || s.Message != "visible" || len(s.Calls) != 2 || len(s.Observation.Results) != 2 {
		t.Fatalf("bad response: %+v", s)
	}
	if s.Observation.Results[1].Children[0]["trajectory_id"] != "child" || len(doc.Children) != 1 || doc.Children[0].Steps[0].ID != 1 {
		t.Fatal("broken child link")
	}
	target := filepath.Join(t.TempDir(), "trajectory.json")
	if err := doc.write(target, "key-secret-123"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(target)
	if err != nil || !json.Valid(raw) || strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "key-secret-123") || !strings.Contains(string(raw), "9007199254740993") {
		t.Fatal("invalid or leaking trace")
	}
}
