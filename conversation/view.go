package conversation

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ollupi/ollupi/pkg/llm"
)

// IsContinuation identifies requests that refer back to the last substantive
// user input when choosing memories. The prompt projection uses the same rule.
func IsContinuation(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "继续", "继续吧", "继续。", "continue", "go on", "keep going":
		return true
	}
	return false
}

type View struct {
	Head      int64
	Turns     []Turn
	Items     []Item
	Responses []Response

	turn map[string]int
	item map[string]int
}

type Turn struct {
	ID        string
	Model     llm.Model
	Role      string
	CronJob   string
	Device    string
	QueuedAt  time.Time
	Ended     *Ending
	Usage     Usage
	Responses []ResponseUsage `json:"-"` // Derived from responses, never persisted in the turn.
}

type ResponseUsage struct {
	Response string
	Usage    Usage
	Stats    ContextStats
}

type Ending struct {
	Status End
	Reason string
	At     time.Time
}

type Response struct {
	ID         string
	Turn       string
	Seq        int64
	Usage      Usage
	Stats      ContextStats
	Native     []byte
	Compaction bool
	Truncated  *Truncation `json:",omitempty"`
	Recovery   bool        `json:",omitempty"`
}

type ItemKind string

const (
	ItemUserMessage  ItemKind = "userMessage"
	ItemAgentMessage ItemKind = "agentMessage"
	ItemReasoning    ItemKind = "reasoning"
	ItemToolCall     ItemKind = "toolCall"
	ItemReport       ItemKind = "agentReport"
	ItemCompaction   ItemKind = "contextCompaction"
	ItemMemory       ItemKind = "memoryContext"
	ItemError        ItemKind = "error"
	ItemNotice       ItemKind = "notice"
)

var ItemKinds = []ItemKind{ItemUserMessage, ItemAgentMessage, ItemReasoning, ItemToolCall, ItemReport, ItemCompaction, ItemMemory, ItemError, ItemNotice}

type ItemStatus string

const (
	Pending    ItemStatus = "pending"
	InProgress ItemStatus = "inProgress"
	Done       ItemStatus = "completed"
	Errored    ItemStatus = "failed"
	Declined   ItemStatus = "declined"
)

var ItemStatuses = []ItemStatus{Pending, InProgress, Done, Errored, Declined}

type Item struct {
	ID          string
	Turn        string
	Kind        ItemKind
	Status      ItemStatus
	Seq         int64
	Updated     int64
	StartedAt   time.Time
	CompletedAt *time.Time
	Text        string
	Attachments []Attachment
	From        *Sender
	Response    string
	Call        *ToolCall
	Approval    *Approval
	Input       *InputRequest
	Client      *ClientRequest
	Result      *Result
	Error       string
	Child       string
	Task        string
	Reported    bool
	Launch      string
	// WaitForReport blocks the next model call until this tool reports or the user steers.
	WaitForReport bool `json:",omitempty"`
	Through       int64
	// ThroughSeq is the seq the summary reaches: what follows it in the history is
	// kept verbatim, so the newest turns survive a compaction.
	ThroughSeq int64
	Stats      *ContextStats
	Memories   []MemoryRef
}

type Approval struct {
	ApprovalAsked
	AskedAt   time.Time
	Decision  Decision
	By        string
	DecidedAt *time.Time
}

func (a Approval) Decisions() []Decision {
	switch {
	case a.Rule != "":
		return []Decision{Accept, Decline}
	case len(a.Suggested) == 0:
		return []Decision{Accept, AcceptForSession, Decline}
	}
	return []Decision{Accept, AcceptForSession, AcceptAlways, Decline}
}

type InputRequest struct {
	Request  json.RawMessage
	AskedAt  time.Time
	Answered bool
}

// ClientRequest is what a call that runs on one of the user's devices last
// asked of it, and the device's description once it gave one.
type ClientRequest struct {
	ClientAsked
	AskedAt   time.Time
	Described *ClientDescribed
}

type Result struct {
	Output    json.RawMessage
	Artifacts []Artifact
}

func (v *View) Apply(e Entry) {
	if v.turn == nil {
		v.index()
	}
	v.Head = e.Seq
	switch b := e.Body.(type) {
	case TurnQueued:
		v.turn[e.Turn] = len(v.Turns)
		v.Turns = append(v.Turns, Turn{ID: e.Turn, Model: b.Model, Role: b.Role, CronJob: b.CronJob, Device: b.Device, QueuedAt: e.At})
	case TurnEnded:
		v.Turns[v.turn[e.Turn]].Ended = &Ending{Status: b.Status, Reason: b.Reason, At: e.At}
	case UserMessage:
		v.add(e, Item{Kind: ItemUserMessage, Status: Done, Text: b.Text, Attachments: b.Attachments, From: b.From})
	case AgentMessage:
		v.add(e, Item{Kind: ItemAgentMessage, Status: Done, Text: b.Text, Response: b.Response})
	case Reasoning:
		v.add(e, Item{Kind: ItemReasoning, Status: Done, Text: b.Text, Response: b.Response})
		it := &v.Items[v.item[e.Item]]
		it.StartedAt, it.CompletedAt = b.Started, &b.Ended
	case ModelResponded:
		v.Responses = append(v.Responses, Response{ID: b.Response, Turn: e.Turn, Seq: e.Seq, Usage: b.Usage, Stats: b.Stats, Native: b.Native, Compaction: b.Compaction, Truncated: b.Truncated, Recovery: b.Recovery})
		t := &v.Turns[v.turn[e.Turn]]
		t.Usage = t.Usage.Plus(b.Usage)
		t.Responses = append(t.Responses, ResponseUsage{Response: b.Response, Usage: b.Usage, Stats: b.Stats})
	case ModelFailed:
		v.add(e, Item{Kind: ItemError, Status: Errored, Error: b.Error})
	case ToolCall:
		call := b
		v.add(e, Item{Kind: ItemToolCall, Status: Pending, Call: &call, Response: b.Response})
	case ApprovalAsked:
		v.update(e, func(it *Item) { it.Approval = &Approval{ApprovalAsked: b, AskedAt: e.At} })
	case Decided:
		v.update(e, func(it *Item) {
			at := e.At
			it.Approval.Decision, it.Approval.By, it.Approval.DecidedAt = b.Decision, b.By, &at
			if b.Decision == Decline {
				it.finish(Declined, e.At)
				it.Error = "the user declined this call"
			}
		})
	case ToolStarted:
		v.update(e, func(it *Item) { it.Status = InProgress })
	case InputAsked:
		v.update(e, func(it *Item) { it.Input = &InputRequest{Request: b.Request, AskedAt: e.At} })
	case ClientAsked:
		v.update(e, func(it *Item) {
			req := &ClientRequest{ClientAsked: b, AskedAt: e.At}
			if it.Client != nil {
				req.Described = it.Client.Described
			}
			it.Client = req
		})
	case ClientDescribed:
		v.update(e, func(it *Item) {
			described := b
			it.Client.Described = &described
		})
	case Answered:
		v.update(e, func(it *Item) {
			it.Input.Answered = true
			if b.Skipped {
				it.finish(Declined, e.At)
				it.Error = "the user skipped these questions; go on without their answers"
				return
			}
			it.finish(Done, e.At)
			it.Result = &Result{Output: b.Output}
		})
	case ToolResult:
		v.update(e, func(it *Item) {
			switch {
			case b.Declined:
				it.finish(Declined, e.At)
				it.Error = b.Error
			case b.Error != "":
				it.finish(Errored, e.At)
				it.Error = b.Error
			default:
				it.finish(Done, e.At)
				it.Attachments = b.Attachments
				it.WaitForReport = b.WaitForReport
				it.Result = &Result{Output: b.Output, Artifacts: b.Artifacts}
			}
		})
	case ChildLaunched:
		v.update(e, func(it *Item) { it.Child = b.Child })
	case ChildReported:
		report := Item{Kind: ItemReport, Status: Done, Text: b.Task, Child: b.Child, Launch: b.Launch, Result: &Result{Output: b.Output}}
		if b.Error != "" {
			report.Status, report.Error, report.Result = Errored, b.Error, nil
		}
		v.add(e, report)
		v.Items[v.item[b.Launch]].Reported = true
	case TaskLaunched:
		v.update(e, func(it *Item) { it.Task = b.Task })
	case TaskReported:
		report := Item{Kind: ItemReport, Status: Done, Task: b.Task, Launch: b.Launch, Result: &Result{Output: b.Output}}
		if b.Error != "" {
			report.Status, report.Error, report.Result = Errored, b.Error, nil
		}
		v.add(e, report)
		v.Items[v.item[b.Launch]].Reported = true
	case Compacted:
		stats := b.Stats
		v.add(e, Item{Kind: ItemCompaction, Status: Done, Text: b.Summary, Through: b.Through, ThroughSeq: b.ThroughSeq, Response: b.Response, Stats: &stats})
	case Recalled:
		v.add(e, Item{Kind: ItemMemory, Status: Done, Text: b.Text, Memories: b.Memories})
	case Notice:
		v.add(e, Item{Kind: ItemNotice, Status: Done, Text: b.Text})
	}
}

func (v *View) index() {
	v.turn, v.item = map[string]int{}, map[string]int{}
	for i, t := range v.Turns {
		v.turn[t.ID] = i
	}
	for i, it := range v.Items {
		v.item[it.ID] = i
	}
}

func (v *View) add(e Entry, it Item) {
	it.ID, it.Turn, it.Seq, it.Updated, it.StartedAt = e.Item, e.Turn, e.Seq, e.Seq, e.At
	if it.Status != Pending {
		at := e.At
		it.CompletedAt = &at
	}
	v.item[it.ID] = len(v.Items)
	v.Items = append(v.Items, it)
}

func (v *View) update(e Entry, change func(*Item)) {
	it := &v.Items[v.item[e.Item]]
	change(it)
	it.Updated = e.Seq
}

func (it *Item) finish(status ItemStatus, at time.Time) {
	it.Status, it.CompletedAt = status, &at
}

func find[T any](s []T, match func(T) bool) (T, bool) {
	i := slices.IndexFunc(s, match)
	if i < 0 {
		var zero T
		return zero, false
	}
	return s[i], true
}

func (v View) TurnOf(id string) (Turn, bool) {
	return find(v.Turns, func(t Turn) bool { return t.ID == id })
}

func (v View) ItemOf(id string) (Item, bool) {
	return find(v.Items, func(it Item) bool { return it.ID == id })
}

func (v View) Active() (Turn, bool) {
	return find(v.Turns, func(t Turn) bool { return t.Ended == nil })
}

func (v View) Queued() []Turn {
	var out []Turn
	active, _ := v.Active()
	for _, t := range v.Turns {
		if t.Ended == nil && t.ID != active.ID {
			out = append(out, t)
		}
	}
	return out
}

func (v View) ItemsOf(turn string) []Item {
	var out []Item
	for _, it := range v.Items {
		if it.Turn == turn {
			out = append(out, it)
		}
	}
	return out
}

type Wait string

const (
	WaitNone     Wait = ""
	WaitApproval Wait = "approval"
	WaitInput    Wait = "input"
	WaitClient   Wait = "client"
	WaitReports  Wait = "reports"
)

func (v View) Waiting() Wait {
	active, ok := v.Active()
	if !ok {
		return WaitNone
	}
	items := v.ItemsOf(active.ID)
	switch {
	case slices.ContainsFunc(items, Item.WaitsForApproval):
		return WaitApproval
	case slices.ContainsFunc(items, Item.WaitsForInput):
		return WaitInput
	case slices.ContainsFunc(items, Item.WaitsForClient):
		return WaitClient
	case slices.ContainsFunc(items, Item.AwaitsReport) && (waitsForToolResults(items) || v.Answered(active.ID)):
		return WaitReports
	}
	return WaitNone
}

// Finish dispatching all calls in the response, even across tool batches.
// A user message releases the immediate wait for earlier launches. They
// still owe a report before the turn can end, like background calls.
func waitsForToolResults(items []Item) bool {
	wait := false
	for i := range items {
		it := &items[i]
		switch {
		case it.Open():
			return false
		case it.Kind == ItemUserMessage:
			wait = false
		case it.WaitForReport && it.AwaitsReport():
			wait = true
		}
	}
	return wait
}

func (v View) Requests() []Item {
	active, ok := v.Active()
	if !ok {
		return nil
	}
	var out []Item
	for _, it := range v.ItemsOf(active.ID) {
		if it.WaitsForApproval() || it.WaitsForInput() {
			out = append(out, it)
		}
	}
	return out
}

// ClientRequests are the calls of the active turn that wait for one of the
// user's devices.
func (v View) ClientRequests() []Item {
	active, ok := v.Active()
	if !ok {
		return nil
	}
	var out []Item
	for _, it := range v.ItemsOf(active.ID) {
		if it.WaitsForClient() {
			out = append(out, it)
		}
	}
	return out
}

func (v View) Runnable() bool {
	_, ok := v.Active()
	return ok && v.Waiting() == WaitNone
}

func (v View) Answered(turn string) bool {
	i := len(v.Responses) - 1
	for i >= 0 && v.Responses[i].Turn != turn {
		i--
	}
	if i < 0 {
		return false
	}
	latest := v.Responses[i]
	if latest.Truncated != nil {
		return false
	}
	answered := false
	for _, it := range v.ItemsOf(turn) {
		switch {
		case it.Response == latest.ID && it.Kind == ItemToolCall:
			return false
		case it.Response == latest.ID && it.Kind == ItemAgentMessage:
			answered = true
		case (it.Kind == ItemUserMessage || it.Kind == ItemReport) && it.Seq > latest.Seq:
			return false
		}
	}
	return answered
}

type ThreadStatus string

const (
	ThreadIdle               ThreadStatus = "idle"
	ThreadActive             ThreadStatus = "active"
	ThreadWaitingOnApproval  ThreadStatus = "waitingOnApproval"
	ThreadWaitingOnUserInput ThreadStatus = "waitingOnUserInput"
	// ThreadWaitingOnClient is a thread whose call runs on one of the user's
	// devices: the agent is at work, not waiting on the person.
	ThreadWaitingOnClient ThreadStatus = "waitingOnClient"
)

var ThreadStatuses = []ThreadStatus{ThreadIdle, ThreadActive, ThreadWaitingOnApproval, ThreadWaitingOnUserInput, ThreadWaitingOnClient}

func (v View) Status() ThreadStatus {
	if _, ok := v.Active(); !ok {
		return ThreadIdle
	}
	switch v.Waiting() {
	case WaitApproval:
		return ThreadWaitingOnApproval
	case WaitInput:
		return ThreadWaitingOnUserInput
	case WaitClient:
		return ThreadWaitingOnClient
	}
	return ThreadActive
}

func RollUp(own ThreadStatus, subagents []ThreadStatus) ThreadStatus {
	if own == ThreadWaitingOnApproval || own == ThreadWaitingOnUserInput {
		return own
	}
	for _, s := range []ThreadStatus{ThreadWaitingOnApproval, ThreadWaitingOnUserInput} {
		if slices.Contains(subagents, s) {
			return s
		}
	}
	return own
}

func (it Item) Open() bool {
	return it.Kind == ItemToolCall && (it.Status == Pending || it.Status == InProgress)
}

func (it Item) WaitsForApproval() bool {
	return it.Kind == ItemToolCall && it.Status == Pending && it.Approval != nil && it.Approval.Decision == ""
}

func (it Item) WaitsForInput() bool {
	return it.Kind == ItemToolCall && it.Status == InProgress && it.Input != nil && !it.Input.Answered
}

// WaitsForClient is a call that waits for one of the user's devices: to
// describe it, before it is judged, or to run it.
func (it Item) WaitsForClient() bool {
	if !it.Open() || it.Client == nil {
		return false
	}
	if it.Client.Stage == ClientDescribe {
		return it.Status == Pending && it.Client.Described == nil
	}
	return it.Status == InProgress
}

func (it Item) AwaitsReport() bool {
	launched := it.Child != "" || it.Task != ""
	return it.Kind == ItemToolCall && launched && !it.Reported
}
