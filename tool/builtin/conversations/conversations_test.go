package conversations

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/store/sqlite"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
)

type fixture struct {
	t   *testing.T
	ctx context.Context
	st  store.Store
	p   *Provider
}

func setup(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	err = st.Update(context.Background(), func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.Environment{ID: "env", Name: "this Mac", Provider: "local", Created: now, Updated: now}); err != nil {
			return err
		}
		for _, w := range []account.Workspace{
			{ID: "w-swift", Name: "swift client", Root: "~/repositories/ollupi-ios", Kind: account.ProjectWorkspace, Created: now, Updated: now},
			{ID: "w-docs", Name: "docs", Root: "~/repositories/docs", Kind: account.ProjectWorkspace, Created: now, Updated: now},
		} {
			if err := tx.PutWorkspace("u", w); err != nil {
				return err
			}
		}
		if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{
			ID: "t-swift", Title: "generate the swift types", Workspace: "w-swift", Environment: "env",
			Role: string(agent.FullMain), Created: now, Updated: now,
		}}); err != nil {
			return err
		}
		// One turn that ran a command the model wrote badly, and is now waiting
		// on a second call that asks for approval.
		_, err := tx.Append("t-swift",
			conversation.Entry{Turn: "turn1", Body: conversation.TurnQueued{Model: llm.Model{Name: "local"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: "turn1", Item: "msg", Body: conversation.UserMessage{Text: "check every generated type is there"}},
			conversation.Entry{Turn: "turn1", Body: conversation.ModelResponded{Response: "r1",
				Stats: conversation.ContextStats{BudgetTokens: 57_536, SystemTokens: 4_000, MessagesTokens: 1_000, ToolsTokens: 7_000, EstimatedTokens: 12_000}}},
			conversation.Entry{Turn: "turn1", Item: "fail", Body: conversation.ModelFailed{Error: "model request failed (HTTP 500): the model wrote a tool call whose arguments are not valid JSON"}},
			conversation.Entry{Turn: "turn1", Item: "call", Body: conversation.ToolCall{Call: "call_1", Tool: agent.RunCommandTool,
				Arguments: `{"command":"for n in ThreadStartParams TurnRow; do awk -v re=\"^public (struct|enum|typealias) $n\"","description":"check the types"}`,
				Response:  "r1"}},
			conversation.Entry{Turn: "turn1", Item: "call", Body: conversation.ToolStarted{}},
			conversation.Entry{Turn: "turn1", Item: "call", Body: conversation.ToolResult{Error: "the command is not valid JSON: missing closing quote"}},
			conversation.Entry{Turn: "turn1", Body: conversation.ModelResponded{Response: "r2",
				Stats: conversation.ContextStats{BudgetTokens: 57_536, SystemTokens: 4_100, MessagesTokens: 1_900, ToolsTokens: 7_295, EstimatedTokens: 13_295}}},
			conversation.Entry{Turn: "turn1", Item: "answer", Body: conversation.AgentMessage{Text: "The generator covers every type in the schema.", Response: "r2"}},
		)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, ctx: context.Background(), st: st, p: New(st)}
}

func (f *fixture) call(from, name string, args map[string]any) (json.RawMessage, error) {
	f.t.Helper()
	var th store.Thread
	if err := f.st.Read(f.ctx, func(r store.Reader) (err error) { th, err = r.Thread(from); return err }); err != nil {
		f.t.Fatal(err)
	}
	res, err := f.p.Invoke(f.ctx, tool.Call{Caller: tool.Caller{User: "u", Thread: from, Workspace: th.Workspace}, Tool: name, Arguments: args})
	if err != nil {
		return nil, err
	}
	out, _ := json.Marshal(res.Output)
	return out, nil
}

func TestTheTraceShowsWhatATurnDid(t *testing.T) {
	f := setup(t)
	out, err := f.call("t-swift", agent.ReadTraceTool, map[string]any{"conversation": "t-swift"})
	if err != nil {
		t.Fatal(err)
	}
	var got Trace
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	t.Log(string(out))
	if got.Conversation != "t-swift" || got.Title != "generate the swift types" || got.Status != conversation.ThreadActive || got.Waiting != "" {
		t.Errorf("the trace of %+v", got)
	}
	if len(got.Turns) != 1 || got.Turns[0].ID != "turn1" || got.Turns[0].Ended != nil {
		t.Fatalf("the turns %+v", got.Turns)
	}
	var kinds []string
	for _, it := range got.Turns[0].Items {
		kinds = append(kinds, string(it.Kind))
	}
	want := "userMessage error toolCall agentMessage"
	if strings.Join(kinds, " ") != want {
		t.Errorf("the items %v, want %s", kinds, want)
	}
	call := got.Turns[0].Items[2]
	if call.Tool != agent.RunCommandTool || call.Status != conversation.Errored || !strings.Contains(call.Arguments, "for n in ThreadStartParams") ||
		!strings.Contains(call.Error, "missing closing quote") {
		t.Errorf("the tool call %+v", call)
	}
	if !strings.Contains(got.Turns[0].Items[1].Error, "not valid JSON") {
		t.Errorf("the failed model call %+v", got.Turns[0].Items[1])
	}
	if got.Turns[0].Items[3].Text != "The generator covers every type in the schema." {
		t.Errorf("the answer %+v", got.Turns[0].Items[3])
	}
}

// The last model call says how the window was spent, which tells a tool list
// too long for the window apart from a history too long for it.
func TestTheTraceSaysHowTheWindowWasSpent(t *testing.T) {
	f := setup(t)
	out, err := f.call("t-swift", agent.ReadTraceTool, map[string]any{"conversation": "t-swift"})
	if err != nil {
		t.Fatal(err)
	}
	var got Trace
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	want := ContextShape{Budget: 57_536, System: 4_100, Messages: 1_900, Tools: 7_295, Total: 13_295}
	if got.Context == nil || *got.Context != want {
		t.Errorf("the context %+v, want %+v", got.Context, want)
	}
	found, err := f.call("t-swift", agent.FindConversationsTool, map[string]any{"workspace": "ollupi-ios"})
	if err != nil {
		t.Fatal(err)
	}
	var listed Found
	if err := json.Unmarshal(found, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Conversations) != 1 || listed.Conversations[0].Context == nil || listed.Conversations[0].Context.Tools != want.Tools {
		t.Errorf("the listed conversation %+v", listed.Conversations)
	}
}

func TestTheTraceKeepsTheTailOfALongTurn(t *testing.T) {
	f := setup(t)
	out, err := f.call("t-swift", agent.ReadTraceTool, map[string]any{"conversation": "t-swift", "items": 2})
	if err != nil {
		t.Fatal(err)
	}
	var got Trace
	json.Unmarshal(out, &got)
	turn := got.Turns[0]
	if turn.Skipped != 2 || len(turn.Items) != 2 || turn.Items[1].Kind != conversation.ItemAgentMessage {
		t.Errorf("the tail %+v", turn)
	}
}

func TestTheTraceSpendsItsItemsOnTheNewestTurns(t *testing.T) {
	f := setup(t)
	err := f.st.Update(f.ctx, func(tx store.Tx) error {
		_, err := tx.Append("t-swift",
			conversation.Entry{Turn: "turn1", Body: conversation.TurnEnded{Status: conversation.Completed}},
			conversation.Entry{Turn: "turn2", Body: conversation.TurnQueued{Model: llm.Model{Name: "local"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: "turn2", Item: "m2", Body: conversation.UserMessage{Text: "next: write the transport"}},
			conversation.Entry{Turn: "turn2", Item: "e2", Body: conversation.ModelFailed{Error: "model request failed (HTTP 500)"}},
			conversation.Entry{Turn: "turn2", Item: "a2", Body: conversation.AgentMessage{Text: "done"}},
		)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.call("t-swift", agent.ReadTraceTool, map[string]any{"conversation": "t-swift", "turns": 2, "items": 2})
	if err != nil {
		t.Fatal(err)
	}
	var got Trace
	json.Unmarshal(out, &got)
	if len(got.Turns) != 2 || got.Turns[0].ID != "turn1" || got.Turns[1].ID != "turn2" {
		t.Fatalf("the turns %+v", got.Turns)
	}
	if newest := got.Turns[1]; len(newest.Items) != 2 || newest.Skipped != 1 || newest.Items[1].Text != "done" {
		t.Errorf("the newest turn %+v", newest)
	}
	if older := got.Turns[0]; len(older.Items) != 0 || older.Skipped != 4 {
		t.Errorf("the older turn %+v", older)
	}
}

func TestFindListsAWorkspaceByNameOrFolder(t *testing.T) {
	f := setup(t)
	for _, ref := range []string{"swift client", "ollupi-ios", "w-swift"} {
		out, err := f.call("t-swift", agent.FindConversationsTool, map[string]any{"workspace": ref})
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		var got Found
		json.Unmarshal(out, &got)
		if got.Workspace != "swift client" || len(got.Conversations) != 1 {
			t.Fatalf("%s: %+v", ref, got)
		}
		c := got.Conversations[0]
		if c.ID != "t-swift" || c.Status != conversation.ThreadActive || c.LastAnswer != "The generator covers every type in the schema." {
			t.Errorf("%s lists %+v", ref, c)
		}
	}
	out, err := f.call("t-swift", agent.FindConversationsTool, map[string]any{})
	if err != nil || !strings.Contains(string(out), "t-swift") {
		t.Errorf("the conversation's own workspace: %s, %v", out, err)
	}
}

func TestTheToolsStayInsideTheUsersConversations(t *testing.T) {
	f := setup(t)
	if _, err := f.call("t-swift", agent.ReadTraceTool, map[string]any{"conversation": "nowhere"}); err == nil {
		t.Error("a conversation that does not exist was read")
	}
	if _, err := f.call("t-swift", agent.FindConversationsTool, map[string]any{"workspace": "nowhere"}); err == nil {
		t.Error("a workspace that does not exist was listed")
	}
	now := time.Now()
	err := f.st.Update(f.ctx, func(tx store.Tx) error {
		if err := tx.EnsureUser("someone-else", account.Environment{ID: "theirs", Name: "theirs", Provider: "local", Created: now, Updated: now}); err != nil {
			return err
		}
		if err := tx.PutWorkspace("someone-else", account.Workspace{ID: "w-theirs", Name: "theirs", Root: "~/theirs", Kind: account.ProjectWorkspace, Created: now, Updated: now}); err != nil {
			return err
		}
		return tx.CreateThread(store.Thread{User: "someone-else", Thread: account.Thread{ID: "t-theirs", Title: "theirs", Workspace: "w-theirs", Environment: "theirs", Created: now, Updated: now}})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.call("t-swift", agent.ReadTraceTool, map[string]any{"conversation": "t-theirs"}); err == nil || !strings.Contains(err.Error(), `the user has no conversation "t-theirs"`) {
		t.Errorf("another user's conversation: %v", err)
	}
}

func TestArchiveSelfRequiresReasonAndCannotTargetAnotherThread(t *testing.T) {
	registry, err := kit.New(t.Context(), nil, New(nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []map[string]any{
		{}, {"reason": "  "}, {"reason": strings.Repeat("x", 501)},
		{"reason": "duplicate", "threadId": "other"},
	} {
		res := registry.Invoke(t.Context(), tool.Call{Tool: agent.ArchiveSelfTool, Arguments: args})
		if res.Error == "" {
			t.Fatalf("accepted archive request with %v", args)
		}
	}
}
