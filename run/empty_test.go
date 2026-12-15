package run

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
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
