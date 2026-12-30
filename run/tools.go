package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
	"golang.org/x/sync/errgroup"
)

// A provider can give the same operation a new call ID. Match the decoded
// arguments instead, ignoring command execution controls that do not change
// the command itself.
func callKey(name string, args map[string]any) string {
	switch name {
	case agent.WriteFileTool, agent.EditFileTool, agent.ReadFileTool:
		args = maps.Clone(args)
		if path, ok := args["path"].(string); ok {
			args["path"] = filepath.Clean(path)
		}
	case agent.RunCommandTool:
		args = maps.Clone(args)
		if program, ok := args["program"].(string); ok {
			args["program"] = strings.TrimSpace(program)
		}
		if dir, _ := args["work_dir"].(string); dir != "" {
			args["work_dir"] = filepath.Clean(dir)
		} else {
			args["work_dir"] = "."
		}
		for _, k := range []string{"timeout_sec", "justification", "sandbox_permissions", tool.BackgroundArgument} {
			delete(args, k)
		}
	}
	raw, _ := json.Marshal(args)
	return name + "\x00" + string(raw)
}

func priorCalls(s *step, calls []llm.ToolCall, toolCutSeq int64) map[string]bool {
	wanted := map[string]bool{}
	for _, call := range calls {
		wanted[call.Name] = true
	}
	seen := map[string]bool{}
	changed := false
	for _, it := range slices.Backward(s.items) {
		if it.Turn != s.turn.ID || it.Kind == conversation.ItemUserMessage {
			break
		}
		if it.Kind != conversation.ItemToolCall {
			continue
		}
		spec, known := s.specs[it.Call.Tool]
		read := spec.Annotations.ReadOnlyHint
		// An inspection or rejected attempt can still be part of resuming
		// the interrupted batch. Once a new action has committed, later
		// requests are normal work (including rerunning checks after edits).
		if it.Seq > toolCutSeq && known && !read && it.Status == conversation.Done && it.Result != nil {
			return nil
		}
		// A later mutation may make a fresh file observation necessary.
		if read && (changed || it.Status != conversation.Done) {
			continue
		}
		if !read {
			changed = true
		}
		if !wanted[it.Call.Tool] {
			continue
		}
		if args, err := parseArguments(it.Call.Arguments); err == nil {
			seen[callKey(it.Call.Tool, args)] = true
		}
	}
	return seen
}

func (r *Runner) decide(ctx context.Context, s *step, response string, call llm.ToolCall, seen map[string]bool) []conversation.Entry {
	item := uuid.NewString()
	spec := s.specs[call.Name]
	tc := conversation.ToolCall{Call: call.ID, Tool: call.Name, Server: spec.Provider, Arguments: call.Arguments, Response: response}
	tc.Annotations, _ = json.Marshal(spec.Annotations)
	entries := []conversation.Entry{{Turn: s.turn.ID, Item: item}}
	end := func(reason string) []conversation.Entry {
		entries[0].Body = tc
		return append(entries, conversation.Entry{Turn: s.turn.ID, Item: item, Body: conversation.ToolResult{Error: reason}})
	}
	if reason := unavailableReason(s, call.Name); reason != "" {
		return end(reason)
	}
	args, err := parseArguments(call.Arguments)
	if err != nil {
		return end(err.Error())
	}
	if spec.Provider == agent.PlanProvider && call.Name == agent.PlanTool && normalizeDelegatedProgress(args) {
		encoded, err := json.Marshal(args)
		if err != nil {
			return end(err.Error())
		}
		tc.Arguments = string(encoded)
	}
	if seen != nil {
		key := callKey(call.Name, args)
		if seen[key] {
			return end("not run: duplicate operation after output recovery. Use the earlier result or inspect current state before choosing a different action.")
		}
		seen[key] = true
	}
	if s.role.LazyWorkspace && s.workspace.Root == "" && spec.Provider == agent.WorkspaceProvider {
		if r.prepareWorkspace == nil {
			return end("the role has no workspace directory")
		}
		prepared, err := r.prepareWorkspace(ctx, s.th, s.workspace)
		if err != nil {
			return end(err.Error())
		}
		s.workspace = prepared
	}
	c := tool.Call{Caller: s.caller(item), Tool: call.Name, Arguments: args}
	if spec.Client && spec.Content {
		// The device says what the call would touch; it is judged by that
		// once the description comes (runOnDevice). Preparing checks the
		// arguments, as for any call.
		if _, err := s.set.Prepare(ctx, c); err != nil {
			return end(err.Error())
		}
		asked, reason := r.askDevice(s, call.Name, spec.Provider, conversation.ClientDescribe, "", nil)
		if reason != "" {
			return end(reason)
		}
		entries[0].Body = tc
		return append(entries, conversation.Entry{Turn: s.turn.ID, Item: item, Body: asked})
	}
	pc := policy.Call{Tool: call.Name, ReadOnly: spec.Annotations.ReadOnlyHint, OpenWorld: spec.Annotations.OpenWorld()}
	if spec.Content {
		if pc.Content, err = s.set.Content(ctx, c); err != nil {
			return end(err.Error())
		}
		pc.HasContent = true
	}
	plan, err := s.set.Prepare(ctx, c)
	if err != nil {
		return end(err.Error())
	}
	tc.Prepared, pc.Prepared, pc.Sandboxed, pc.Escalated = plan.Data, plan.Data, plan.Sandboxed, plan.Escalated
	entries[0].Body = tc
	switch d := s.checker.Decide(pc, s.v); d.Verdict {
	case policy.Deny:
		return append(entries, conversation.Entry{Turn: s.turn.ID, Item: item, Body: conversation.ToolResult{Error: d.Reason}})
	case policy.Ask:
		return append(entries, conversation.Entry{Turn: s.turn.ID, Item: item, Body: d.Asked(uuid.NewString(), pc)})
	}
	return entries
}

func unavailableReason(s *step, name string) string {
	if reason := agent.VerificationRestriction(s.role.Name, name); reason != "" {
		return reason
	}
	sent := slices.ContainsFunc(s.sent, func(t prompt.Tool) bool { return t.Name == name })
	deferred := slices.ContainsFunc(s.deferred, func(t prompt.Tool) bool { return t.Name == name })
	switch {
	case sent:
		return ""
	case deferred:
		return fmt.Sprintf("tool %q is not loaded yet; call %s with its name first", name, agent.LoadToolsTool)
	}
	return fmt.Sprintf("tool %q is not available in this turn; use an exact tool name from the tool list", name)
}

func parseArguments(raw string) (map[string]any, error) {
	args := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return args, nil
	}
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, fmt.Errorf("arguments are not a valid JSON object: %v", err)
	}
	if args == nil {
		return nil, fmt.Errorf("arguments must be a JSON object, not null")
	}
	return args, nil
}

func (r *Runner) skip(ctx context.Context, s *step, a agent.SkipTools) error {
	entries := make([]conversation.Entry, len(a.Calls))
	for i, it := range a.Calls {
		entries[i] = conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolResult{Error: "skipped: " + a.Reason}}
	}
	return r.append(ctx, s.th.ID, entries...)
}

const maxParallelCalls = 8

// ToolBatch contains only the state needed for invocation and the ordered
// commit. Pending items stay untouched until each call has a tool slot.
type ToolBatch struct {
	runner  *Runner
	th      store.Thread
	turn    conversation.Turn
	window  prompt.Window
	set     tool.Set
	caller  tool.Caller
	items   []conversation.Item
	results []tool.Result
	started []bool
}

func (r *Runner) toolBatch(s *step, calls []conversation.Item) *ToolBatch {
	n := 1
	for parallel(s, calls[0]) && n < min(len(calls), maxParallelCalls) && parallel(s, calls[n]) {
		n++
	}
	caller := s.caller("")
	for _, it := range calls[:n] {
		if it.Call.Tool == agent.LoadToolsTool && caller.DeferredInfo == nil {
			for _, t := range s.sent {
				caller.Offered = append(caller.Offered, t.Name)
			}
			caller.DeferredInfo = make(map[string]string, len(s.deferred))
			for _, t := range s.deferred {
				caller.DeferredInfo[t.Name] = t.Provider + " " + t.Description
			}
		}
		if it.Call.Tool == agent.ReadSkillResourceTool {
			caller.ActiveSkills = s.window.ActiveSkills(s.items)
		}
	}
	return &ToolBatch{
		runner: r,
		th:     s.th, turn: s.turn, window: s.window, set: s.set, caller: caller,
		items: slices.Clone(calls[:n]), results: make([]tool.Result, n), started: make([]bool, n),
	}
}

func (b *ToolBatch) Len() int          { return len(b.items) }
func (b *ToolBatch) Item(i int) string { return b.items[i].ID }

const SupersededTool = "skipped because a newer user message arrived before the tool started"

// Check for steering in the same write transaction as ToolStarted. Once a
// call has crossed this boundary it may already have produced side effects.
func claimable(tx store.Tx, thread string, it conversation.Item) (bool, error) {
	v, err := tx.WorkingView(thread)
	if err != nil {
		return false, err
	}
	active, ok := v.Active()
	if !ok || active.ID != it.Turn {
		return false, nil
	}
	if !slices.ContainsFunc(v.Items, func(i conversation.Item) bool { return i.ID == it.ID && i.Status == conversation.Pending }) {
		return false, nil
	}
	if heardSince(v, it.Turn, it.Seq, false) {
		return false, tx.Advance(thread, conversation.Entry{Turn: it.Turn, Item: it.ID, Body: conversation.ToolResult{Declined: true, Error: SupersededTool}})
	}
	return true, nil
}

// Invoke may run concurrently for different indices. ToolStarted is the
// durable boundary after which a restart must never replay the operation.
func (b *ToolBatch) Invoke(ctx context.Context, i int) error {
	it := b.items[i]
	args, err := parseArguments(it.Call.Arguments)
	if err != nil {
		return err
	}
	caller := b.caller
	caller.Item = it.ID
	caller.Offered = slices.Clone(caller.Offered)
	caller.Deferred = slices.Clone(caller.Deferred)
	caller.ActiveSkills = slices.Clone(caller.ActiveSkills)
	c := tool.Call{Caller: caller, Tool: it.Call.Tool, Arguments: args, Prepared: it.Call.Prepared}
	if err := ctx.Err(); err != nil {
		return err
	}
	err = b.runner.st.Update(ctx, func(tx store.Tx) error {
		ok, err := claimable(tx, b.th.ID, it)
		if err != nil || !ok {
			return err
		}
		b.started[i] = true
		return tx.Advance(b.th.ID, conversation.Entry{Turn: b.turn.ID, Item: it.ID, Body: conversation.ToolStarted{}})
	})
	if err != nil || !b.started[i] {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b.results[i] = b.set.Invoke(ctx, c)
	return ctx.Err()
}

// Commit runs once all members have returned. Preserve model order even
// when parallel calls finish out of order.
func (b *ToolBatch) Commit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.runner.st.Update(ctx, func(tx store.Tx) error {
		for i, it := range b.items {
			if !b.started[i] {
				continue
			}
			if err := b.recordResult(tx, it, b.results[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func (b *ToolBatch) inline(ctx context.Context) error {
	var g errgroup.Group
	for i := range b.items {
		g.Go(func() error { return b.Invoke(ctx, i) })
	}
	if err := g.Wait(); err != nil {
		return err
	}
	return b.Commit(ctx)
}

func parallel(s *step, it conversation.Item) bool {
	spec := s.specs[it.Call.Tool]
	return spec.Annotations.ReadOnlyHint && !spec.Serial && !spec.Client && it.Client == nil && !background(s, it)
}

func background(s *step, it conversation.Item) bool {
	args, _ := parseArguments(it.Call.Arguments)
	return s.specs[it.Call.Tool].InBackground(args)
}

type Started struct {
	Task string `json:"task"`
	Note string `json:"note"`
}

const startedNote = "It runs in the background; its result comes back to this conversation as a report when it ends. " +
	"Go on with other work, or end your reply to wait for it."

func (r *Runner) launchTask(ctx context.Context, s *step, it conversation.Item) error {
	caller, err := json.Marshal(s.caller(it.ID))
	if err != nil {
		return err
	}
	id := uuid.NewString()
	note := startedNote
	if it.Call.Tool == agent.RunCommandTool && s.specs["command_session"].Provider == agent.WorkspaceProvider && slices.ContainsFunc(s.checker.Tools(), func(t policy.Tool) bool { return t.Name == "command_session" }) {
		note += " Use command_session with this task for live output or cancellation."
	}
	output, _ := json.Marshal(Started{Task: id, Note: note})
	return r.st.Update(ctx, func(tx store.Tx) error {
		if ok, err := claimable(tx, s.th.ID, it); err != nil || !ok {
			return err
		}
		return tx.Advance(s.th.ID,
			conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolStarted{}},
			conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.TaskLaunched{Task: id, Caller: caller}},
			conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolResult{Output: output}})
	})
}

const strandedTask = "the task was cut off when the process running it stopped; it may have taken effect in part or in full, so check before trying it again"

func (r *Runner) Task(ctx context.Context, id string) error {
	var t store.Task
	if err := r.st.Read(ctx, func(rd store.Reader) (err error) { t, err = rd.Task(id); return err }); err != nil {
		return err
	}
	if t.Started != nil {
		return r.st.Update(ctx, func(tx store.Tx) error { return ReportTask(tx, id, tool.Result{Error: strandedTask}) })
	}
	args, err := parseArguments(t.Call.Arguments)
	if err != nil {
		return err
	}
	c := tool.Call{Tool: t.Call.Tool, Arguments: args, Prepared: t.Call.Prepared}
	if err := json.Unmarshal(t.Caller, &c.Caller); err != nil {
		return fmt.Errorf("run: caller of task %s: %w", id, err)
	}
	c.User, c.Thread, c.Item, c.Task = t.User, t.Thread, t.Item, id
	set, err := r.tools(ctx, t.User)
	if err != nil {
		return fmt.Errorf("run: the tools of the user: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Lookup can block while a provider connects. Claim the task only when
	// ready to invoke, so cancellation or a crash during setup is harmless.
	var started bool
	if err := r.st.Update(ctx, func(tx store.Tx) error {
		v, err := tx.WorkingView(t.Thread)
		if err != nil {
			return err
		}
		for _, it := range v.Items {
			if it.ID == t.Item && heardSince(v, t.Turn, it.Seq, false) {
				return ReportTask(tx, id, tool.Result{Error: SupersededTool})
			}
		}
		started = true
		return tx.StartTask(id, time.Now().UTC())
	}); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !started {
		return nil
	}
	res := set.Invoke(ctx, c)
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.st.Update(ctx, func(tx store.Tx) error { return ReportTask(tx, id, res) })
}

func ReportTask(tx store.Tx, id string, res tool.Result) error {
	t, err := tx.Task(id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return tx.Advance(t.Thread, conversation.Entry{Turn: t.Turn, Item: uuid.NewString(),
		Body: conversation.TaskReported{Launch: t.Item, Task: id, Output: res.Output, Error: res.Error}})
}

func (s *ToolBatch) recordResult(tx store.Tx, it conversation.Item, res tool.Result) error {
	entry := conversation.Entry{Turn: s.turn.ID, Item: it.ID}
	if res.Error == "" && (res.Launch != nil || (it.Call.Server == agent.PlanProvider && it.Call.Tool == agent.PlanTool)) {
		v, err := tx.WorkingView(s.th.ID)
		if err != nil {
			return err
		}
		if err := checkPlan(v, it, res.Launch != nil); err != nil {
			entry.Body = conversation.ToolResult{Error: err.Error()}
			return tx.Advance(s.th.ID, entry)
		}
		if res.Launch != nil {
			l := *res.Launch
			if l.Role == string(agent.VerifySub) {
				l.Task = s.window.VerificationTask(v.Items, it, l.Task)
			}
			return launch(tx, s, it, l)
		}
	}
	switch {
	case res.Ask != nil:
		entry.Body = conversation.InputAsked{Request: res.Ask}
	case res.Error != "":
		entry.Body = conversation.ToolResult{Error: res.Error}
	default:
		if it.Call.Tool == memory.SearchTool && it.Call.Server == account.MemoryProvider {
			var result struct{ Memories []conversation.MemoryRef }
			if json.Unmarshal(res.Output, &result) == nil && len(result.Memories) > 0 {
				var ids []string
				for _, ref := range result.Memories {
					ids = append(ids, ref.ID)
				}
				if err := tx.UseMemories(s.th.User, ids, time.Now()); err != nil {
					return err
				}
			}
		}
		entry.Body = conversation.ToolResult{Output: res.Output, Artifacts: res.Artifacts, Attachments: res.Attachments}
		if err := s.window.CheckArtifacts(res.Artifacts); err != nil {
			entry.Body = conversation.ToolResult{Error: "apply tool context: " + err.Error()}
		}
	}
	return tx.Advance(s.th.ID, entry)
}

type Launched struct {
	Subagent    string `json:"subagent"`
	Description string `json:"description"`
	Note        string `json:"note"`
}

func launch(tx store.Tx, s *ToolBatch, it conversation.Item, l tool.Launch) error {
	now := time.Now().UTC()
	// The child works at the permission settings of the thread that launched it, and keeps its own from then on.
	child := store.Thread{User: s.th.User, Thread: account.Thread{ID: uuid.NewString(), Title: l.Title, Workspace: s.th.Workspace, Environment: s.th.Environment,
		Settings: s.th.Settings, Parent: s.th.ID, ParentItem: it.ID, Role: l.Role, Created: now, Updated: now}}
	if err := tx.CreateThread(child); err != nil {
		return err
	}
	turn := uuid.NewString()
	_, err := tx.Append(child.ID,
		conversation.Entry{Turn: turn, Body: conversation.TurnQueued{Model: s.turn.Model, Role: l.Role, Device: s.turn.Device}},
		conversation.Entry{Turn: turn, Item: uuid.NewString(), Body: conversation.UserMessage{Text: l.Task}})
	if err != nil {
		return err
	}
	note := "The subagent owns this work. The runtime waits for its report automatically."
	if l.Background {
		note = "The subagent owns this work. Continue only your independent part. If none remains, reply without tools to wait for its report."
	}
	output, _ := json.Marshal(Launched{Subagent: child.ID, Description: l.Title, Note: note})
	return tx.Advance(s.th.ID,
		conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ChildLaunched{Child: child.ID}},
		conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolResult{Output: output, WaitForReport: !l.Background}})
}
