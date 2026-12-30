package conversation

import (
	"encoding/json"
	"time"

	"github.com/ollupi/ollupi/pkg/llm"
)

type Entry struct {
	Seq  int64
	Turn string
	Item string
	At   time.Time
	Body Body
}

type Body interface{ kind() EntryKind }

type EntryKind string

const (
	KindTurnQueued      EntryKind = "turnQueued"
	KindTurnEnded       EntryKind = "turnEnded"
	KindUserMessage     EntryKind = "userMessage"
	KindAgentMessage    EntryKind = "agentMessage"
	KindReasoning       EntryKind = "reasoning"
	KindModelResponded  EntryKind = "modelResponded"
	KindModelFailed     EntryKind = "modelFailed"
	KindToolCall        EntryKind = "toolCall"
	KindApprovalAsked   EntryKind = "approvalAsked"
	KindDecided         EntryKind = "decided"
	KindToolStarted     EntryKind = "toolStarted"
	KindInputAsked      EntryKind = "inputAsked"
	KindAnswered        EntryKind = "answered"
	KindClientAsked     EntryKind = "clientAsked"
	KindClientDescribed EntryKind = "clientDescribed"
	KindToolResult      EntryKind = "toolResult"
	KindChildLaunched   EntryKind = "childLaunched"
	KindChildReported   EntryKind = "childReported"
	KindTaskLaunched    EntryKind = "taskLaunched"
	KindTaskReported    EntryKind = "taskReported"
	KindCompacted       EntryKind = "compacted"
	KindRecalled        EntryKind = "recalled"
	KindNotice          EntryKind = "notice"
)

func KindOf(b Body) EntryKind { return b.kind() }

type TurnQueued struct {
	Model   llm.Model
	Role    string
	CronJob string
	// Device is the user's device the turn was sent from, whose tools its
	// calls go to first; empty when none sent it, as a scheduled task.
	Device string
}

type TurnEnded struct {
	Status End
	Reason string
}

type End string

const (
	Completed   End = "completed"
	Failed      End = "failed"
	Interrupted End = "interrupted"
)

var Ends = []End{Completed, Failed, Interrupted}

type UserMessage struct {
	Text        string
	Attachments []Attachment
	// From is the conversation that sent the message on the user's behalf; nil when the user wrote it.
	From *Sender
}

// Sender is a conversation that sent a message on the user's behalf, with its title when it sent it.
type Sender struct {
	// Keep the historical JSON key for replay of existing review handoffs.
	Review bool `json:"radar,omitempty"`
	Thread string
	Title  string
}

type AgentMessage struct {
	Text     string
	Response string
}

type Reasoning struct {
	Text     string
	Response string
	Started  time.Time
	Ended    time.Time
}

type ModelResponded struct {
	Response   string
	Usage      Usage
	Stats      ContextStats
	Native     []byte
	Compaction bool
	Truncated  *Truncation `json:",omitempty"`
	Recovery   bool        `json:",omitempty"`
}

// Truncation marks a response that did not finish the model's step: the output
// limit cut it off, or, with StoppedEmpty, it ended with no answer and no call.
// It holds only the new visible fragment. No partial tool arguments,
// provider-native message or private reasoning may enter replay from here.
type Truncation struct {
	StoppedEmpty      bool `json:",omitempty"`
	RequestedOutput   int
	RequestedThinking int `json:",omitempty"` // Legacy records only.
	ReasoningTokens   int64
	ReasoningRunes    int `json:",omitempty"`
	Kind              string
	Item              string
	Text              string
}

type ModelFailed struct {
	Error string
}

type ToolCall struct {
	Call        string
	Tool        string
	Server      string
	Arguments   string
	Response    string
	Annotations json.RawMessage
	Prepared    json.RawMessage
}

type ApprovalAsked struct {
	Approval  string
	Reason    string
	Rule      string
	Content   string
	Suggested []string
	Escalated bool
}

type Decided struct {
	Decision Decision
	By       string
}

type ToolStarted struct{}

type InputAsked struct {
	Request json.RawMessage
}

// ClientStage is what a call that runs on one of the user's devices waits
// for: the device to say what the call would touch (describe), or to run it
// (call).
type ClientStage string

const (
	ClientDescribe ClientStage = "describe"
	ClientCall     ClientStage = "call"
)

var ClientStages = []ClientStage{ClientDescribe, ClientCall}

// ClientAsked hands a call to one of the user's devices, which picks it up
// from the conversation and answers by the deadline; the turn waits, holding
// no slot.
type ClientAsked struct {
	Stage ClientStage
	// Device is the id of the device that is to answer, and DeviceName what
	// it calls itself; every other device leaves the call alone.
	Device     string
	DeviceName string
	// Moved is the name of the device the thread's earlier calls of the
	// same provider ran on, when this one goes to another.
	Moved string
	// Match is what the call was judged by, from the description: the device
	// runs it only while what it acts on still matches.
	Match string
	// Files are the paths in the environment the call names, which the
	// device may read.
	Files    []string
	Deadline time.Time
}

// ClientDescribed is a device's description of a call it was asked to
// describe: what the permission rules judge it by.
type ClientDescribed struct {
	Text  string
	Match string
}

type Answered struct {
	Output  json.RawMessage
	Skipped bool
}

type ToolResult struct {
	Attachments []Attachment `json:",omitempty"`
	Output      json.RawMessage
	Artifacts   []Artifact
	Error       string
	Declined    bool
	// A launch receipt can defer the next model call until its report.
	// Older receipts omit this flag and let the caller continue.
	WaitForReport bool `json:",omitempty"`
}

type ChildLaunched struct {
	Child string
}

type ChildReported struct {
	Launch string
	Child  string
	Task   string
	Output json.RawMessage
	Error  string
}

type TaskLaunched struct {
	Task string
	// Caller is private execution metadata for the pending item only.
	// It must not become part of the permanent transcript.
	Caller json.RawMessage `json:"-"`
}

type TaskReported struct {
	Launch string
	Task   string
	Output json.RawMessage
	Error  string
}

type Compacted struct {
	Summary string
	Through int64
	// ThroughSeq is the seq of the last item the summary covers; the items
	// after it are kept in the transcript as they were.
	ThroughSeq int64
	Response   string
	Stats      ContextStats
}

type Recalled struct {
	Text     string
	Memories []MemoryRef
}

type Notice struct {
	Text string
}

func (TurnQueued) kind() EntryKind      { return KindTurnQueued }
func (TurnEnded) kind() EntryKind       { return KindTurnEnded }
func (UserMessage) kind() EntryKind     { return KindUserMessage }
func (AgentMessage) kind() EntryKind    { return KindAgentMessage }
func (Reasoning) kind() EntryKind       { return KindReasoning }
func (ModelResponded) kind() EntryKind  { return KindModelResponded }
func (ModelFailed) kind() EntryKind     { return KindModelFailed }
func (ToolCall) kind() EntryKind        { return KindToolCall }
func (ApprovalAsked) kind() EntryKind   { return KindApprovalAsked }
func (Decided) kind() EntryKind         { return KindDecided }
func (ToolStarted) kind() EntryKind     { return KindToolStarted }
func (InputAsked) kind() EntryKind      { return KindInputAsked }
func (Answered) kind() EntryKind        { return KindAnswered }
func (ClientAsked) kind() EntryKind     { return KindClientAsked }
func (ClientDescribed) kind() EntryKind { return KindClientDescribed }
func (ToolResult) kind() EntryKind      { return KindToolResult }
func (ChildLaunched) kind() EntryKind   { return KindChildLaunched }
func (ChildReported) kind() EntryKind   { return KindChildReported }
func (TaskLaunched) kind() EntryKind    { return KindTaskLaunched }
func (TaskReported) kind() EntryKind    { return KindTaskReported }
func (Compacted) kind() EntryKind       { return KindCompacted }
func (Recalled) kind() EntryKind        { return KindRecalled }
func (Notice) kind() EntryKind          { return KindNotice }

type Decision string

const (
	Accept           Decision = "accept"
	AcceptForSession Decision = "acceptForSession"
	AcceptAlways     Decision = "acceptAlways"
	Decline          Decision = "decline"
)

var Decisions = []Decision{Accept, AcceptForSession, AcceptAlways, Decline}

type Attachment struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	File     string `json:"file"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Tokens   int    `json:"tokens"`
}

type Artifact struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

type Usage struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
}

func (u Usage) Plus(v Usage) Usage {
	return Usage{u.InputTokens + v.InputTokens, u.CachedInputTokens + v.CachedInputTokens,
		u.CacheWriteInputTokens + v.CacheWriteInputTokens, u.OutputTokens + v.OutputTokens}
}

// ContextStats is the context a model call was built from. Connection is the
// API and model that answered, "api/name", which a usage row keeps after the
// API is removed.
type ContextStats struct {
	Model            string       `json:"model,omitempty"`
	Connection       string       `json:"connection,omitempty"`
	BudgetTokens     int          `json:"budgetTokens"`
	CompactAtTokens  int          `json:"compactAtTokens"`
	SystemTokens     int          `json:"systemTokens"`
	MessagesTokens   int          `json:"messagesTokens"`
	MemoryTokens     int          `json:"memoryTokens,omitempty"`
	GlobalMemory     *MemoryStats `json:"globalMemory,omitempty"`
	LocalMemory      *MemoryStats `json:"localMemory,omitempty"`
	ToolsTokens      int          `json:"toolsTokens"`
	EstimatedTokens  int          `json:"estimatedTokens"`
	CalibratedTokens int          `json:"calibratedTokens,omitempty"`
}

type MemoryStats struct {
	Tokens int      `json:"tokens"`
	IDs    []string `json:"ids"`
}

const GlobalScope = "global"

type MemoryRef struct {
	ID          string `json:"id"`
	Topic       string `json:"topic,omitempty"`
	Text        string `json:"text"`
	Scope       string `json:"scope"`
	WorkspaceID string `json:"workspaceId,omitempty"`
}
