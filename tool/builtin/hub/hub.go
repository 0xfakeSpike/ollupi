package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/app"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/products"
	hubrole "github.com/ollupi/ollupi/products/hub"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

const minute = "2006-01-02 15:04"

const (
	answerRunes      = 600
	messageRunes     = 4000
	defaultReadTurns = 3
	maxReadTurns     = 20
	maxListed        = 50
)

type Provider struct {
	St  store.Store
	App *app.App
}

func (*Provider) Name() (string, string) {
	return hubrole.Provider, "Hands work to conversations in the user's project workspaces and follows how it stands."
}

type Workspace struct {
	ID   string                `json:"id"`
	Name string                `json:"name"`
	Root string                `json:"root"`
	Kind account.WorkspaceKind `json:"kind"`
}

type ReadmeArgs struct {
	Workspace string `json:"workspace" jsonschema:"Project workspace id."`
}
type Readme struct {
	Content string `json:"content"`
}

type Models struct {
	Models  []llm.Model `json:"models"`
	Default string      `json:"default"`
}

type SetModelArgs struct {
	Conversation string `json:"conversation" jsonschema:"Id of the project conversation."`
	Connection   string `json:"connection" jsonschema:"Exact provider/model connection from list_models."`
}

func (SetModelArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["conversation"].MinLength = jsonschema.Ptr(1)
	s.Properties["connection"].MinLength = jsonschema.Ptr(1)
}

type StartArgs struct {
	Connection string `json:"connection,omitempty" jsonschema:"Exact provider/model connection from list_models. Omit for the user's default."`
	Workspace  string `json:"workspace" jsonschema:"Id of the project workspace the conversation works in."`
	Title      string `json:"title" jsonschema:"A short title for the conversation, shown to the user."`
	Message    string `json:"message" jsonschema:"The first message, complete on its own: the conversation knows nothing of this one."`
	Todo       int64  `json:"todo,omitempty" jsonschema:"Id of the user's todo this conversation works on; it is linked to the conversation and marked handed."`
}

func (StartArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["connection"].MinLength = jsonschema.Ptr(1)
	s.Properties["workspace"].MinLength = jsonschema.Ptr(1)
	s.Properties["title"].MinLength, s.Properties["title"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(120)
	s.Properties["message"].MinLength = jsonschema.Ptr(1)
	s.Properties["todo"].Minimum = jsonschema.Ptr(1.0)
}

type SendArgs struct {
	Connection   string `json:"connection,omitempty" jsonschema:"Exact provider/model connection from list_models for this and subsequent turns. Omit to continue with the conversation's model."`
	Conversation string `json:"conversation" jsonschema:"Id of the conversation to write to."`
	Message      string `json:"message" jsonschema:"Complete follow-up to send on the user’s behalf."`
}

func (SendArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["connection"].MinLength = jsonschema.Ptr(1)
	s.Properties["conversation"].MinLength = jsonschema.Ptr(1)
	s.Properties["message"].MinLength = jsonschema.Ptr(1)
}

type ListArgs struct {
	After         string   `json:"after,omitempty" jsonschema:"For a workspace listing, pass nextAfter from its previous page."`
	Conversations []string `json:"conversations,omitempty" jsonschema:"Ids of the conversations to look up."`
	Workspace     string   `json:"workspace,omitempty" jsonschema:"Id of a workspace whose conversations to list, most recently updated first."`
}

type ReadArgs struct {
	Conversation string `json:"conversation" jsonschema:"Conversation ID from list_conversations."`
	Turns        int    `json:"turns,omitempty" jsonschema:"How many of the latest turns to show."`
}

func (ReadArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["conversation"].MinLength = jsonschema.Ptr(1)
	s.Properties["turns"].Minimum, s.Properties["turns"].Maximum = jsonschema.Ptr(1.0), jsonschema.Ptr(float64(maxReadTurns))
	s.Properties["turns"].Description = fmt.Sprintf("How many of the latest turns to show; default %d.", defaultReadTurns)
}

// TodoStatus is how a todo stands, as the tools take it.
type TodoStatus string

const (
	TodoOpen    TodoStatus = "open"
	TodoHanded  TodoStatus = "handed"
	TodoDone    TodoStatus = "done"
	TodoDropped TodoStatus = "dropped"
)

// TodoStatuses are the statuses the todo tools take and give, in the order the schema lists them.
var TodoStatuses = []TodoStatus{TodoOpen, TodoHanded, TodoDone, TodoDropped}

func (TodoStatus) Constrain(s *jsonschema.Schema) {
	for _, st := range TodoStatuses {
		s.Enum = append(s.Enum, st)
	}
}

type AddTodoArgs struct {
	Title  string `json:"title" jsonschema:"What is to be done, in one line."`
	Notes  string `json:"notes,omitempty" jsonschema:"What is worth remembering about it: how to do it, what it waits for. Not a log of changes."`
	Parent int64  `json:"parent,omitempty" jsonschema:"Id of the todo this one is a part of. This is the only place the relation is kept: titles and notes never repeat it."`
}

func (AddTodoArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["title"].MinLength, s.Properties["title"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(app.MaxTodoTitleRunes)
	s.Properties["notes"].MaxLength = jsonschema.Ptr(app.MaxTodoNotesRunes)
	s.Properties["parent"].Minimum = jsonschema.Ptr(1.0)
}

type UpdateTodoArgs struct {
	ID           int64       `json:"id" jsonschema:"Id of the todo."`
	Parent       *int64      `json:"parent,omitempty" jsonschema:"Id of the todo this one is a part of; 0 takes it out to the top. This is the only place the relation is kept: titles and notes never repeat it."`
	Title        *string     `json:"title,omitempty" jsonschema:"A new title, one line."`
	Status       *TodoStatus `json:"status,omitempty" jsonschema:"How the todo stands now."`
	Notes        *string     `json:"notes,omitempty" jsonschema:"New notes; an empty string clears them. Notes are for what to do and what it waits for, not a log of changes."`
	Result       *string     `json:"result,omitempty" jsonschema:"One line on how it ended; an empty string clears it."`
	Conversation *string     `json:"conversation,omitempty" jsonschema:"Id of the conversation working on it; an empty string unlinks it. This does not change the status."`
}

func (UpdateTodoArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["id"].Minimum = jsonschema.Ptr(1.0)
	s.Properties["parent"].Minimum = jsonschema.Ptr(0.0)
	for field, max := range map[string]int{"title": app.MaxTodoTitleRunes, "notes": app.MaxTodoNotesRunes, "result": app.MaxTodoResultRunes} {
		if p := s.Properties[field]; p != nil {
			p.MaxLength = jsonschema.Ptr(max)
		}
	}
}

type ListTodosArgs struct {
	Statuses []TodoStatus `json:"statuses,omitempty" jsonschema:"Which todos to list; default open and handed."`
}

type Workspaces struct {
	Workspaces []Workspace `json:"workspaces"`
}

type Conversations struct {
	More          bool     `json:"more,omitempty"`
	NextAfter     string   `json:"nextAfter,omitempty"`
	Conversations []Status `json:"conversations"`
}

type Turns struct {
	Turns []Turn `json:"turns"`
}

type Started struct {
	Connection   string `json:"connection,omitempty"`
	Conversation string `json:"conversation"`
	Turn         string `json:"turn"`
	Queued       bool   `json:"queued"`
	Todo         *Todo  `json:"todo,omitempty"`
}

// Todo is a todo of the user's as the tools show it: what it is, how it stands, and what it waits on.
type Todo struct {
	ID           int64      `json:"id"`
	Parent       int64      `json:"parent,omitempty"`
	Title        string     `json:"title"`
	Status       TodoStatus `json:"status"`
	Workspace    string     `json:"workspace,omitempty"`
	Conversation string     `json:"conversation,omitempty"`
	Notes        string     `json:"notes,omitempty"`
	Result       string     `json:"result,omitempty"`
	Created      string     `json:"created"`
	Updated      string     `json:"updated"`
	Ended        string     `json:"ended,omitempty"`
}

func todoOf(t account.Todo) Todo {
	out := Todo{ID: t.ID, Parent: t.Parent, Title: t.Title, Status: TodoStatus(t.Status), Workspace: t.Workspace, Conversation: t.Thread,
		Notes: t.Notes, Result: t.Result, Created: t.Created.Format(minute), Updated: t.Updated.Format(minute)}
	if t.Ended != nil {
		out.Ended = t.Ended.Format(minute)
	}
	return out
}

type Todos struct {
	Todos []Todo `json:"todos"`
	More  bool   `json:"more,omitempty" jsonschema:"Whether more todos match than are listed."`
}

type Status struct {
	Connection string                    `json:"connection,omitempty" jsonschema:"Model inherited by the next message, or omitted for the user default."`
	ID         string                    `json:"id"`
	Title      string                    `json:"title"`
	Workspace  string                    `json:"workspace,omitempty"`
	Status     conversation.ThreadStatus `json:"status"`
	Queued     int                       `json:"queuedTurns"`
	Updated    string                    `json:"updated"`
	Unread     bool                      `json:"unread"`
	Archived   bool                      `json:"archived,omitempty"`
	LastTurn   *Ended                    `json:"lastTurnEnded,omitempty"`
	LastAnswer string                    `json:"lastAnswer,omitempty"`
}

type Turn struct {
	Connection string    `json:"connection,omitempty"`
	ID         string    `json:"id"`
	Queued     string    `json:"queued"`
	Ended      *Ended    `json:"ended,omitempty"`
	Messages   []Message `json:"messages"`
}

type Ended struct {
	Status conversation.End `json:"status"`
	Reason string           `json:"reason,omitempty"`
	At     string           `json:"at"`
}

func ended(e *conversation.Ending) *Ended {
	if e == nil {
		return nil
	}
	return &Ended{Status: e.Status, Reason: e.Reason, At: e.At.Format(minute)}
}

type Message struct {
	Kind conversation.ItemKind `json:"kind"`
	Text string                `json:"text"`
	From string                `json:"from,omitempty" jsonschema:"Id of the hub conversation that sent this message on the user's behalf; left out when the user wrote it."`
}

func (*Provider) Tools(context.Context) ([]kit.Spec, error) {
	return []kit.Spec{
		{
			Name:        hubrole.ListModelsTool,
			Description: "Lists available model connections and the default for new conversations. Use the exact connection to select a model.",
			InputSchema: kit.InputSchema[struct{}](),
			Annotations: tool.Annotations{Title: "List models", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)},
		},
		{
			Name:        hubrole.SetModelTool,
			Description: "Selects the model for future messages in one project conversation without sending a message. Running and already queued turns keep their models.",
			InputSchema: kit.InputSchema[SetModelArgs](),
			Annotations: tool.Annotations{Title: "Set conversation model", IdempotentHint: true, OpenWorldHint: new(false)},
		},
		{
			Name:        hubrole.ListWorkspacesTool,
			Description: "Lists the user's workspaces with their ids, names, folders and kinds. Work can be handed only to a project workspace, never to a hub.",
			InputSchema: kit.InputSchema[struct{}](),
			Annotations: tool.Annotations{Title: "List workspaces", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)},
		},
		{
			Name:        hubrole.ReadWorkspaceReadmeTool,
			Description: "Reads the current root README.md of a project workspace. Missing files yield empty content.",
			InputSchema: kit.InputSchema[ReadmeArgs](),
			Annotations: tool.Annotations{Title: "Read workspace README", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)},
		}, {
			Name: hubrole.StartConversationTool,
			Description: "Starts a conversation in a project workspace and sends it the first message, as the user would; the message is marked as sent by this hub. " +
				"The conversation runs as an ordinary one, under its workspace's permissions, and the user can follow and write to it. Returns its id.",
			InputSchema: kit.InputSchema[StartArgs](),
			Annotations: tool.Annotations{Title: "Start a conversation", OpenWorldHint: new(false)},
		},
		{
			Name: hubrole.SendMessageTool,
			Description: "Sends a message to a conversation in a project workspace, as the user would; the message is marked as sent by this hub. " +
				"It starts a turn there, or waits behind the turns already queued.",
			InputSchema: kit.InputSchema[SendArgs](),
			Annotations: tool.Annotations{Title: "Send a message", OpenWorldHint: new(false)},
		},
		{
			Name: hubrole.ListConversationsTool,
			Description: "Shows how conversations stand: status (idle, active, waitingOnApproval, waitingOnUserInput), queued turns, how the last turn ended, " +
				"whether the user has read the last answer, and its start. Without arguments it lists the conversations this hub workspace started, in any of its conversations; " +
				"pass conversations or a workspace to look up any of the user's conversations.",
			InputSchema: kit.InputSchema[ListArgs](),
			Annotations: tool.Annotations{Title: "List conversations", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)},
		},
		{
			Name:        hubrole.ReadConversationTool,
			Description: "Shows the messages of a conversation's latest turns: what was asked, what it answered, and the reports it got.",
			InputSchema: kit.InputSchema[ReadArgs](),
			Annotations: tool.Annotations{Title: "Read a conversation", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)},
		},
		{
			Name:        hubrole.AddTodoTool,
			Description: "Records a todo of the user's, open until it is handed out. Returns it with its id.",
			InputSchema: kit.InputSchema[AddTodoArgs](),
			Annotations: tool.Annotations{Title: "Add a todo", OpenWorldHint: new(false)},
		},
		{
			Name: hubrole.UpdateTodoTool,
			Description: "Changes one of the user's todos: its parent, title, status, notes, one-line result, or the conversation working on it. Fields left out stay as they are; " +
				"set done or dropped only when the work has ended, and give a done todo the result it has in one line.",
			InputSchema: kit.InputSchema[UpdateTodoArgs](),
			Annotations: tool.Annotations{Title: "Update a todo", OpenWorldHint: new(false)},
		},
		{
			Name:        hubrole.ListTodosTool,
			Description: "Lists the user's todos, the open and handed ones by default: the unfinished first, then the finished by when they ended.",
			InputSchema: kit.InputSchema[ListTodosArgs](),
			Annotations: tool.Annotations{Title: "List todos", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)},
		},
	}, nil
}

func (p *Provider) Invoke(ctx context.Context, c tool.Call) (kit.Result, error) {
	switch c.Tool {
	case hubrole.ReadWorkspaceReadmeTool:
		args, err := kit.DecodeArguments[ReadmeArgs](c.Arguments)
		if err != nil {
			return kit.Result{}, err
		}
		content, err := p.App.WorkspaceReadme(ctx, c.User, args.Workspace)
		if err != nil {
			return kit.Result{}, err
		}
		return kit.Result{Output: Readme{Content: content}}, nil
	case hubrole.ListModelsTool:
		models, first, _, err := p.App.Models(ctx, c.User)
		if err != nil {
			return kit.Result{}, err
		}
		if models == nil {
			models = []llm.Model{}
		}
		return kit.Result{Output: Models{Models: models, Default: first}}, nil
	case hubrole.SetModelTool:
		args, err := kit.DecodeArguments[SetModelArgs](c.Arguments)
		if err != nil {
			return kit.Result{}, err
		}
		if err := p.App.SetConversationModel(ctx, c.User, args.Conversation, args.Connection); err != nil {
			return kit.Result{}, err
		}
		return kit.Result{Output: args}, nil
	case hubrole.ListWorkspacesTool:
		return p.workspaces(ctx, c)
	case hubrole.StartConversationTool:
		return p.start(ctx, c)
	case hubrole.SendMessageTool:
		return p.send(ctx, c)
	case hubrole.ListConversationsTool:
		return p.list(ctx, c)
	case hubrole.ReadConversationTool:
		return p.read(ctx, c)
	case hubrole.AddTodoTool:
		return p.addTodo(ctx, c)
	case hubrole.UpdateTodoTool:
		return p.updateTodo(ctx, c)
	case hubrole.ListTodosTool:
		return p.listTodos(ctx, c)
	}
	return kit.Result{}, fmt.Errorf("%w: %s", kit.ErrUnknownTool, c.Tool)
}

func (p *Provider) workspaces(ctx context.Context, c tool.Call) (kit.Result, error) {
	var all []account.Workspace
	if err := p.St.Read(ctx, func(r store.Reader) (err error) { all, err = r.Workspaces(c.User); return err }); err != nil {
		return kit.Result{}, err
	}
	out := Workspaces{Workspaces: []Workspace{}}
	for _, w := range all {
		if w.Archived == nil {
			out.Workspaces = append(out.Workspaces, Workspace{ID: w.ID, Name: w.Name, Root: w.Root, Kind: w.Kind})
		}
	}
	return kit.Result{Output: out}, nil
}

func (p *Provider) start(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[StartArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	var w account.Workspace
	err = p.St.Read(ctx, func(r store.Reader) (err error) { w, err = r.Workspace(c.User, args.Workspace); return err })
	if errors.Is(err, store.ErrNotFound) {
		return kit.Result{}, fmt.Errorf("the user has no workspace %q; %s lists them", args.Workspace, hubrole.ListWorkspacesTool)
	}
	if err != nil {
		return kit.Result{}, err
	}
	if products.ForWorkspace(w.Kind).Managed() {
		return kit.Result{}, fmt.Errorf("workspace %s is reserved for %s; choose a project workspace", w.ID, w.Name)
	}
	handed, err := p.App.HandOff(ctx, c.User, app.HandOff{Connection: args.Connection, Workspace: w.ID, Title: args.Title, Message: args.Message, From: c.Thread, Todo: args.Todo})
	if err != nil {
		return kit.Result{}, err
	}
	out := Started{Connection: handed.Turn.Model.Connection, Conversation: handed.Thread.ID, Turn: handed.Turn.ID, Queued: !handed.InProgress}
	if handed.Todo != nil {
		linked := todoOf(*handed.Todo)
		out.Todo = &linked
	}
	return kit.Result{Output: out}, nil
}

func (p *Provider) send(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[SendArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	var to store.Thread
	var w account.Workspace
	err = p.St.Read(ctx, func(r store.Reader) (err error) {
		if to, err = owned(r, c.User, args.Conversation); err != nil {
			return err
		}
		w, err = r.Workspace(c.User, to.Workspace)
		return err
	})
	if err != nil {
		return kit.Result{}, err
	}
	if products.ForWorkspace(w.Kind).Managed() {
		return kit.Result{}, fmt.Errorf("workspace %s is reserved for %s; choose a project workspace", w.ID, w.Name)
	}
	turn, inProgress, err := p.App.Send(ctx, c.User, to.ID, app.Input{Connection: args.Connection, Text: args.Message, From: c.Thread})
	if err != nil {
		return kit.Result{}, err
	}
	return kit.Result{Output: Started{Connection: turn.Model.Connection, Conversation: to.ID, Turn: turn.ID, Queued: !inProgress}}, nil
}

func (p *Provider) list(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[ListArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	if args.After != "" && (args.Workspace == "" || len(args.Conversations) > 0) {
		return kit.Result{}, fmt.Errorf("after requires a workspace and no conversation ids")
	}
	out := Conversations{Conversations: []Status{}}
	err = p.St.Read(ctx, func(r store.Reader) error {
		ids := args.Conversations
		switch {
		case args.Workspace != "":
			filter := store.ThreadFilter{Workspace: &args.Workspace, Limit: maxListed}
			if args.After != "" {
				th, err := owned(r, c.User, args.After)
				if err != nil {
					return err
				}
				if th.Workspace != args.Workspace {
					return fmt.Errorf("after must belong to the requested workspace")
				}
				filter.After = &store.ThreadCursor{ID: th.ID, Updated: th.Updated, Created: th.Created}
			}
			threads, more, err := r.Threads(c.User, filter)
			if err != nil {
				return err
			}
			if more && len(threads) > 0 {
				out.More = true
				out.NextAfter = threads[len(threads)-1].ID
			}
			for _, th := range threads {
				ids = append(ids, th.ID)
			}
		case len(ids) == 0:
			calls, err := r.Calls(c.User, c.Workspace, hubrole.StartConversationTool)
			if err != nil {
				return err
			}
			ids = started(calls)
		}
		for _, id := range ids {
			st, err := status(r, c.User, id)
			if err != nil {
				return err
			}
			out.Conversations = append(out.Conversations, st)
		}
		return nil
	})
	if err != nil {
		return kit.Result{}, err
	}
	return kit.Result{Output: out}, nil
}

func started(calls []conversation.Item) []string {
	var ids []string
	for _, it := range calls {
		startedOne := it.Status == conversation.Done && it.Result != nil
		if !startedOne {
			continue
		}
		var s Started
		if json.Unmarshal(it.Result.Output, &s) == nil && s.Conversation != "" && !slices.Contains(ids, s.Conversation) {
			ids = append(ids, s.Conversation)
		}
	}
	return ids
}

func status(r store.Reader, user, id string) (Status, error) {
	th, err := owned(r, user, id)
	if err != nil {
		return Status{}, err
	}
	v, err := r.View(id)
	if err != nil {
		return Status{}, err
	}
	unread := th.Replied != nil && (th.Read == nil || th.Read.Before(*th.Replied))
	st := Status{Connection: app.InheritedConnection(th, v), ID: th.ID, Title: th.Title, Workspace: th.Workspace, Status: th.Status, Queued: len(v.Queued()),
		Updated: th.Updated.Format(minute), Unread: unread, Archived: th.Archived != nil}
	if n := len(v.Turns); n > 0 {
		st.LastTurn = ended(v.Turns[n-1].Ended)
	}
	for i := len(v.Items) - 1; i >= 0; i-- {
		if v.Items[i].Kind == conversation.ItemAgentMessage {
			st.LastAnswer = clip(v.Items[i].Text, answerRunes)
			break
		}
	}
	return st, nil
}

func (p *Provider) read(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[ReadArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	n := args.Turns
	if n == 0 {
		n = defaultReadTurns
	}
	var page store.Page
	err = p.St.Read(ctx, func(r store.Reader) (err error) {
		if _, err = owned(r, c.User, args.Conversation); err != nil {
			return err
		}
		page, err = r.RecentMessages(args.Conversation, min(n, maxReadTurns))
		return err
	})
	if err != nil {
		return kit.Result{}, err
	}
	out := Turns{Turns: []Turn{}}
	for _, t := range page.Turns {
		turn := Turn{Connection: t.Model.Connection, ID: t.ID, Queued: t.QueuedAt.Format(minute), Ended: ended(t.Ended), Messages: []Message{}}
		for _, it := range page.Items {
			if it.Turn != t.ID {
				continue
			}
			text := it.Text
			switch {
			case it.Kind == conversation.ItemReport && it.Result != nil:
				text = prompt.OutputText(it.Result.Output)
			case it.Kind != conversation.ItemUserMessage && it.Kind != conversation.ItemAgentMessage:
				continue
			}
			msg := Message{Kind: it.Kind, Text: clip(text, messageRunes)}
			if it.From != nil {
				msg.From = it.From.Thread
			}
			turn.Messages = append(turn.Messages, msg)
		}
		out.Turns = append(out.Turns, turn)
	}
	return kit.Result{Output: out}, nil
}

func (p *Provider) addTodo(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[AddTodoArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	t, err := p.App.AddTodo(ctx, c.User, args.Title, args.Notes, args.Parent)
	if err != nil {
		return kit.Result{}, err
	}
	return kit.Result{Output: todoOf(t)}, nil
}

func (p *Provider) updateTodo(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[UpdateTodoArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	change := app.TodoChange{Parent: args.Parent, Title: args.Title, Notes: args.Notes, Result: args.Result, Thread: args.Conversation}
	if args.Status != nil {
		status := account.TodoStatus(*args.Status)
		change.Status = &status
	}
	t, err := p.App.UpdateTodo(ctx, c.User, args.ID, change)
	if err != nil {
		return kit.Result{}, err
	}
	return kit.Result{Output: todoOf(t)}, nil
}

func (p *Provider) listTodos(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[ListTodosArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	statuses := make([]account.TodoStatus, 0, len(args.Statuses))
	for _, st := range args.Statuses {
		statuses = append(statuses, account.TodoStatus(st))
	}
	if len(statuses) == 0 {
		statuses = []account.TodoStatus{account.TodoOpen, account.TodoHanded}
	}
	listed, more, _, err := p.App.Todos(ctx, c.User, statuses, maxListed)
	if err != nil {
		return kit.Result{}, err
	}
	out := Todos{Todos: []Todo{}, More: more}
	for _, t := range listed {
		out.Todos = append(out.Todos, todoOf(t))
	}
	return kit.Result{Output: out}, nil
}

func owned(r store.Reader, user, id string) (store.Thread, error) {
	th, err := r.Thread(id)
	if err == nil && th.User != user {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		return store.Thread{}, fmt.Errorf("the user has no conversation %q", id)
	}
	return th, err
}

func clip(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + fmt.Sprintf(" [... %d more characters]", len(runes)-n)
}
