package prompt

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
)

func fileReadItem(id string, fields map[string]any) conversation.Item {
	out := map[string]any{
		"path": "main.go", "version": "v1", "text": "1\t" + strings.Repeat("a", 500),
		"startLine": 1, "endLine": 1, "totalLines": 1,
	}
	for k, v := range fields {
		out[k] = v
	}
	raw, _ := json.Marshal(out)
	return conversation.Item{
		ID: id, Turn: "t", Response: id, Kind: conversation.ItemToolCall, Status: conversation.Done,
		Call:   &conversation.ToolCall{Call: "call_" + id, Server: agent.WorkspaceProvider, Tool: agent.ReadFileTool},
		Result: &conversation.Result{Output: raw},
	}
}

func readMessages(t *testing.T, in Context) []llm.ChatMessage {
	t.Helper()
	r, err := wide.Next(in)
	if err != nil || r.NeedsCompaction {
		t.Fatalf("render: %v, compaction: %v", err, r.NeedsCompaction)
	}
	return r.Messages
}

func TestRepeatedReadKeepsPrefixAndOriginalOutput(t *testing.T) {
	a, b, c := fileReadItem("a", nil), fileReadItem("b", nil), fileReadItem("c", nil)
	raw := string(b.Result.Output)
	full := OutputText(a.Result.Output)
	in := Context{Items: []conversation.Item{a, b}}
	first := readMessages(t, in)
	if len(first) != 4 || first[1].Content != full || first[3].ToolCallID != "call_b" {
		t.Fatal("lost original or tool pairing")
	}
	want := map[string]string{"path": "main.go", "version": "v1", "same_result_as": "call_a"}
	var got map[string]string
	if json.Unmarshal([]byte(first[3].Content), &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("second read: %s", first[3].Content)
	}
	in.Items = append(in.Items, c, conversation.Item{ID: "u", Turn: "next", Kind: conversation.ItemUserMessage, Text: "again"})
	next := readMessages(t, in)
	if !reflect.DeepEqual(next[:len(first)], first) || next[5].Content != first[3].Content || next[5].ToolCallID != "call_c" {
		t.Fatal("prefix changed or reference chained")
	}
	if string(b.Result.Output) != raw || OutputText(b.Result.Output) != full {
		t.Fatal("saved output changed")
	}
	b.Response = a.Response
	batch := readMessages(t, Context{Items: []conversation.Item{a, b}})
	if len(batch) != 3 || len(batch[0].ToolCalls) != 2 || !reflect.DeepEqual(batch[2], first[3]) {
		t.Fatal("parallel tool pairing changed")
	}
}

func TestReadReferenceRequiresVisibleFullFile(t *testing.T) {
	for name, fields := range map[string]map[string]any{
		"no version": {"version": ""}, "small": {"text": "1\tx"}, "binary": {"binary": true},
		"first page": {"totalLines": 2, "nextOffset": 2}, "last page": {"startLine": 2, "endLine": 2, "totalLines": 2},
		"unknown length": {"totalLinesAtLeast": true}, "shortened": {"shortenedLines": 1}, "truncated": {"truncated": true},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := fileReadItem("a", fields), fileReadItem("b", fields)
			got := readMessages(t, Context{Items: []conversation.Item{a, b}})
			if got[3].Content != OutputText(b.Result.Output) {
				t.Fatal("incomplete or small result replaced")
			}
		})
	}
	for key, value := range map[string]any{"version": "v2", "path": "other.go", "text": strings.Repeat("z", 500)} {
		a, b := fileReadItem("a", nil), fileReadItem("b", map[string]any{key: value})
		got := readMessages(t, Context{Items: []conversation.Item{a, b}})
		if got[3].Content != OutputText(b.Result.Output) {
			t.Fatalf("ignored changed %s", key)
		}
	}
}

func TestFileReadBoundaries(t *testing.T) {
	a, b := fileReadItem("a", nil), fileReadItem("b", nil)
	a.Seq, b.Seq = 1, 2
	for _, items := range [][]conversation.Item{
		{a, {Kind: conversation.ItemUserMessage, Turn: "t", Text: "check again"}, b},
		{a, {Kind: conversation.ItemReport, Turn: "t", ID: "report", Status: conversation.Done, Result: &conversation.Result{Output: json.RawMessage(`"done"`)}}, b},
		{a, b, {Kind: conversation.ItemCompaction, Turn: "t", ThroughSeq: 1, Text: "earlier"}},
	} {
		got := readMessages(t, Context{Items: items})
		if got[len(got)-1].Content != OutputText(b.Result.Output) {
			t.Fatal("reference crossed a boundary")
		}
	}
	for _, id := range []string{"a", "b"} {
		got := readMessages(t, Context{Items: []conversation.Item{a, b}, Responses: []conversation.Response{{ID: id, Native: []byte("signed")}}})
		if got[3].Content != OutputText(b.Result.Output) {
			t.Fatal("reference involved native exchange")
		}
	}
	a.Call.Tool, b.Call.Tool = agent.RunCommandTool, agent.RunCommandTool
	got := readMessages(t, Context{Items: []conversation.Item{a, b}})
	if got[3].Content != OutputText(b.Result.Output) {
		t.Fatal("changed command result")
	}
}

func TestFileReadClippedSourceStillPages(t *testing.T) {
	fields := map[string]any{"text": strings.Repeat("1\t"+strings.Repeat("z", 1000)+"\n", 4)}
	a, b := fileReadItem("a", fields), fileReadItem("b", fields)
	in := Context{Items: []conversation.Item{a, b}}
	obs := newObservations(in.Items, 0)
	// The same render cache may be used for a second pass at a smaller budget.
	for _, pressure := range []bool{false, true} {
		h, err := wide.transcript(in, 0, obs, maxObservationTokens, pressure)
		if err != nil {
			t.Fatal(err)
		}
		if pressure {
			if !strings.Contains(h[0].messages[1].Content, `read_tool_output using output_id "a"`) || h[1].messages[1].Content != OutputText(b.Result.Output) {
				t.Fatal("missing paging marker or referenced a clipped source")
			}
		} else if !strings.Contains(h[1].messages[1].Content, "same_result_as") {
			t.Fatal("expected full source")
		}
	}
}

func TestEndedTurnTrimKeepsReferencedFileVisible(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 26000, Output: 2000})
	fields := map[string]any{"text": strings.Repeat("1\t"+strings.Repeat("x", 1000)+"\n", 11)}
	a, b, other := fileReadItem("a", fields), fileReadItem("b", fields), fileReadItem("other", fields)
	other.Call.Tool = agent.RunCommandTool
	in := Context{Items: []conversation.Item{a, b, other, other, {Kind: conversation.ItemUserMessage, Turn: "next"}}}
	in.Items[3].ID, in.Items[3].Response = "last", "last"
	in.Items[3].Call = &conversation.ToolCall{Tool: agent.RunCommandTool, Call: "call_last"}
	h, err := w.transcript(in, 0, newObservations(in.Items, 0), maxObservationTokens, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h[2].messages[1].Content, agent.ReadOutputTool) {
		t.Fatal("old-turn trim did not run")
	}
	if h[0].messages[1].Content != OutputText(a.Result.Output) || !strings.Contains(h[1].messages[1].Content, "same_result_as") {
		t.Fatal("old-turn trim broke reference")
	}
}
