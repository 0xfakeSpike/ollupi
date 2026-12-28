package run

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

func stoppedEmpty(thought string) llm.ChatResponse {
	resp := answer("")
	resp.Message.ReasoningContent = thought
	resp.Usage = llm.Usage{PromptTokens: 100, CompletionTokens: 7}
	return resp
}

func TestAnEmptyResponseIsAskedForAgainOnce(t *testing.T) {
	for _, thought := range []string{"", "想一想"} {
		f := setup(t, nil)
		n := 0
		f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
			if n++; n == 1 {
				return stoppedEmpty(thought)
			}
			last := req.Messages[len(req.Messages)-1].Content
			if !strings.Contains(last, "neither a tool call nor an answer") || strings.Contains(last, "Output limit") || !req.ReasoningCut {
				t.Errorf("the retry was asked with %q", last)
			}
			return answer("done")
		}
		f.ask("th", "go")
		f.run("th")
		v := f.view("th")
		cut := v.Responses[0].Truncated
		if n != 2 || len(v.Items) != 2 || v.Items[1].Text != "done" || !v.Answered("t1") ||
			cut == nil || !cut.StoppedEmpty || cut.ReasoningRunes != len([]rune(thought)) {
			t.Fatalf("%d calls, cut %+v, items %s", n, cut, kinds(v))
		}
	}
}

func TestEmptyResponsesEndTheTurn(t *testing.T) {
	for _, tc := range []struct {
		finish, want string
		calls        int
	}{
		{"stop", "neither a tool call nor an answer after a retry", 2},
		{"content_filter", "finish_reason=content_filter", 1},
	} {
		f := setup(t, nil)
		n := 0
		f.m.answer = func(llm.ChatRequest) llm.ChatResponse {
			if n++; n > tc.calls {
				t.Fatal("unbounded retry")
			}
			resp := stoppedEmpty("")
			resp.FinishReason = tc.finish
			return resp
		}
		f.ask("th", "go")
		err := f.r.Run(t.Context(), "th")
		v := f.view("th")
		if err == nil || !strings.Contains(err.Error(), tc.want) || n != tc.calls || v.Items[len(v.Items)-1].Kind != conversation.ItemError ||
			v.Turns[0].Usage.OutputTokens != int64(7*n) {
			t.Errorf("%s: %d calls, %v", tc.finish, n, err)
		}
	}
}

// An empty response interrupts no call: what ran is not run again for it, and
// the model may still repeat a command on purpose.
func TestAnEmptyResponseKeepsFinishedCallsAndAllowsARepeat(t *testing.T) {
	var ran []string
	f := setup(t, func(c tool.Call) tool.Result {
		ran = append(ran, fmt.Sprint(c.Arguments["program"]))
		return tool.Result{Output: json.RawMessage(`"ok"`)}
	})
	f.r.deployment.ApprovalPolicy = string(policy.Never)
	run := func(id, program string) llm.ChatResponse {
		return reply("", llm.ToolCall{ID: id, Name: agent.RunCommandTool, Arguments: `{"program":"` + program + `"}`})
	}
	steps := []llm.ChatResponse{run("a", "test"), stoppedEmpty("thought"), run("b", "edit"), run("c", "test"), answer("done")}
	n := 0
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse { n++; return steps[n-1] }
	f.ask("th", "go")
	f.run("th")
	if strings.Join(ran, " ") != "test edit test" || n != len(steps) {
		t.Fatalf("ran %v in %d calls", ran, n)
	}
}

func TestARestartDoesNotForgetAnEmptyResponse(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "go")
	f.update(func(tx store.Tx) error {
		_, err := tx.Append("th", conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: "first",
			Truncated: &conversation.Truncation{StoppedEmpty: true, Item: "msg", Kind: "empty"}}})
		return err
	})
	n := 0
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse { n++; return stoppedEmpty("") }
	if err := f.r.Run(t.Context(), "th"); err == nil || n != 1 {
		t.Fatalf("%d calls after the restart, %v", n, err)
	}
}

func TestNewTurnAfterEmptyCompaction(t *testing.T) {
	f := setup(t, nil)
	f.r.models = localWindowModels{models{f.m}}
	f.ask("th", "review the remaining notes")
	for i := range 12 {
		f.append("th", conversation.Entry{Turn: "t1", Item: fmt.Sprintf("note-%d", i), Body: conversation.UserMessage{Text: strings.Repeat("乙", 3500)}})
	}
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if !strings.Contains(req.Messages[0].Content, "handoff summaries") {
			t.Fatal("expected compaction")
		}
		return stoppedEmpty("")
	}
	err := f.r.Run(t.Context(), "th")
	if err == nil || !strings.Contains(err.Error(), "compaction: the model returned neither") {
		t.Fatalf("expected a failed summary, got %v", err)
	}
	// The scheduler records the failure before a user can start a new turn.
	f.update(func(tx store.Tx) error { return EndTurn(tx, "th", "t1", conversation.Failed, err.Error()) })
	f.append("th",
		conversation.Entry{Turn: "t2", Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.FullMain)}},
		conversation.Entry{Turn: "t2", Item: "m2", Body: conversation.UserMessage{Text: "continue the unfinished task"}})
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if strings.Contains(req.Messages[0].Content, "handoff summaries") {
			return answer("notes reviewed so far")
		}
		if !strings.Contains(req.Messages[len(req.Messages)-1].Content, "continue the unfinished task") || len(req.Tools) == 0 {
			t.Fatalf("tools %d, last message %.250s", len(req.Tools), req.Messages[len(req.Messages)-1].Content)
		}
		return answer("done")
	}
	f.run("th")
	v := f.view("th")
	if len(v.Turns) != 2 || v.Turns[0].Ended == nil || v.Turns[1].Ended == nil || v.Turns[0].Ended.Status != conversation.Failed || v.Turns[1].Ended.Status != conversation.Completed {
		t.Fatalf("turns %+v", v.Turns)
	}
}
