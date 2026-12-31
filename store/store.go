package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/skill"
)

var (
	ErrNotFound  = errors.New("store: not found")
	ErrShardLost = errors.New("store: a later holder of the shard writes to it now")
	// ErrCatalogSnapshot asks the caller to read again when its main and
	// deployment WAL snapshots span a concurrent catalog update.
	ErrCatalogSnapshot = errors.New("store: the model catalog changed during the read")
)

// ErrBusy is a change refused while a turn of what it changes is in progress
// or queued.
var ErrBusy = errors.New("store: a turn is in progress or queued")

type Store interface {
	Update(ctx context.Context, fn func(Tx) error) error
	Read(ctx context.Context, fn func(Reader) error) error
	Feed() *Feed
	Fence(epoch int64) error
	Close() error
}

// UserReader reads the deployment's users and the settings of one of them.
// Reader and Tx are the whole view of the store; this is one part of it.
type UserReader interface {
	UserIDs() ([]string, error)
	// ListUsers returns users with their names, ordered by ID.
	ListUsers() ([]account.User, error)
	User(id string) (account.User, error)
	Settings(user string) (account.Settings, error)
}

// UserWriter writes users and their settings. Reader and Tx are the whole view
// of the store; this is one part of the writes Tx adds.
type UserWriter interface {
	// EnsureUser and CreateUser make a user with first, their first
	// environment, which is never removed.
	EnsureUser(id string, first account.Environment) error
	// CreateUser makes a user that does not exist yet, named.
	CreateUser(u account.User, first account.Environment) error
	SetUserName(id, name string) error
	SetSettings(user string, s account.Settings) error
	DeleteUser(id string) ([]string, error)
}

// EnvironmentReader reads a user's environments and their MCP servers. Reader
// and Tx are the whole view of the store; this is one part of it.
type EnvironmentReader interface {
	Environments(user string) ([]account.Environment, error)
	Environment(user, id string) (account.Environment, error)
	EnvironmentInUse(user, id string) (bool, error)
	MCPServers(user string) ([]account.MCPServer, error)
}

// EnvironmentWriter writes a user's environments and their MCP servers. Reader
// and Tx are the whole view of the store; this is one part of the writes Tx
// adds.
type EnvironmentWriter interface {
	PutEnvironment(user string, e account.Environment) error
	KeepEnvironmentState(user, id string, state json.RawMessage) error
	DeleteEnvironment(user, id string) error
	PutMCPServer(user string, s account.MCPServer) error
	DeleteMCPServer(user, name string) error
}

// WorkspaceReader reads a user's workspaces, the scratch one included. Reader
// and Tx are the whole view of the store; this is one part of it.
type WorkspaceReader interface {
	Workspaces(user string) ([]account.Workspace, error)
	Workspace(user, id string) (account.Workspace, error)
	// Scratch is the scratch workspace of one of the user's environments.
	Scratch(user, environment string) (account.Workspace, error)
}

// WorkspaceWriter writes workspaces. Reader and Tx are the whole view of the
// store; this is one part of the writes Tx adds.
type WorkspaceWriter interface {
	PutWorkspace(user string, w account.Workspace) error
}

// CronReader reads a user's cron jobs, the ones that are due and the next run
// of any job. Reader and Tx are the whole view of the store; this is one part
// of it.
type CronReader interface {
	CronJobs(user, thread string) ([]CronJobView, error)
	CronJob(id string) (account.CronJob, error)
	Due(now time.Time) ([]account.CronJob, error)
	NextRun() (time.Time, bool, error)
}

// CronWriter writes cron jobs. Reader and Tx are the whole view of the store;
// this is one part of the writes Tx adds.
type CronWriter interface {
	PutCronJob(j account.CronJob) error
	DeleteCronJob(id string) error
}

// ConversationReader reads threads, turns and items: the conversations
// themselves. Reader and Tx are the whole view of the store; this is one part
// of it.
type ConversationReader interface {
	Threads(user string, f ThreadFilter) (threads []Thread, more bool, err error)
	Waiting(user string) ([]string, error)
	// WaitingOnClient are the threads with a call that waits for one of the
	// user's devices; every user's when user is empty.
	WaitingOnClient(user string) ([]string, error)
	Children(thread string) ([]Thread, error)
	Calls(user, workspace, tool string) ([]conversation.Item, error)
	Search(user string, terms []string, workspace string, limit int) (Found, error)
	Thread(id string) (Thread, error)
	View(thread string) (conversation.View, error)
	// WorkingView contains open turns with their items and responses, plus
	// only the most recent ended turn header. Never use it for full history.
	WorkingView(thread string) (conversation.View, error)
	// PromptView retains the active turn, replayable history and context
	// that survives compaction. Pass the active turn from this snapshot.
	PromptView(thread string, active conversation.Turn) (conversation.View, error)
	// RecentMessages returns the latest turns with user messages, agent
	// messages and reports, in chronological order.
	RecentMessages(thread string, limit int) (Page, error)
	LookupItem(thread, id string) (conversation.Item, bool, error)
	Attachment(thread, id string) (conversation.Attachment, error)
	LookupTurn(thread, id string) (conversation.Turn, bool, error)
	ItemTurn(thread, item string) (string, error)
	HasUserImages(thread string) (bool, error)
	Page(thread string, before int64, limit int) (page Page, more bool, err error)
}

// ConversationWriter writes threads and the entries appended to their
// conversations. Reader and Tx are the whole view of the store; this is one
// part of the writes Tx adds.
type ConversationWriter interface {
	CreateThread(t Thread) error
	UpdateThread(t Thread) error
	Append(thread string, entries ...conversation.Entry) (conversation.View, error)
	// Advance applies the same checks and projections, returning no history.
	Advance(thread string, entries ...conversation.Entry) error
	DeleteThread(id string) error
}

type ThreadOrder uint8

const (
	RunnableSince ThreadOrder = iota
	RootsFirst
)

// SchedulerReader reads the queue the scheduler works through: runnable
// threads and the tasks of deferred calls. Reader and Tx are the whole view of
// the store; this is one part of it.
type SchedulerReader interface {
	// Runnable is the legacy roots-first query. Schedulers choose an explicit order with RunnableBy.
	Runnable(limit int, except []string) ([]Runnable, error)
	RunnableBy(limit int, except []string, order ThreadOrder) ([]Runnable, error)
	// Tasks is ordered by creation time, then ID.
	Tasks(limit int, except []string) ([]Runnable, error)
	Task(id string) (Task, error)
}

// SchedulerWriter claims a background tool immediately before invocation.
// TaskLaunched and TaskReported maintain the queue on the launching item.
type SchedulerWriter interface {
	StartTask(id string, at time.Time) error
}

// TodoReader reads a user's todos. Reader and Tx are the whole view of the
// store; this is one part of it.
type TodoReader interface {
	Todos(user string, f TodoFilter) (todos []account.Todo, more bool, err error)
	Todo(user string, id int64) (account.Todo, error)
}

// TodoWriter writes todos. Reader and Tx are the whole view of the store; this
// is one part of the writes Tx adds.
type TodoWriter interface {
	AddTodo(user string, t account.Todo) (account.Todo, error)
	PutTodo(user string, t account.Todo) error
}

// MemoryEmbedding contains little-endian float32 components, without any note text.
type MemoryEmbedding struct {
	MemoryID string
	Vector   []byte
}

// MemoryReader reads memories and how far they have been extracted. Reader and
// Tx are the whole view of the store; this is one part of it.
type MemoryReader interface {
	MissingEmbeddings(model, after string, limit int) ([]memory.Memory, error)
	MemoryEmbeddings(user, model string, places ...memory.Place) ([]MemoryEmbedding, error)
	Memories(user string, places ...memory.Place) ([]memory.Memory, error)
	Memory(user, id string) (memory.Memory, error)
	MemoryState(user string) (memory.State, error)
	ReviewTurns(user string, through memory.Cursor) ([]memory.Cursor, error)
	LearningView(thread, turn string, after int64) (conversation.View, error)
	EndedTurns(user string, after memory.Cursor, limit int) ([]memory.Cursor, error)
	PendingTurns(user string, after memory.Cursor) (int64, error)
}

// MemoryWriter writes memories and their extraction state. Reader and Tx are
// the whole view of the store; this is one part of the writes Tx adds.
type MemoryWriter interface {
	PutMemoryEmbedding(source memory.Memory, model string, vector []byte) error
	PutMemory(m memory.Memory) error
	UseMemories(user string, ids []string, at time.Time) error
	SetMemoryState(user string, s memory.State) error
}

// CatalogReader reads the deployment's model catalog. Reader and Tx are the
// whole view of the store; this is one part of it.
type CatalogReader interface {
	// Catalog is the deployment's providers and their models, keys
	// included, in order.
	Catalog() ([]account.ModelProvider, error)
	// CatalogSeq is the commit of the catalog in this read's snapshot.
	CatalogSeq() (int64, error)
}

// CatalogWriter writes the model catalog. Reader and Tx are the whole view of
// the store; this is one part of the writes Tx adds.
type CatalogWriter interface {
	SetCatalog(providers []account.ModelProvider) error
}

// SkillReader reads a user's skills and their files. Reader and Tx are the
// whole view of the store; this is one part of it.
type SkillReader interface {
	SkillCatalog(user, role string) ([]skill.Summary, error)
	Skills(user string) ([]skill.Skill, error)
	Skill(user, name string) (skill.Skill, error)
	SkillFile(user, name, path string) ([]byte, error)
	SkillFiles(user, name string) ([]skill.File, error)
}

// SkillWriter writes skills. Reader and Tx are the whole view of the store;
// this is one part of the writes Tx adds.
type SkillWriter interface {
	PutSkill(user string, p skill.Package) error
	DeleteSkill(user, name string) error
}

// PromptReader reads what the model calls of a thread were sent. Reader and Tx
// are the whole view of the store; this is one part of it.
type PromptReader interface {
	// Prompt is what one model call of a thread was sent, and Prompts every
	// call of the thread, oldest first.
	Prompt(thread, call string) (Prompt, error)
	Prompts(thread string) ([]Prompt, error)
}

// PromptWriter writes the prompts of model calls. Reader and Tx are the whole
// view of the store; this is one part of the writes Tx adds.
type PromptWriter interface {
	PutPrompt(thread string, p Prompt) error
}

// SnapshotReader reads a turn's workspace snapshots. Reader and Tx are the
// whole view of the store; this is one part of it.
type SnapshotReader interface {
	// Snapshot is a turn's workspace state at one phase, and Snapshots both
	// of them, start first.
	Snapshot(thread, turn string, phase SnapshotPhase) (Snapshot, error)
	Snapshots(thread, turn string) ([]Snapshot, error)
}

// SnapshotWriter writes a turn's workspace snapshots. Reader and Tx are the
// whole view of the store; this is one part of the writes Tx adds.
type SnapshotWriter interface {
	PutSnapshot(s Snapshot) error
	// ReplaceSnapshot stores an end snapshot again: an end taken before the
	// turn was marked ended can be stale, and the real end must correct it.
	ReplaceSnapshot(s Snapshot) error
}

// UsageReader reads model usage: the responses not counted yet and the buckets
// of the ones that are. Reader and Tx are the whole view of the store; this is
// one part of it.
type UsageReader interface {
	// MissingUsage returns the stored responses that have no usage row
	// yet, in (thread, seq) order after the given key. A thread of "" reads
	// every thread. The body is raw so the caller can skip an entry it cannot
	// read instead of failing the whole batch.
	MissingUsage(thread string, after UsageKey, limit int) (entries []UsageEntry, more bool, err error)
	UsageBuckets(user string, q UsageQuery) ([]UsageBucket, error)
}

// UsageWriter writes the usage of model responses. Reader and Tx are the whole
// view of the store; this is one part of the writes Tx adds.
type UsageWriter interface {
	PutUsage(u Usage) error
}

// PresenceReader reads the time users spent in the app. Reader and Tx are the
// whole view of the store; this is one part of it.
type PresenceReader interface {
	PresenceBuckets(user string, q PresenceQuery) ([]PresenceBucket, error)
}

// PresenceWriter writes the time users spent in the app. Reader and Tx are the
// whole view of the store; this is one part of the writes Tx adds.
type PresenceWriter interface {
	PutPresence(p Presence) error
}

// FeedReader reads where the change feed of the deployment stands. Reader and
// Tx are the whole view of the store; this is one part of it.
type FeedReader interface {
	Seq() (int64, error)
}

// DeploymentReader reads the deployment as a whole: the turns in progress or
// queued and the users active since a time. Reader and Tx are the whole view
// of the store; this is one part of it.
type DeploymentReader interface {
	Busy() (int64, error)
	Active(since time.Time) (int64, error)
}

// Reader is everything a read sees: the whole view of the store, made of the
// domain readers above.
type Reader interface {
	UserReader
	EnvironmentReader
	WorkspaceReader
	CronReader
	ConversationReader
	SchedulerReader
	TodoReader
	MemoryReader
	CatalogReader
	SkillReader
	PromptReader
	SnapshotReader
	UsageReader
	PresenceReader
	FeedReader
	DeploymentReader
}

// Tx is a write transaction: the whole view Reader gives, plus one writer per
// domain that has writes.
type Tx interface {
	Reader
	UserWriter
	EnvironmentWriter
	WorkspaceWriter
	CronWriter
	ConversationWriter
	SchedulerWriter
	TodoWriter
	MemoryWriter
	CatalogWriter
	SkillWriter
	PromptWriter
	SnapshotWriter
	UsageWriter
	PresenceWriter
}

// Prompt is one model call as it was sent: the parts of its system prompt,
// its messages and its tool specs, as text. The text of a part is stored once
// per thread, so a call that carries it again costs only its id.
type Prompt struct {
	Call     string
	Turn     string
	Model    string
	At       time.Time
	Tokens   int
	System   []string
	Messages []string
	Tools    string
}

type Thread struct {
	account.Thread
	WorkspaceCurrent *bool // nil unless the workspace designates one current thread
	User             string
	Head             int64
	Status           conversation.ThreadStatus
	Runnable         bool
}

type Page struct {
	Turns []conversation.Turn
	Items []conversation.Item
}

type Runnable struct {
	Child  bool // A subagent follows root threads in the scheduler queue.
	ID     string
	User   string
	Thread string
	// Turn is the turn a queued thread will run; empty for a task.
	Turn string
}

// Task is the pending background invocation projected from a tool call item.
type Task struct {
	ID      string
	User    string
	Thread  string
	Turn    string
	Item    string
	Call    conversation.ToolCall
	Caller  json.RawMessage
	Created time.Time
	Started *time.Time
}

// Usage is one model response: a normal answer or a context compaction. It is
// derived from committed responses by a background consumer, never
// written on the path that appends them.
type Usage struct {
	ID        string
	Thread    string
	Seq       int64
	User      string
	Workspace string
	Turn      string
	Item      string
	At        time.Time
	Source    UsageSource
	Provider  string
	Model     string
	Tokens    conversation.Usage
}

type UsageSource string

const (
	UsageResponse   UsageSource = "response"
	UsageCompaction UsageSource = "compaction"
)

// UsageEntry is a response without a usage row. Body encodes conversation.Response.
type UsageEntry struct {
	Thread    string
	Seq       int64
	User      string
	Workspace string
	Turn      string
	Item      string
	At        time.Time
	Body      []byte
}

// UsageKey is a position in the (thread, seq) order of responses.
type UsageKey struct {
	Thread string
	Seq    int64
}

type UsageGroup string

const (
	UsageByDay        UsageGroup = "day"
	UsageByWorkspace  UsageGroup = "workspace"
	UsageByProvider   UsageGroup = "provider"
	UsageByConnection UsageGroup = "connection"
	UsageByModel      UsageGroup = "model"
)

var UsageGroups = []UsageGroup{UsageByDay, UsageByWorkspace, UsageByProvider, UsageByConnection, UsageByModel}

type UsageQuery struct {
	From, To time.Time
	Group    UsageGroup
	// OffsetMinutes is how many minutes east of UTC the days of a day grouping
	// start, so a client shows the days of its own time zone.
	OffsetMinutes int
}

// UsageBucket is one bucket of the aggregation. Calls is how many model
// responses it adds up.
type UsageBucket struct {
	Key      string
	Provider string
	Calls    int64
	Tokens   conversation.Usage
}

// Presence is one stretch of time the user spent in the app, as the desktop
// client observed it. The client writes a stretch when it ends and may write
// the same id again with a later end: the row is then extended, never moved.
type Presence struct {
	ID        string
	User      string
	Thread    string
	Workspace string
	State     PresenceState
	Start     time.Time
	End       time.Time
}

// PresenceState is what the app was showing while a stretch was recorded: the
// thread the user was on, the app without a thread, or neither because the
// app was not in front.
type PresenceState string

const (
	PresenceSeen      PresenceState = "seen"
	PresenceInApp     PresenceState = "in_app"
	PresenceElsewhere PresenceState = "elsewhere"
)

var PresenceStates = []PresenceState{PresenceSeen, PresenceInApp, PresenceElsewhere}

type PresenceGroup string

const (
	PresenceByThread    PresenceGroup = "thread"
	PresenceByWorkspace PresenceGroup = "workspace"
	PresenceByDay       PresenceGroup = "day"
	PresenceByApp       PresenceGroup = "app"
)

var PresenceGroups = []PresenceGroup{PresenceByThread, PresenceByWorkspace, PresenceByDay, PresenceByApp}

// PresenceQuery sums the time the user spent over a half-open range. From and
// To clip a stretch that crosses them, so the buckets of adjacent ranges add
// up. A day grouping splits a stretch at the days of the caller's time zone;
// an app grouping returns a single bucket keyed "".
type PresenceQuery struct {
	From, To time.Time
	Group    PresenceGroup
	// OffsetMinutes is how many minutes east of UTC the days of a day grouping
	// start, so a client sees the days of its own time zone.
	OffsetMinutes int
}

// PresenceBucket is a stretch of time per group key: a thread ID, a
// workspace ID, a day (YYYY-MM-DD in the caller's time zone) or "" for the
// app as a whole.
type PresenceBucket struct {
	Key     string
	Seconds int64
}

// Event is a committed change. One of no user is the deployment's, as a
// change to the catalog is, and every subscriber hears it.
type Event struct {
	Seq    int64
	User   string
	Thread string
	Change *Change
	Owned  *Owned
	Delta  *Delta
}

type Owned struct {
	Settings           *account.Settings
	Workspace          *account.Workspace
	Environment        *account.Environment
	EnvironmentDeleted string
	MCPServer          *account.MCPServer
	MCPServerDeleted   string
	CronJob            *CronJobView
	CronJobDeleted     string
	Memory             *memory.Memory
	Todo               *account.Todo
	Skill              *skill.Skill
	SkillDeleted       string
	// Catalog is the deployment's catalog after a change, keys included.
	Catalog *[]account.ModelProvider
	// User is a user after they were made or renamed. Its event is the
	// deployment's: the operator lists every user.
	User *account.User
}

type Change struct {
	Entries []conversation.Entry
	Items   []conversation.Item
	Turns   []conversation.Turn
	Header  *Thread
	Deleted bool
	Active  string
}

type Delta struct {
	Turn   string
	Item   string
	Kind   conversation.ItemKind
	Text   string
	Offset int
}

// TodoFilter picks the todos to read: the given statuses, or all of them when none are given, and at most
// Limit of them, or all when Limit is 0.
type TodoFilter struct {
	Statuses []account.TodoStatus
	Limit    int
}

type ThreadFilter struct {
	Workspace *string
	Archived  bool
	After     *ThreadCursor
	Limit     int
}

type ThreadCursor struct {
	Updated time.Time
	Created time.Time
	ID      string
}

type Found struct {
	Threads  []Thread
	Messages []Hit
	CronJobs []CronJobView
}

type CronJobView struct {
	account.CronJob
	Title     string
	Workspace string
	Archived  bool
	LastTurn  string
	LastRun   *time.Time
}

type Hit struct {
	Thread  string
	Title   string
	Item    string
	Turn    string
	Seq     int64
	Kind    conversation.ItemKind
	Snippet string
	At      time.Time
}

// UserThread conceals conversations owned by other users.
func UserThread(r Reader, user, id string) (Thread, error) {
	th, err := r.Thread(id)
	if err != nil {
		return Thread{}, err
	}
	if th.User != user {
		return Thread{}, fmt.Errorf("thread %s: %w", id, ErrNotFound)
	}
	return th, nil
}
