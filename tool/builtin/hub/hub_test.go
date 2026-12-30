package hub

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/app"
	"github.com/ollupi/ollupi/blob"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/cron"
	"github.com/ollupi/ollupi/environment"
	"github.com/ollupi/ollupi/internal/harnessbox"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/products"
	hubrole "github.com/ollupi/ollupi/products/hub"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

func noStatuses(string) ([]account.MCPStatus, error) { return nil, nil }

// here are the environments of a deployment that offers this machine, its
// environments folders of a temporary one.
func here(t testing.TB, st store.Store) *environment.Boxes {
	t.Helper()
	envs, err := environment.New(st, map[string]sandbox.Provider{"local": harnessbox.Provider{Dir: t.TempDir()}}, "local")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { envs.Close() })
	return envs
}

type fixture struct {
	t   *testing.T
	ctx context.Context
	st  store.Store
	a   *app.App
	p   *Provider
}

func setup(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p := &Provider{St: st}
	tools := func(ctx context.Context, _ string) (tool.Set, error) { return kit.New(ctx, nil, p) }
	models := catalog{{ID: "main", API: account.OpenAI, APIKey: "private-key", Models: []account.ProviderModel{
		{Name: "big", Limits: llm.Limits{Context: 200_000, Output: 8_000}},
		{Name: "small", Limits: llm.Limits{Context: 16_000, Output: 2_000}},
	}}}
	a := app.New(st, models, tools, noStatuses, here(t, st), blob.Dir(t.TempDir()), cron.NewCalendar(time.UTC), policy.Settings{ApprovalPolicy: string(policy.OnRequest)}, true)
	if err := a.SetCatalog(t.Context(), models); err != nil {
		t.Fatal(err)
	}
	p.App = a
	f := &fixture{t: t, ctx: context.Background(), st: st, a: a, p: p}
	if err := a.EnsureUser(f.ctx, "u"); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) workspace(name string) account.Workspace {
	f.t.Helper()
	dir := filepath.Join(f.t.TempDir(), name)
	os.Mkdir(dir, 0o755)
	w, err := f.a.AddWorkspace(f.ctx, "u", "", dir, name, "https://github.com/example/project")
	if err != nil {
		f.t.Fatal(err)
	}
	return w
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

func (f *fixture) recordStart(hub string, out json.RawMessage) {
	f.t.Helper()
	err := f.st.Update(f.ctx, func(tx store.Tx) error {
		_, err := tx.Append(hub,
			conversation.Entry{Turn: "h1", Body: conversation.TurnQueued{Model: llm.Model{Name: "big"}, Role: string(products.HubMain)}},
			conversation.Entry{Turn: "h1", Item: "hm", Body: conversation.UserMessage{Text: "write the release notes in docs"}},
			conversation.Entry{Turn: "h1", Body: conversation.ModelResponded{Response: "r"}},
			conversation.Entry{Turn: "h1", Item: "hc", Body: conversation.ToolCall{Tool: hubrole.StartConversationTool, Response: "r"}},
			conversation.Entry{Turn: "h1", Item: "hc", Body: conversation.ToolStarted{}},
			conversation.Entry{Turn: "h1", Item: "hc", Body: conversation.ToolResult{Output: out}})
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func TestTheHubHandsOutWorkAndFollowsIt(t *testing.T) {
	f := setup(t)
	docs := f.workspace("docs")
	home, err := f.a.StartHub(f.ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := f.a.StartThread(f.ctx, "u", home.ID, "", "plan")
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.call(hub.ID, hubrole.ListWorkspacesTool, map[string]any{})
	if err != nil || !strings.Contains(string(out), `"kind":"hub"`) || !strings.Contains(string(out), `"kind":"project"`) {
		t.Fatalf("the workspaces %s, %v", out, err)
	}
	if _, err := f.call(hub.ID, hubrole.StartConversationTool, map[string]any{"workspace": home.ID, "title": "x", "message": "x"}); err == nil {
		t.Error("work handed to the hub itself")
	}
	out, err = f.call(hub.ID, hubrole.StartConversationTool, map[string]any{"workspace": docs.ID, "title": "release notes", "message": "write the release notes"})
	if err != nil {
		t.Fatal(err)
	}
	var started Started
	json.Unmarshal(out, &started)
	var th store.Thread
	var v conversation.View
	f.st.Read(f.ctx, func(r store.Reader) (err error) {
		if th, err = r.Thread(started.Conversation); err != nil {
			return err
		}
		v, err = r.View(th.ID)
		return err
	})
	first := v.Items[0]
	if th.Workspace != docs.ID || th.Parent != "" || v.Turns[0].Role != string(agent.FullMain) || first.Text != "write the release notes" {
		t.Fatalf("the conversation %+v, role %s, first message %q", th.Thread, v.Turns[0].Role, first.Text)
	}
	if first.From == nil || first.From.Thread != hub.ID || first.From.Title != "plan" {
		t.Errorf("the first message came from %+v", first.From)
	}
	r, err := prompt.NewWindow("big", llm.Limits{Context: 200_000, Output: 8_000}).Build(prompt.Context{Items: prompt.Transcript(v), Parts: []string{"sys"}})
	if err != nil || !strings.Contains(r.Messages[0].Content, `by the conversation "plan" on the user's behalf]`+"\nwrite the release notes") {
		t.Errorf("the model reads %q, %v", r.Messages[0].Content, err)
	}
	f.recordStart(hub.ID, out)
	if _, err := f.call(hub.ID, hubrole.SendMessageTool, map[string]any{"conversation": hub.ID, "message": "x"}); err == nil {
		t.Error("a message sent to a hub conversation")
	}
	out, err = f.call(hub.ID, hubrole.SendMessageTool, map[string]any{"conversation": th.ID, "message": "and the changelog"})
	if err != nil || !strings.Contains(string(out), `"queued":true`) {
		t.Fatalf("the follow-up %s, %v", out, err)
	}
	for _, args := range []map[string]any{{}, {"workspace": docs.ID}, {"conversations": []any{th.ID}}} {
		out, err = f.call(hub.ID, hubrole.ListConversationsTool, args)
		var got Conversations
		json.Unmarshal(out, &got)
		listed := got.Conversations
		if err != nil || len(listed) != 1 || listed[0].ID != th.ID || listed[0].Status != conversation.ThreadActive || listed[0].Queued != 1 {
			t.Errorf("listed with %v: %s, %v", args, out, err)
		}
	}
	nextWeek, err := f.a.StartThread(f.ctx, "u", home.ID, "", "next week")
	if err != nil {
		t.Fatal(err)
	}
	out, err = f.call(nextWeek.ID, hubrole.ListConversationsTool, map[string]any{})
	if err != nil || !strings.Contains(string(out), th.ID) {
		t.Errorf("another hub conversation lists %s, %v", out, err)
	}
	out, err = f.call(hub.ID, hubrole.ReadConversationTool, map[string]any{"conversation": th.ID})
	if err != nil || !strings.Contains(string(out), `"text":"and the changelog","from":"`+hub.ID+`"`) || !strings.Contains(string(out), "write the release notes") {
		t.Errorf("read %s, %v", out, err)
	}
	out, err = f.call(hub.ID, hubrole.ReadConversationTool, map[string]any{"conversation": th.ID, "turns": 1})
	var recent Turns
	if err != nil || json.Unmarshal(out, &recent) != nil || len(recent.Turns) != 1 || len(recent.Turns[0].Messages) != 1 || recent.Turns[0].Messages[0].Text != "and the changelog" {
		t.Fatalf("latest queued turn: %s, %v", out, err)
	}
}

func TestTheHubKeepsItsTodosInTheApp(t *testing.T) {
	f := setup(t)
	specs, err := f.p.Tools(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range specs {
		names = append(names, s.Name)
		if s.Name == hubrole.StartConversationTool {
			args, ok := s.InputSchema.(*jsonschema.Schema)
			if !ok || args.Properties["todo"] == nil {
				t.Errorf("%s does not take a todo: %v", s.Name, s.InputSchema)
			}
		}
	}
	want := []string{hubrole.ListModelsTool, hubrole.SetModelTool, hubrole.ListWorkspacesTool, hubrole.ReadWorkspaceReadmeTool, hubrole.StartConversationTool, hubrole.SendMessageTool,
		hubrole.ListConversationsTool, hubrole.ReadConversationTool, hubrole.AddTodoTool, hubrole.UpdateTodoTool, hubrole.ListTodosTool}
	for _, name := range want {
		if !slices.Contains(names, name) {
			t.Errorf("the hub offers %q, not %q", names, name)
		}
	}
	if len(names) != len(want) {
		t.Errorf("the hub's tools %q", names)
	}
}

// catalog is a deployment's fixed models.
type catalog []account.ModelProvider

func (c catalog) Providers() []account.ModelProvider { return c }

func TestAHandOffStartsLinksAndSendsTogetherOrNotAtAll(t *testing.T) {
	f := setup(t)
	docs := f.workspace("docs")
	home, err := f.a.StartHub(f.ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := f.a.StartThread(f.ctx, "u", home.ID, "", "plan")
	if err != nil {
		t.Fatal(err)
	}
	todo, err := f.a.AddTodo(f.ctx, "u", "release notes", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	inDocs := func() []store.Thread {
		threads, _, _, err := f.a.Threads(f.ctx, "u", store.ThreadFilter{Workspace: &docs.ID, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return threads
	}
	if _, err := f.call(hub.ID, hubrole.StartConversationTool, map[string]any{"workspace": docs.ID, "title": "notes", "message": " ", "todo": todo.ID}); err == nil {
		t.Fatal("a hand-off with a blank message was taken")
	}
	if _, err := f.call(hub.ID, hubrole.StartConversationTool, map[string]any{"workspace": docs.ID, "title": "notes", "message": "write", "todo": todo.ID, "connection": "missing/model"}); err == nil {
		t.Fatal("hand-off with an unavailable model was accepted")
	}
	if left, _ := f.a.Todo(f.ctx, "u", todo.ID); len(inDocs()) != 0 || left.Status != account.TodoOpen || left.Thread != "" {
		t.Fatalf("a refused hand-off left %d conversations and the todo %+v", len(inDocs()), left)
	}
	out, err := f.call(hub.ID, hubrole.StartConversationTool, map[string]any{"workspace": docs.ID, "title": "notes", "message": "write them", "todo": todo.ID})
	if err != nil {
		t.Fatal(err)
	}
	var started Started
	json.Unmarshal(out, &started)
	linked, _ := f.a.Todo(f.ctx, "u", todo.ID)
	if threads := inDocs(); len(threads) != 1 || threads[0].ID != started.Conversation || linked.Status != account.TodoHanded ||
		linked.Thread != started.Conversation || started.Todo == nil || started.Todo.Status != "handed" {
		t.Errorf("handed off %s; the todo %+v", out, linked)
	}
}

func TestWorkspaceReadme(t *testing.T) {
	f := setup(t)
	w := f.workspace("docs")
	home, err := f.a.StartHub(f.ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	th, err := f.a.StartThread(f.ctx, "u", home.ID, "", "plan")
	if err != nil {
		t.Fatal(err)
	}
	read := func(id string) (json.RawMessage, error) {
		return f.call(th.ID, hubrole.ReadWorkspaceReadmeTool, map[string]any{"workspace": id})
	}
	path := filepath.Join(w.Root, "readme.md")
	for _, want := range []string{"", "first", "updated"} {
		if want != "" {
			if err := os.WriteFile(path, []byte(want), 0600); err != nil {
				t.Fatal(err)
			}
		}
		out, err := read(w.ID)
		if err != nil || string(out) != `{"content":"`+want+`"}` {
			t.Fatalf("%s: %s %v", want, out, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), path); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{home.ID, w.ID, "unknown"} {
		if _, err := read(id); err == nil {
			t.Fatalf("unexpected access: %s", id)
		}
	}
}

func TestHubSelectsModelsPerConversation(t *testing.T) {
	f := setup(t)
	w := f.workspace("project")
	home, err := f.a.StartHub(f.ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := f.a.StartThread(f.ctx, "u", home.ID, "", "plan")
	if err != nil {
		t.Fatal(err)
	}
	call := func(name string, args map[string]any, result any) {
		t.Helper()
		raw, err := f.call(hub.ID, name, args)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, result); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "private-key") {
			t.Fatal("provider credential exposed")
		}
	}
	var models Models
	call(hubrole.ListModelsTool, map[string]any{}, &models)
	if models.Default != "main/big" || len(models.Models) != 2 || models.Models[1].Connection != "main/small" {
		t.Fatalf("available models %+v", models)
	}
	var first, second, sent Started
	call(hubrole.StartConversationTool, map[string]any{"workspace": w.ID, "title": "one", "message": "plan", "connection": "main/small"}, &first)
	call(hubrole.StartConversationTool, map[string]any{"workspace": w.ID, "title": "two", "message": "plan"}, &second)
	if first.Connection != "main/small" || second.Connection != models.Default {
		t.Fatalf("starts %+v %+v", first, second)
	}
	id := first.Conversation
	call(hubrole.SendMessageTool, map[string]any{"conversation": id, "message": "review"}, &sent)
	if !sent.Queued || sent.Connection != first.Connection {
		t.Fatalf("follow up %+v", sent)
	}
	var choice SetModelArgs
	call(hubrole.SetModelTool, map[string]any{"conversation": id, "connection": "main/big"}, &choice)
	if choice.Conversation != id || choice.Connection != "main/big" {
		t.Fatalf("choice %+v", choice)
	}
	for _, bad := range []map[string]any{
		{"conversation": hub.ID, "connection": "main/big"},
		{"conversation": id, "connection": "missing/model"},
		{"conversation": id, "connection": ""},
	} {
		if _, err := f.call(hub.ID, hubrole.SetModelTool, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	if err := f.a.SetConversationModel(f.ctx, "other", id, "main/small"); err == nil {
		t.Fatal("modified another user's conversation")
	}
	if _, err := f.call(hub.ID, hubrole.SendMessageTool, map[string]any{"conversation": id, "message": "bad", "connection": "missing/model"}); err == nil {
		t.Fatal("accepted missing model")
	}
	var status Conversations
	call(hubrole.ListConversationsTool, map[string]any{"conversations": []string{id, second.Conversation}}, &status)
	if len(status.Conversations) != 2 || status.Conversations[0].Connection != "main/big" || status.Conversations[1].Connection != second.Connection {
		t.Fatalf("status %+v", status)
	}
	var history Turns
	call(hubrole.ReadConversationTool, map[string]any{"conversation": id}, &history)
	if len(history.Turns) != 2 || history.Turns[0].Connection != first.Connection || history.Turns[1].Connection != first.Connection {
		t.Fatalf("changed existing turns %+v", history)
	}
	turn, _, err := f.a.Send(f.ctx, "u", id, app.Input{Text: "continue"})
	if err != nil || turn.Model.Connection != "main/big" {
		t.Fatalf("client send %+v %v", turn, err)
	}
	call(hubrole.SetModelTool, map[string]any{"conversation": id, "connection": "main/big"}, &choice)
	call(hubrole.SendMessageTool, map[string]any{"conversation": id, "message": "finish", "connection": "main/small"}, &sent)
	if sent.Connection != "main/small" {
		t.Fatalf("explicit switch %+v", sent)
	}
	call(hubrole.SendMessageTool, map[string]any{"conversation": id, "message": "again"}, &sent)
	if sent.Connection != "main/small" {
		t.Fatalf("stale model %+v", sent)
	}
}

func TestWorkspaceConversationPagination(t *testing.T) {
	f := setup(t)
	w := f.workspace("notes")
	home, err := f.a.StartHub(f.ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := f.a.StartThread(f.ctx, "u", home.ID, "", "pages")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for range maxListed + 1 {
		th, err := f.a.StartThread(f.ctx, "u", w.ID, "", "test")
		if err != nil {
			t.Fatal(err)
		}
		want[th.ID] = true
	}
	args := map[string]any{"workspace": w.ID}
	for i, n := range []int{maxListed, 1} {
		raw, err := f.call(hub.ID, hubrole.ListConversationsTool, args)
		if err != nil {
			t.Fatal(err)
		}
		var page Conversations
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Conversations) != n || page.More != (i == 0) || (page.NextAfter != "") != page.More {
			t.Fatalf("page %d: %d rows, more %t", i, len(page.Conversations), page.More)
		}
		for _, item := range page.Conversations {
			if !want[item.ID] {
				t.Fatalf("unexpected or repeated %q", item.ID)
			}
			delete(want, item.ID)
		}
		args["after"] = page.NextAfter
	}
	if len(want) > 0 {
		t.Fatalf("missing %v", want)
	}
	args["after"] = hub.ID
	if _, err := f.call(hub.ID, hubrole.ListConversationsTool, args); err == nil {
		t.Error("accepted another workspace's cursor")
	}
}
