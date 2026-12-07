package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/skill"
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

type Reader interface {
	Users() ([]string, error)
	// UserList is every user with their name, by id.
	UserList() ([]account.User, error)
	User(id string) (account.User, error)
	Settings(user string) (account.Settings, error)
	Workspaces(user string) ([]account.Workspace, error)
	Workspace(user, id string) (account.Workspace, error)
	// Scratch is the scratch workspace of one of the user's environments.
	Scratch(user, environment string) (account.Workspace, error)
	Environments(user string) ([]account.Environment, error)
	Environment(user, id string) (account.Environment, error)
	EnvironmentInUse(user, id string) (bool, error)
	MCPServers(user string) ([]account.MCPServer, error)
	CronJobs(user, thread string) ([]CronJobView, error)
	CronJob(id string) (account.CronJob, error)
	Due(now time.Time) ([]account.CronJob, error)
	NextRun() (time.Time, bool, error)
	Threads(user string, f ThreadFilter) (threads []Thread, more bool, err error)
	Waiting(user string) ([]string, error)
	// WaitingOnClient are the threads with a call that waits for one of the
	// user's devices; every user's when user is empty.
	WaitingOnClient(user string) ([]string, error)
	Children(thread string) ([]Thread, error)
	Calls(user, workspace, tool string) ([]conversation.Item, error)
	Todos(user string, f TodoFilter) (todos []account.Todo, more bool, err error)
	Todo(user string, id int64) (account.Todo, error)
	Search(user string, terms []string, workspace string, limit int) (Found, error)
	Busy() (int64, error)
	Active(since time.Time) (int64, error)

	Thread(id string) (Thread, error)
	View(thread string) (conversation.View, error)
	Page(thread string, before int64, limit int) (page Page, more bool, err error)
	Runnable(limit int, except []string) ([]Runnable, error)
	Tasks(limit int, except []string) ([]Runnable, error)
	Task(id string) (Task, error)
	Seq() (int64, error)

	Memories(user string, places ...memory.Place) ([]memory.Memory, error)
	Memory(user, id string) (memory.Memory, error)
	MemoryState(user string) (memory.State, error)
	EndedTurns(user string, after memory.Cursor, limit int) ([]memory.Cursor, error)
	Unread(user string, after memory.Cursor) (int64, error)

	// Catalog is the deployment's providers and their models, keys
	// included, in order.
	Catalog() ([]account.ModelProvider, error)
	// CatalogSeq is the commit of the catalog in this read's snapshot.
	CatalogSeq() (int64, error)

	Skills(user string) ([]skill.Skill, error)
	Skill(user, name string) (skill.Skill, error)
	SkillFile(user, name, path string) ([]byte, error)
	SkillFiles(user, name string) ([]skill.File, error)

	// Prompt is what one model call of a thread was sent, and Prompts every
	// call of the thread, oldest first.
	Prompt(thread, call string) (Prompt, error)
	Prompts(thread string) ([]Prompt, error)

	// MissingUsage returns the modelResponded entries that have no usage row
	// yet, in (thread, seq) order after the given key. A thread of "" reads
	// every thread. The body is raw so the caller can skip an entry it cannot
	// read instead of failing the whole batch.
	MissingUsage(thread string, after UsageKey, limit int) (entries []UsageEntry, more bool, err error)
	UsageBuckets(user string, q UsageQuery) ([]UsageBucket, error)
	PresenceBuckets(user string, q PresenceQuery) ([]PresenceBucket, error)
}

type Tx interface {
	Reader
	// EnsureUser and CreateUser make a user with first, their first
	// environment, which is never removed.
	EnsureUser(id string, first account.Environment) error
	// CreateUser makes a user that does not exist yet, named.
	CreateUser(u account.User, first account.Environment) error
	SetUserName(id, name string) error
	SetSettings(user string, s account.Settings) error
	PutWorkspace(user string, w account.Workspace) error
	AddTodo(user string, t account.Todo) (account.Todo, error)
	PutTodo(user string, t account.Todo) error
	PutEnvironment(user string, e account.Environment) error
	KeepEnvironmentState(user, id string, state json.RawMessage) error
	DeleteEnvironment(user, id string) error
	PutMCPServer(user string, s account.MCPServer) error
	DeleteMCPServer(user, name string) error
	PutCronJob(j account.CronJob) error
	DeleteCronJob(id string) error
	PutMemory(m memory.Memory) error
	SetMemoryState(user string, s memory.State) error
	SetCatalog(providers []account.ModelProvider) error
	PutSkill(user string, p skill.Package) error
	DeleteSkill(user, name string) error
	PutPrompt(thread string, p Prompt) error
	PutUsage(u Usage) error
	PutPresence(p Presence) error
	DeleteThread(id string) error
	DeleteUser(id string) ([]string, error)
	CreateThread(t Thread) error
	UpdateThread(t Thread) error
	Append(thread string, entries ...conversation.Entry) (conversation.View, error)
	CreateTask(t Task) error
	StartTask(id string, at time.Time) error
	DeleteTask(id string) error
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
	User     string
	Head     int64
	Status   conversation.ThreadStatus
	Runnable bool
}

type Page struct {
	Turns []conversation.Turn
	Items []conversation.Item
}

type Runnable struct {
	ID     string
	User   string
	Thread string
}

type Task struct {
	ID      string
	User    string
	Thread  string
	Turn    string
	Item    string
	Call    json.RawMessage
	Created time.Time
	Started *time.Time
}

// Usage is one model response: a normal answer or a context compaction. It is
// derived from the modelResponded entries by a background consumer, never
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

// UsageEntry is a modelResponded entry that has no usage row yet.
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

// UsageKey is a position in the (thread, seq) order of entries.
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
