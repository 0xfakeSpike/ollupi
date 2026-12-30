package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/app"
	"github.com/ollupi/ollupi/auth"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/cron"
	"github.com/ollupi/ollupi/device"
	"github.com/ollupi/ollupi/environment"
	"github.com/ollupi/ollupi/internal/harnessbox"
	"github.com/ollupi/ollupi/pkg/jsonrpc"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/sandbox/cloudflare"
	"github.com/ollupi/ollupi/sandbox/macrunner"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
	"github.com/ollupi/ollupi/tool/mcp"
)

func TestAnUnknownErrorStaysOnTheServer(t *testing.T) {
	internal := serverError(errors.New("no such table at /srv/shard/agent.db"))
	if internal.Code != jsonrpc.CodeServerError || strings.Contains(internal.Message, "/srv") {
		t.Errorf("an unknown error: %+v", internal)
	}
	known := serverError(fmt.Errorf("app: %w: /nowhere is unavailable", app.ErrInvalidPath))
	if known.Code != jsonrpc.CodeInvalidParams || !strings.Contains(known.Message, "/nowhere") {
		t.Errorf("a known error: %+v", known)
	}
}

func TestUnpreparedCallsHaveTheSameRowBeforeAndAfterStorage(t *testing.T) {
	call := &conversation.ToolCall{}
	item := conversation.Item{Call: call}
	live, err := json.Marshal(itemRow(item))
	if err != nil {
		t.Fatal(err)
	}
	call.Prepared = json.RawMessage("null")
	reloaded, err := json.Marshal(itemRow(item))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(live, reloaded) {
		t.Fatalf("live row = %s, reloaded row = %s", live, reloaded)
	}
}

type files struct{ kept sync.Map }

func (f *files) Put(_ context.Context, name string, data []byte) error {
	f.kept.Store(name, data)
	return nil
}

func (f *files) Get(_ context.Context, name string) ([]byte, error) {
	data, ok := f.kept.Load(name)
	if !ok {
		return nil, store.ErrNotFound
	}
	return data.([]byte), nil
}

func (f *files) Delete(_ context.Context, name string) error {
	f.kept.Delete(name)
	return nil
}

func (*files) DeletePrefix(context.Context, string) error { return nil }

type client struct {
	t    *testing.T
	base string
	ws   *websocket.Conn
	next int
	kept []message
}

type message struct {
	ID     *json.RawMessage `json:"id,omitempty"`
	Method string           `json:"method,omitempty"`
	Params json.RawMessage  `json:"params,omitempty"`
	Result json.RawMessage  `json:"result,omitempty"`
	Error  *jsonrpc.Error   `json:"error,omitempty"`
}

func (c *client) send(v any) {
	c.t.Helper()
	raw, _ := json.Marshal(v)
	if err := c.ws.Write(context.Background(), websocket.MessageText, raw); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) read() message {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, raw, err := c.ws.Read(ctx)
	if err != nil {
		c.t.Fatal(err)
	}
	var m message
	json.Unmarshal(raw, &m)
	return m
}

func (c *client) reply(method string, params any) message {
	c.t.Helper()
	c.next++
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	for {
		m := c.read()
		if m.ID == nil || m.Method != "" || string(*m.ID) != fmt.Sprint(c.next) {
			c.kept = append(c.kept, m)
			continue
		}
		return m
	}
}

func (c *client) call(method string, params any, result any) {
	c.t.Helper()
	m := c.reply(method, params)
	if m.Error != nil {
		c.t.Fatalf("%s: %+v", method, m.Error)
	}
	json.Unmarshal(m.Result, result)
}

func (c *client) until(method string) message {
	c.t.Helper()
	for len(c.kept) > 0 {
		m := c.kept[0]
		c.kept = c.kept[1:]
		if m.Method == method {
			return m
		}
	}
	for {
		if m := c.read(); m.Method == method {
			return m
		}
	}
}

// served is the one model the tests' catalog serves.
var served = []account.ModelProvider{{ID: "main", API: account.OpenAI, Models: []account.ProviderModel{{Name: "m", Limits: llm.Limits{Context: 200_000, Output: 8_000}}}}}

func connect(t *testing.T) (store.Store, *client) {
	t.Helper()
	st, dial := serve(t)
	return st, dial("secret")
}

// serve runs a gateway whose catalog serves main/m. dial connects with a
// token and initializes: "secret" acts as the user u, and "operator" as u
// and the deployment's operator.
func serve(t *testing.T) (store.Store, func(token string, init ...InitializeParams) *client) {
	t.Helper()
	st, dial, _ := serveWelcoming(t)
	return st, dial
}

// serveWelcoming is serve, and the users the gateway welcomed as it made
// them.
func serveWelcoming(t *testing.T) (store.Store, func(token string, init ...InitializeParams) *client, *[]string) {
	t.Helper()
	return serveWelcomingWithSandbox(t, "local", harnessbox.Provider{Dir: t.TempDir()})
}

func serveWelcomingWithSandbox(t *testing.T, providerID string, provider sandbox.Provider) (store.Store, func(token string, init ...InitializeParams) *client, *[]string) {
	t.Helper()
	welcomed := new([]string)
	ctx := context.Background()
	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Update(ctx, func(tx store.Tx) error { return tx.SetCatalog(served) }); err != nil {
		t.Fatal(err)
	}
	envs, err := environment.New(st, map[string]sandbox.Provider{providerID: provider}, providerID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { envs.Close() })
	devices := device.New()
	users := mcp.NewUsers(ctx, mcp.Client{Name: "ollupi", Version: "test"}, st, envs.In, devices)
	t.Cleanup(func() { users.Close() })
	a := app.New(st, catalog(served), users.Tools, users.Statuses, envs, &files{}, cron.NewCalendar(time.UTC), policy.Settings{ApprovalPolicy: string(policy.OnRequest)}, true)
	if err := a.EnsureUser(ctx, "u"); err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(a, st.Feed(), Options{Welcome: func(_ context.Context, user string) error {
		*welcomed = append(*welcomed, user)
		return nil
	}, Authenticate: func(_ context.Context, token string) (auth.Identity, error) {
		switch token {
		case "secret":
			return auth.Identity{User: "u"}, nil
		case "operator":
			return auth.Identity{User: "u", Operator: true}, nil
		}
		return auth.Identity{}, auth.ErrUnknownToken
	}, Devices: devices})
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(server)
	t.Cleanup(web.Close)
	return st, func(token string, init ...InitializeParams) *client {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(web.URL, "http"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.CloseNow() })
		c := &client{t: t, base: web.URL, ws: ws}
		var result InitializeResult
		c.call(methodInitialize, append(init, InitializeParams{})[0], &result)
		if result.ProtocolSHA256 != protocolSHA256 {
			t.Errorf("initialize %+v", result)
		}
		return c
	}, welcomed
}

func TestEnvironmentProviderMetadata(t *testing.T) {
	provider, err := cloudflare.New(cloudflare.Config{
		BaseURL: "https://user:password@sandbox.example.invalid/bridge?secret=1#fragment",
		APIKey:  "fixture-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, dial, _ := serveWelcomingWithSandbox(t, "cloudflare", provider)
	var member EnvironmentListResult
	dial("secret").call("environment/list", Empty{}, &member)
	if len(member.Providers) != 1 || member.Providers[0].Endpoint != "" || member.Providers[0].TokenConfigured || member.Providers[0].RootPath != "" {
		t.Fatalf("a non-operator saw provider connection metadata: %+v", member.Providers)
	}

	var operator EnvironmentListResult
	dial("operator").call("environment/list", Empty{}, &operator)
	if len(operator.Providers) != 1 || operator.Providers[0].Endpoint != "https://sandbox.example.invalid/bridge" || !operator.Providers[0].TokenConfigured || operator.Providers[0].RootPath != "/workspace" {
		t.Fatalf("operator provider metadata: %+v", operator.Providers)
	}
}

type desktopRunner struct{ harnessbox.Provider }

func (desktopRunner) LocalFolders() bool { return true }

func TestLocalFolderWorkspaceStaysInThisComputer(t *testing.T) {
	_, dial, _ := serveWelcomingWithSandbox(t, "mac", desktopRunner{harnessbox.Provider{Dir: t.TempDir()}})
	c := dial("secret")
	var envs EnvironmentListResult
	c.call("environment/list", Empty{}, &envs)
	here := envs.Data[0].ID
	if !envs.Providers[0].LocalFolders {
		t.Fatal("local runner missing from environment list")
	}
	// Provider and name alone cannot identify this computer.
	var other EnvironmentResult
	c.call("environment/add", EnvironmentAddParams{Name: "This Computer", Provider: "mac"}, &other)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "existing.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	var added WorkspaceResult
	c.call("workspace/add", WorkspaceAddParams{EnvironmentID: here, Path: dir}, &added)
	w := added.Workspace
	if w.EnvironmentID != here || w.GitHubURL != "" || w.Kind != account.ProjectWorkspace || w.ID == "" {
		t.Fatalf("local folder: %+v", w)
	}
	var again WorkspaceResult
	c.call("workspace/add", WorkspaceAddParams{Path: dir}, &again)
	if again.Workspace.ID != w.ID {
		t.Fatal("duplicate local workspace")
	}
	var th ThreadResult
	c.call("thread/start", ThreadStartParams{WorkspaceID: w.ID}, &th)
	if th.Thread.EnvironmentID != here {
		t.Fatal("thread started in the wrong environment")
	}
	var place WorkspaceResult
	c.call("workspace/resolve", WorkspaceIDParams{WorkspaceID: w.ID}, &place)
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || place.Workspace.RootPath != root {
		t.Fatalf("local root: %q, want %q", place.Workspace.RootPath, root)
	}
	for _, test := range []struct {
		method string
		params any
	}{
		{"workspace/add", WorkspaceAddParams{EnvironmentID: other.Environment.ID, Path: dir}},
		{"workspace/add", WorkspaceAddParams{}},
		{"workspace/add", WorkspaceAddParams{Path: "relative"}},
		{"thread/start", ThreadStartParams{WorkspaceID: w.ID, EnvironmentID: other.Environment.ID}},
		{"workspace/resolve", WorkspaceIDParams{WorkspaceID: w.ID, EnvironmentID: other.Environment.ID}},
	} {
		reply := c.reply(test.method, test.params)
		if reply.Error == nil || reply.Error.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("%s accepted invalid environment or folder: %+v", test.method, reply)
		}
	}
}

func TestReadHistoryAndResolveWithoutContactingSandbox(t *testing.T) {
	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("viewing history contacted sandbox: %s", r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer offline.Close()
	cloud, err := cloudflare.New(cloudflare.Config{BaseURL: offline.URL, APIKey: "fixture", Root: "/workspace/custom"})
	if err != nil {
		t.Fatal(err)
	}
	mac, err := macrunner.NewWorkspace(offline.URL, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name             string
		provider         sandbox.Provider
		project, scratch string
	}{
		{"cloud", cloud, "/workspace/custom/repositories/owner/project", "/workspace/custom"},
		{"independent-mac", mac, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, dial, _ := serveWelcomingWithSandbox(t, tc.name, tc.provider)
			c := dial("secret")
			var project WorkspaceResult
			c.call("workspace/add", WorkspaceAddParams{GitHubURL: "https://github.com/Owner/Project"}, &project)
			for _, test := range []struct{ workspace, want string }{{project.Workspace.ID, tc.project}, {"", tc.scratch}} {
				var th ThreadResult
				c.call("thread/start", ThreadStartParams{WorkspaceID: test.workspace}, &th)
				var turn TurnResult
				const msg = "Look at src/main.go"
				c.call("turn/start", TurnStartParams{ThreadID: th.Thread.ID, Input: []UserInput{{Type: "text", Text: msg}}}, &turn)
				var page ThreadPageResult
				c.call("thread/resume", ThreadPageParams{ThreadID: th.Thread.ID}, &page)
				if len(page.Items) != 1 || page.Items[0].Text != msg {
					t.Fatalf("missing history: %+v", page.Items)
				}
				var result WorkspaceResult
				c.call("workspace/resolve", WorkspaceIDParams{WorkspaceID: th.Thread.WorkspaceID, EnvironmentID: th.Thread.EnvironmentID}, &result)
				if result.Workspace.RootPath != test.want || result.Workspace.EnvironmentID != th.Thread.EnvironmentID {
					t.Fatalf("resolve = %+v, want %q in %s", result.Workspace, test.want, th.Thread.EnvironmentID)
				}
			}
		})
	}
}

func TestWorkspaceGitHubRepository(t *testing.T) {
	token := strings.Repeat("a", 64)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/health" || r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer runner.Close()
	provider, err := macrunner.New(runner.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	_, dial, _ := serveWelcomingWithSandbox(t, "mac", provider)
	c := dial("secret")
	for _, link := range []string{"", "https://github.com/owner", "https://github.com/owner/repo/tree/main", "https://github.com.example.net/owner/repo"} {
		reply := c.reply("workspace/add", WorkspaceAddParams{Path: "/workspace", GitHubURL: link})
		if reply.Error == nil || reply.Error.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("invalid repository %q: %+v", link, reply)
		}
	}
	const repository = "https://github.com/Owner/Repo"
	var added WorkspaceResult
	const ssh = "git@github.com:Owner/Repo.git"
	c.call("workspace/add", WorkspaceAddParams{Path: "/workspace", GitHubURL: ssh + "/"}, &added)
	if added.Workspace.ID == "" || added.Workspace.GitHubURL != ssh {
		t.Fatalf("new workspace: %+v", added)
	}
	var repeated WorkspaceResult
	c.call("workspace/add", WorkspaceAddParams{Path: "/workspace", GitHubURL: strings.ToLower(repository)}, &repeated)
	if repeated.Workspace.ID != added.Workspace.ID || repeated.Workspace.GitHubURL != ssh {
		t.Fatalf("re-added workspace: %+v", repeated)
	}
	reply := c.reply("workspace/add", WorkspaceAddParams{Path: "/workspace", GitHubURL: "https://github.com/Owner/Other"})
	if reply.Error == nil || reply.Error.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("replacing a repository should fail: %+v", reply)
	}
	var renamed WorkspaceResult
	c.call("workspace/rename", WorkspaceRenameParams{WorkspaceID: added.Workspace.ID, Name: "Project"}, &renamed)
	var listed WorkspaceListResult
	dial("secret").call("workspace/list", Empty{}, &listed)
	if !slices.ContainsFunc(listed.Data, func(w WorkspaceRow) bool {
		return w.ID == added.Workspace.ID && w.Name == "Project" && w.GitHubURL == ssh
	}) {
		t.Fatalf("repository missing from saved workspaces: %+v", listed.Data)
	}
}

func TestAClientHearsWhatChangesAndAnswersWhatWaitsOnIt(t *testing.T) {
	ctx := context.Background()
	st, c := connect(t)
	var started ThreadResult
	c.call("thread/start", ThreadStartParams{Title: "chat"}, &started)
	var turn TurnResult
	c.call("turn/start", TurnStartParams{ThreadID: started.Thread.ID, Input: []UserInput{{Type: "text", Text: "build it"}}}, &turn)
	if turn.Turn.Status != TurnInProgress {
		t.Errorf("the turn %+v", turn.Turn)
	}
	var item ItemChangedNotification
	json.Unmarshal(c.until(notifyItemChanged).Params, &item)
	if item.Item.Type != conversation.ItemUserMessage || item.Item.Text != "build it" || item.Seq == 0 {
		t.Errorf("the message %+v", item)
	}

	var page ThreadPageResult
	c.call("thread/read", ThreadPageParams{ThreadID: started.Thread.ID}, &page)
	if page.Seq < item.Seq || len(page.Items) != 1 || page.Turns[0].Status != TurnInProgress {
		t.Errorf("the page at %d: %+v", page.Seq, page)
	}

	err := st.Update(ctx, func(tx store.Tx) error {
		_, err := tx.Append(started.Thread.ID,
			conversation.Entry{Turn: turn.Turn.ID, Body: conversation.ModelResponded{Response: "r"}},
			conversation.Entry{Turn: turn.Turn.ID, Item: "c1", Body: conversation.ToolCall{Call: "x", Tool: "run_command", Arguments: `{"command":"make"}`, Response: "r"}},
			conversation.Entry{Turn: turn.Turn.ID, Item: "c1", Body: conversation.ApprovalAsked{Approval: "a1", Content: "make"}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	asked := c.until(requestApproval)
	var params ApprovalRequestParams
	json.Unmarshal(asked.Params, &params)
	if params.ApprovalID != "a1" || params.Content != "make" || len(params.AvailableDecisions) == 0 {
		t.Fatalf("the request %+v", params)
	}
	c.send(map[string]any{"jsonrpc": "2.0", "id": asked.ID, "result": ApprovalResponse{Decision: conversation.Accept}})
	var status ThreadChangedNotification
	for {
		m := c.read()
		if m.Method == notifyThreadChanged {
			json.Unmarshal(m.Params, &status)
		}
		var changed ItemChangedNotification
		accepted := m.Method == notifyItemChanged && json.Unmarshal(m.Params, &changed) == nil &&
			changed.Item.ID == "c1" && changed.Item.Approval.Decision == conversation.Accept
		if accepted {
			break
		}
	}
	if status.Thread == nil || status.Thread.Status != conversation.ThreadActive || status.Seq <= page.Seq {
		t.Errorf("after the decision: %+v", status)
	}
}

func TestAClientSeesWhichHubConversationSentAMessage(t *testing.T) {
	ctx := context.Background()
	st, c := connect(t)
	var plan, notes ThreadResult
	c.call("thread/start", ThreadStartParams{Title: "plan"}, &plan)
	c.call("thread/start", ThreadStartParams{Title: "notes"}, &notes)
	err := st.Update(ctx, func(tx store.Tx) error {
		_, err := tx.Append(notes.Thread.ID,
			conversation.Entry{Turn: "t", Body: conversation.TurnQueued{Model: llm.Model{Name: "m", Connection: "main/m"}}},
			conversation.Entry{Turn: "t", Item: "m", Body: conversation.UserMessage{Text: "write notes",
				From: &conversation.Sender{Thread: plan.Thread.ID, Title: "plan"}}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var item ItemChangedNotification
	json.Unmarshal(c.until(notifyItemChanged).Params, &item)
	if item.Item.Text != "write notes" || item.Item.SentByThreadID != plan.Thread.ID {
		t.Errorf("the message %+v", item.Item)
	}
	var page ThreadPageResult
	c.call("thread/read", ThreadPageParams{ThreadID: notes.Thread.ID}, &page)
	if len(page.Items) != 1 || page.Items[0].SentByThreadID != plan.Thread.ID {
		t.Errorf("the page %+v", page.Items)
	}
}

func TestConversationModelChangeReachesOtherClients(t *testing.T) {
	st, dial := serve(t)
	desktop := dial("secret")
	var started ThreadResult
	desktop.call("thread/start", ThreadStartParams{Title: "review"}, &started)
	id := started.Thread.ID
	phone := dial("secret")
	a := app.New(st, catalog(served), nil, nil, nil, nil, cron.NewCalendar(time.UTC), policy.Settings{}, true)
	if err := a.SetConversationModel(t.Context(), "u", id, "main/m"); err != nil {
		t.Fatal(err)
	}
	var changed ThreadChangedNotification
	if err := json.Unmarshal(phone.until(notifyThreadChanged).Params, &changed); err != nil || changed.Thread == nil || changed.Thread.ID != id || changed.Thread.NextConnection != "main/m" {
		t.Fatalf("model notification %+v, %v", changed, err)
	}
	var page ThreadPageResult
	desktop.call("thread/resume", ThreadPageParams{ThreadID: id}, &page)
	if page.Thread.NextConnection != "main/m" || len(page.Turns) != 0 || len(page.Items) != 0 {
		t.Fatalf("model-only update %+v", page)
	}
	var turn TurnResult
	desktop.call("turn/start", TurnStartParams{ThreadID: id, Input: []UserInput{{Type: "text", Text: "review"}}}, &turn)
	// Decode into a fresh row: the cleared, optional field is omitted.
	var cleared ThreadChangedNotification
	if err := json.Unmarshal(phone.until(notifyThreadChanged).Params, &cleared); err != nil || cleared.Thread == nil || cleared.Thread.NextConnection != "" || cleared.Seq <= changed.Seq {
		t.Fatalf("after send %+v, %v", cleared, err)
	}
	var queued TurnChangedNotification
	if err := json.Unmarshal(phone.until(notifyTurnChanged).Params, &queued); err != nil || queued.Turn.Model.Connection != "main/m" || queued.Turn.ID != turn.Turn.ID || queued.Seq != cleared.Seq {
		t.Fatalf("new turn %+v, %v", queued, err)
	}
}

func TestAUserChoosesAmongTheDeploymentsModels(t *testing.T) {
	_, c := connect(t)
	var models ModelListResult
	c.call("model/list", Empty{}, &models)
	if len(models.Data) != 1 || models.Data[0].Connection != "main/m" || models.Default != "main/m" {
		t.Fatalf("models %+v", models)
	}
	if m := c.reply("settings/update", map[string]any{"model": "nobody/x"}); m.Error == nil || m.Error.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("a model the deployment does not serve was chosen: %+v", m.Error)
	}
	var row SettingsRow
	c.call("settings/update", map[string]any{"model": "main/m", "learnModel": "main/m"}, &row)
	if row.Model != "main/m" || row.LearnModel != "main/m" {
		t.Fatalf("settings %+v", row)
	}
	raw, _ := json.Marshal(models)
	if strings.Contains(string(raw), "apiKey") || strings.Contains(string(raw), "baseUrl") {
		t.Fatalf("the catalog's account reached a user: %s", raw)
	}
}

// catalog is a deployment's fixed models.
type catalog []account.ModelProvider

func (c catalog) Providers() []account.ModelProvider { return c }

func TestAListAndTheChangesAfterItShareOneSequence(t *testing.T) {
	_, c := connect(t)

	var todos TodoListResult
	c.call("todo/list", TodoListParams{}, &todos)
	var added TodoResult
	c.call("todo/add", TodoAddParams{Title: "write docs"}, &added)
	var todo TodoChangedNotification
	json.Unmarshal(c.until(notifyTodoChanged).Params, &todo)
	if todo.Todo.ID != added.Todo.ID || todo.Seq <= todos.Seq {
		t.Errorf("todo/changed at %d after todo/list at %d: %+v", todo.Seq, todos.Seq, todo)
	}
	c.call("todo/list", TodoListParams{}, &todos)
	if todos.Seq < todo.Seq || len(todos.Data) != 1 {
		t.Errorf("todo/list at %d after todo/changed at %d: %+v", todos.Seq, todo.Seq, todos)
	}

	var settings SettingsReadResult
	c.call("settings/read", Empty{}, &settings)
	learn := !settings.Learn
	var updated SettingsRow
	c.call("settings/update", SettingsUpdateParams{Learn: &learn}, &updated)
	var changed SettingsChangedNotification
	json.Unmarshal(c.until(notifySettingsChanged).Params, &changed)
	if changed.Learn != learn || changed.Seq <= settings.Seq {
		t.Errorf("settings/changed at %d after settings/read at %d: %+v", changed.Seq, settings.Seq, changed)
	}

	var workspaces WorkspaceListResult
	c.call("workspace/list", Empty{}, &workspaces)
	var workspace WorkspaceResult
	c.call("workspace/add", WorkspaceAddParams{Path: t.TempDir(), GitHubURL: "https://github.com/example/project"}, &workspace)
	var moved WorkspaceChangedNotification
	json.Unmarshal(c.until(notifyWorkspaceChanged).Params, &moved)
	if moved.Workspace.ID != workspace.Workspace.ID || moved.Seq <= workspaces.Seq {
		t.Errorf("workspace/changed at %d after workspace/list at %d: %+v", moved.Seq, workspaces.Seq, moved)
	}

	var threads ThreadListResult
	c.call("thread/list", ThreadListParams{}, &threads)
	var started ThreadResult
	c.call("thread/start", ThreadStartParams{Title: "chat"}, &started)
	var thread ThreadChangedNotification
	json.Unmarshal(c.until(notifyThreadChanged).Params, &thread)
	if thread.ThreadID != started.Thread.ID || thread.Seq <= threads.Seq {
		t.Errorf("thread/changed at %d after thread/list at %d: %+v", thread.Seq, threads.Seq, thread)
	}
	c.call("thread/list", ThreadListParams{}, &threads)
	if threads.Seq < thread.Seq {
		t.Errorf("thread/list at %d after thread/changed at %d", threads.Seq, thread.Seq)
	}
}

func TestReadsSentTogetherAnswerEachAndAskOnce(t *testing.T) {
	ctx := context.Background()
	st, c := connect(t)
	var started ThreadResult
	c.call("thread/start", ThreadStartParams{Title: "chat"}, &started)
	var turn TurnResult
	c.call("turn/start", TurnStartParams{ThreadID: started.Thread.ID, Input: []UserInput{{Type: "text", Text: "build it"}}}, &turn)
	err := st.Update(ctx, func(tx store.Tx) error {
		_, err := tx.Append(started.Thread.ID,
			conversation.Entry{Turn: turn.Turn.ID, Body: conversation.ModelResponded{Response: "r"}},
			conversation.Entry{Turn: turn.Turn.ID, Item: "c1", Body: conversation.ToolCall{Call: "x", Tool: "run_command", Arguments: `{"command":"make"}`, Response: "r"}},
			conversation.Entry{Turn: turn.Turn.ID, Item: "c1", Body: conversation.ApprovalAsked{Approval: "a1", Content: "make"}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	c.until(requestApproval)

	const sent = 6
	for i := range sent {
		c.send(map[string]any{"jsonrpc": "2.0", "id": 100 + i, "method": "thread/resume", "params": ThreadPageParams{ThreadID: started.Thread.ID}})
	}
	c.send(map[string]any{"jsonrpc": "2.0", "id": 200, "method": "thread/rename", "params": ThreadRenameParams{ThreadID: started.Thread.ID, Title: "renamed"}})
	answered, asked := map[string]bool{}, 0
	for len(answered) < sent+1 {
		m := c.read()
		switch {
		case m.Method == requestApproval:
			asked++
		case m.ID != nil && m.Method == "":
			if m.Error != nil {
				t.Fatalf("reply %s: %+v", *m.ID, m.Error)
			}
			answered[string(*m.ID)] = true
		}
	}
	if asked != 0 {
		t.Errorf("an approval still waiting on this connection was asked again %d times", asked)
	}
}

func TestAnAttachmentIsReadOverHTTP(t *testing.T) {
	_, c := connect(t)
	post := func(token, name string, body []byte) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, c.base+UploadPath, bytes.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	if res := post("", "notes.txt", []byte("x")); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("an upload without a token: %d", res.StatusCode)
	}
	if res := post("secret", "blob.bin", []byte{0, 1}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("an upload neither an image nor text: %d", res.StatusCode)
	}
	res := post("secret", "笔记.txt", []byte("ship on friday\n"))
	var up UploadResult
	if err := json.NewDecoder(res.Body).Decode(&up); err != nil || res.StatusCode != http.StatusOK || up.Name != "笔记.txt" || up.Size != 15 {
		t.Fatalf("the upload: %d %+v %v", res.StatusCode, up, err)
	}
	var started ThreadResult
	c.call("thread/start", ThreadStartParams{Title: "chat"}, &started)
	var turn TurnResult
	params := TurnStartParams{ClientRequestID: "retry-upload", ThreadID: started.Thread.ID, Input: []UserInput{{Type: "text", Text: "read this"}, {Type: "upload", UploadID: up.UploadID}}}
	c.call("turn/start", params, &turn)
	var item ItemChangedNotification
	json.Unmarshal(c.until(notifyItemChanged).Params, &item)
	if len(item.Item.Attachments) != 1 {
		t.Fatalf("the message %+v", item.Item)
	}
	att := item.Item.Attachments[0]
	var again TurnResult
	c.call("turn/start", params, &again)
	if again.Turn.ID != turn.Turn.ID {
		t.Fatal("retry created another turn")
	}

	get := func(token, thread, id, origin string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, c.base+"/attachments/"+thread+"/"+id, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	res = get("secret", started.Thread.ID, att.ID, "http://localhost:5173")
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || string(body) != "ship on friday\n" || res.Header.Get("Content-Type") != att.MimeType ||
		res.Header.Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Errorf("the attachment: %d %q %v", res.StatusCode, body, res.Header)
	}
	if res := get("", started.Thread.ID, att.ID, ""); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("without a token: %d", res.StatusCode)
	}
	if res := get("secret", started.Thread.ID, "nope", ""); res.StatusCode != http.StatusNotFound {
		t.Errorf("an attachment the thread does not have: %d", res.StatusCode)
	}
	if res := get("secret", started.Thread.ID, att.ID, "https://elsewhere.example"); res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("an origin not allowed was let in: %v", res.Header)
	}

	preflight, _ := http.NewRequest(http.MethodOptions, c.base+"/attachments/"+started.Thread.ID+"/"+att.ID, nil)
	preflight.Header.Set("Origin", "http://localhost:5173")
	preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)
	preflight.Header.Set("Access-Control-Request-Headers", "authorization")
	answer, err := http.DefaultClient.Do(preflight)
	if err != nil {
		t.Fatal(err)
	}
	answer.Body.Close()
	if answer.Header.Get("Access-Control-Allow-Origin") != "http://localhost:5173" || !strings.Contains(strings.ToLower(answer.Header.Get("Access-Control-Allow-Headers")), "authorization") {
		t.Errorf("the preflight: %d %v", answer.StatusCode, answer.Header)
	}
}

func TestAUserKeepsTheirOwnSkills(t *testing.T) {
	_, c := connect(t)
	set := SkillSetParams{Name: "deploy", Description: "How to deploy.", Instructions: "Run the script.",
		Roles: []agent.Name{agent.FullMain, agent.GeneralSub}, Files: []SkillFile{{Path: "scripts/run.sh", Text: new("echo run"), Executable: true}}}
	var put SkillResult
	c.call("skill/set", set, &put)
	var changed SkillChangedNotification
	json.Unmarshal(c.until(notifySkillChanged).Params, &changed)
	if changed.Skill == nil || changed.Skill.Digest != put.Skill.Digest || len(changed.Skill.Files) != 1 {
		t.Errorf("skill/changed after skill/set: %+v", changed)
	}

	var list SkillListResult
	c.call("skill/list", Empty{}, &list)
	if len(list.Data) != 1 || len(list.Data[0].Roles) != 2 || list.Data[0].Files[0] != (SkillFileInfo{Path: "scripts/run.sh", ByteSize: 8}) {
		t.Errorf("skill/list: %+v", list)
	}
	var read SkillReadResult
	c.call("skill/read", SkillNameParams{Name: "deploy"}, &read)
	if read.Instructions != "Run the script." || len(read.Files) != 1 || read.Files[0].Path != "scripts/run.sh" || read.Files[0].Text == nil || *read.Files[0].Text != "echo run" || !read.Files[0].Executable {
		t.Errorf("skill/read: %+v", read)
	}

	bad := set
	bad.Roles = []agent.Name{"main-agent"}
	if m := c.reply("skill/set", bad); m.Error == nil || m.Error.Code != jsonrpc.CodeInvalidParams {
		t.Errorf("a skill of no role: %+v", m.Error)
	}

	c.call("skill/delete", SkillNameParams{Name: "deploy"}, &Empty{})
	json.Unmarshal(c.until(notifySkillChanged).Params, &changed)
	if changed.Name != "deploy" || changed.Skill != nil {
		t.Errorf("skill/changed after skill/delete: %+v", changed)
	}
	if m := c.reply("skill/read", SkillNameParams{Name: "deploy"}); m.Error == nil || m.Error.Code != errNotFound {
		t.Errorf("a deleted skill: %+v", m.Error)
	}
}

func TestOnlyTheOperatorReadsAndChangesTheCatalogAndEveryoneHearsTheModels(t *testing.T) {
	_, dial := serve(t)
	user, op := dial("secret"), dial("operator")

	for _, m := range []string{"catalog/read", "catalog/set"} {
		reply := user.reply(m, CatalogSetParams{Data: []ModelProviderRow{}})
		if reply.Error == nil || reply.Error.Code != errForbidden {
			t.Fatalf("a user's %s: %+v", m, reply)
		}
	}

	var read CatalogResult
	op.call("catalog/read", Empty{}, &read)
	if len(read.Data) != 1 || read.Data[0].ID != "main" || read.Data[0].API != account.OpenAI || read.Seq == 0 {
		t.Fatalf("the catalog %+v", read)
	}

	// Refused whole: the catalog stays as it was.
	bad := op.reply("catalog/set", CatalogSetParams{Data: []ModelProviderRow{{ID: "a/b", API: account.OpenAI, Models: []account.ProviderModel{{Name: "x", Limits: llm.Limits{Context: 1000, Output: 100}}}}}})
	if bad.Error == nil || bad.Error.Code != jsonrpc.CodeInvalidParams || !strings.Contains(bad.Error.Message, "'/'") {
		t.Fatalf("a catalog that does not check: %+v", bad)
	}

	next := []ModelProviderRow{
		{ID: "deep", API: account.OpenAI, BaseURL: "https://api.deepseek.com", APIKey: "sk-d", Models: []account.ProviderModel{{Name: "flash", Limits: llm.Limits{Context: 128_000, Output: 8_000}}}},
		{ID: "main", API: account.OpenAI, Models: []account.ProviderModel{{Name: "m", Limits: llm.Limits{Context: 200_000, Output: 8_000}}}},
	}
	op.call("catalog/set", CatalogSetParams{Data: next}, &Empty{})

	var changed CatalogChangedNotification
	json.Unmarshal(op.until(notifyCatalogChanged).Params, &changed)
	if len(changed.Data) != 2 || changed.Data[0].APIKey != "sk-d" || changed.Seq <= read.Seq {
		t.Fatalf("the operator heard %+v", changed)
	}
	for name, c := range map[string]*client{"user": user, "operator": op} {
		var models ModelChangedNotification
		json.Unmarshal(c.until(notifyModelChanged).Params, &models)
		if len(models.Data) != 2 || models.Default != "deep/flash" || models.Seq != changed.Seq {
			t.Fatalf("the %s heard the models %+v", name, models)
		}
	}
	// A user hears the models, never the catalog and its keys.
	for _, m := range user.kept {
		if m.Method == notifyCatalogChanged {
			t.Fatalf("a user heard the catalog: %s", m.Params)
		}
	}

	var list ModelListResult
	user.call("model/list", Empty{}, &list)
	if len(list.Data) != 2 || list.Default != "deep/flash" || list.Seq < changed.Seq {
		t.Fatalf("model/list %+v", list)
	}
}

func TestTheOperatorMakesAndNamesUsersAndAUserNamesOnlyThemself(t *testing.T) {
	_, dial, welcomed := serveWelcoming(t)
	user, op := dial("secret"), dial("operator")

	var me UserResult
	user.call("user/read", Empty{}, &me)
	if me.User != (UserRow{ID: "u"}) {
		t.Fatalf("u reads %+v", me)
	}
	for _, m := range []string{"user/list", "user/create"} {
		if reply := user.reply(m, UserCreateParams{Name: "x"}); reply.Error == nil || reply.Error.Code != errForbidden {
			t.Fatalf("a user's %s: %+v", m, reply)
		}
	}

	var made UserResult
	op.call("user/create", UserCreateParams{Name: "  Work  "}, &made)
	if made.User.ID == "" || made.User.Name != "Work" || len(*welcomed) != 1 || (*welcomed)[0] != made.User.ID {
		t.Fatalf("made %+v, welcomed %v", made, *welcomed)
	}
	if bad := op.reply("user/create", UserCreateParams{Name: " "}); bad.Error == nil || bad.Error.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("a user without a name: %+v", bad)
	}
	var changed UserChangedNotification
	json.Unmarshal(op.until(notifyUserChanged).Params, &changed)
	if changed.User != made.User || changed.Seq == 0 {
		t.Fatalf("the operator heard %+v", changed)
	}

	// A user renames themself, not another; the operator renames anyone.
	if reply := user.reply("user/update", UserUpdateParams{ID: made.User.ID, Name: "Mine"}); reply.Error == nil || reply.Error.Code != errForbidden {
		t.Fatalf("u renamed another: %+v", reply)
	}
	user.call("user/update", UserUpdateParams{ID: "u", Name: "Me"}, &me)
	var heard UserChangedNotification
	json.Unmarshal(user.until(notifyUserChanged).Params, &heard)
	if heard.User != (UserRow{ID: "u", Name: "Me"}) {
		t.Fatalf("u heard %+v", heard)
	}
	// u heard of themself, never of the user the operator made.
	for _, m := range user.kept {
		if m.Method == notifyUserChanged && strings.Contains(string(m.Params), made.User.ID) {
			t.Fatalf("u heard of another user: %s", m.Params)
		}
	}
	op.call("user/update", UserUpdateParams{ID: made.User.ID, Name: "Office"}, &made)
	if reply := op.reply("user/update", UserUpdateParams{ID: "nobody", Name: "x"}); reply.Error == nil || reply.Error.Code != errNotFound {
		t.Fatalf("renamed a user who is not there: %+v", reply)
	}

	var list UserListResult
	op.call("user/list", Empty{}, &list)
	if len(list.Data) != 2 || list.Seq == 0 {
		t.Fatalf("users %+v", list)
	}
	names := map[string]string{}
	for _, u := range list.Data {
		names[u.ID] = u.Name
	}
	if names["u"] != "Me" || names[made.User.ID] != "Office" {
		t.Fatalf("users %+v", list)
	}
}

func TestADeploymentWithoutModelsListsNoneNotNull(t *testing.T) {
	st, dial := serve(t)
	if err := st.Update(context.Background(), func(tx store.Tx) error { return tx.SetCatalog(nil) }); err != nil {
		t.Fatal(err)
	}
	c := dial("secret")
	reply := c.reply("model/list", Empty{})
	if reply.Error != nil || !strings.Contains(string(reply.Result), `"data":[]`) {
		t.Fatalf("model/list %s %+v", reply.Result, reply.Error)
	}
}

func TestAWorkspaceFileIsServedOverHTTPAndNothingOutsideIt(t *testing.T) {
	_, c := connect(t)
	dir, url := t.TempDir(), "https://github.com/example/project"
	initGatewayCheckout(t, dir, url)
	if err := os.WriteFile(filepath.Join(dir, "a b.png"), []byte("\x89PNG"), 0o600); err != nil {
		t.Fatal(err)
	}
	var added WorkspaceResult
	c.call("workspace/add", WorkspaceAddParams{Path: dir, GitHubURL: url}, &added)
	var listed WorkspaceFilesResult
	c.call("workspace/listFiles", WorkspacePathParams{WorkspaceID: added.Workspace.ID}, &listed)
	if len(listed.Data) != 1 || listed.Data[0].Name != "a b.png" {
		t.Errorf("the files %+v", listed.Data)
	}
	get := func(rel string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, c.base+"/workspaces/"+added.Workspace.ID+"/files/"+rel, nil)
		req.Header.Set("Authorization", "Bearer secret")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	res := get("a%20b.png")
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || string(body) != "\x89PNG" || res.Header.Get("Content-Type") != "image/png" {
		t.Errorf("the file: %d %q %v", res.StatusCode, body, res.Header)
	}
	if res := get("..%2F..%2Fetc%2Fpasswd"); res.StatusCode != http.StatusNotFound {
		t.Errorf("a path out of the workspace: %d", res.StatusCode)
	}
}

func TestATerminalStreamsWhatItsShellPrintsUntilItExits(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	_, c := connect(t)
	dir, repoURL := t.TempDir(), "https://github.com/example/project"
	initGatewayCheckout(t, dir, repoURL)
	var added WorkspaceResult
	c.call("workspace/add", WorkspaceAddParams{Path: dir, GitHubURL: repoURL}, &added)
	var opened TerminalOpenResult
	c.call("terminal/open", TerminalOpenParams{WorkspaceID: added.Workspace.ID, Cols: 80, Rows: 24}, &opened)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(c.base, "http") + "/terminals/" + opened.TerminalID
	if _, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{auth.TokenProtocol, "wrong"}}); err == nil {
		t.Error("a stream opened without the token")
	}
	ws, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{auth.TokenProtocol, "secret"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageBinary, []byte("echo from-$((6*7)); exit 3\n")); err != nil {
		t.Fatal(err)
	}
	var seen strings.Builder
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure || !strings.Contains(err.Error(), "exit 3") {
				t.Errorf("the stream ended with %v", err)
			}
			break
		}
		seen.Write(data)
	}
	if !strings.Contains(seen.String(), "from-42") {
		t.Errorf("the stream showed %q", seen.String())
	}
}

func initGatewayCheckout(t *testing.T, dir, url string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "remote", "add", "origin", url}} {
		if out, err := exec.Command(git, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func TestAtomicFirstMessageAndRetry(t *testing.T) {
	_, c := connect(t)
	id := "b163629d-f77b-4822-bf56-78b2454e659f"
	p := ThreadStartParams{Title: "first", FirstMessage: &TurnStartParams{ThreadID: id, Input: []UserInput{{Type: "text", Text: " "}}}}
	if c.reply("thread/start", p).Error == nil || c.reply("thread/read", ThreadPageParams{ThreadID: id}).Error == nil {
		t.Fatal("invalid message left a thread")
	}
	p.FirstMessage.Input[0].Text = "hello"
	var result ThreadResult
	for range 2 {
		c.call("thread/start", p, &result)
	}
	var page ThreadPageResult
	c.call("thread/read", ThreadPageParams{ThreadID: id}, &page)
	if len(page.Turns) != 1 || len(page.Items) != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}
	steer := TurnSteerParams{ThreadID: id, ExpectedTurnID: page.Turns[0].ID, ClientRequestID: "steer", Input: []UserInput{{Type: "text", Text: "more"}}}
	for range 2 {
		c.call("turn/steer", steer, &TurnSteerResult{})
	}
	c.call("thread/read", ThreadPageParams{ThreadID: id}, &page)
	if len(page.Items) != 2 {
		t.Fatal("steer repeated")
	}
}

func TestRetiredInvestigatorUsesGeneralOnWire(t *testing.T) {
	const old = "explore-sub-agent"
	thread := threadRow(store.Thread{Thread: account.Thread{ID: "child", Parent: "parent", Role: old}})
	turn := turnRow(thread.ID, conversation.Turn{ID: "t", Role: old}, true)
	if thread.Role != agent.GeneralSub || turn.Agent != agent.GeneralSub || thread.ParentThreadID != "parent" || turn.ThreadID != thread.ID {
		t.Fatalf("migrated thread and turn: %+v %+v", thread, turn)
	}
}
