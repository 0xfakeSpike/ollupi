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

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/prompt"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/google/uuid"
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

func priorCalls(s *step, calls []llm.ToolCall) map[string]bool {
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
		read := s.specs[it.Call.Tool].Annotations.ReadOnlyHint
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
	if seen != nil {
		key := callKey(call.Name, args)
		if seen[key] {
			return end("not run: duplicate operation after output recovery. Use the earlier result or inspect current state before choosing a different action.")
		}
		seen[key] = true
	}
	if s.workspace.Kind == account.HubWorkspace && s.workspace.Root == "" && spec.Provider == agent.WorkspaceProvider {
		if r.prepareWorkspace == nil {
			return end("the hub has no workspace directory")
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

func (r *Runner) runTools(ctx context.Context, s *step, calls []conversation.Item) error {
	if first := calls[0]; s.specs[first.Call.Tool].Client || first.Client != nil {
		return r.runOnDevice(ctx, s, first)
	}
	if background(s, calls[0]) {
		return r.launchTask(ctx, s, calls[0])
	}
	n := 1
	for parallel(s, calls[0]) && n < min(len(calls), maxParallelCalls) && parallel(s, calls[n]) {
		n++
	}
	group := calls[:n]
	started := make([]conversation.Entry, len(group))
	for i, it := range group {
		started[i] = conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolStarted{}}
	}
	if err := r.append(ctx, s.th.ID, started...); err != nil {
		return err
	}
	results := make([]tool.Result, len(group))
	var g errgroup.Group
	for i, it := range group {
		g.Go(func() error {
			args, _ := parseArguments(it.Call.Arguments)
			results[i] = s.set.Invoke(ctx, tool.Call{Caller: s.caller(it.ID), Tool: it.Call.Tool, Arguments: args, Prepared: it.Call.Prepared})
			return nil
		})
	}
	g.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.st.Update(ctx, func(tx store.Tx) error {
		for i, it := range group {
			if err := r.recordResult(tx, s, it, results[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func parallel(s *step, it conversation.Item) bool {
	spec := s.specs[it.Call.Tool]
	return spec.Annotations.ReadOnlyHint && !spec.Serial && !background(s, it)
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
	args, _ := parseArguments(it.Call.Arguments)
	call, _ := json.Marshal(tool.Call{Caller: s.caller(it.ID), Tool: it.Call.Tool, Arguments: args, Prepared: it.Call.Prepared})
	task := store.Task{ID: uuid.NewString(), User: s.th.User, Thread: s.th.ID, Turn: s.turn.ID, Item: it.ID, Call: call, Created: time.Now().UTC()}
	output, _ := json.Marshal(Started{Task: task.ID, Note: startedNote})
	return r.st.Update(ctx, func(tx store.Tx) error {
		if err := tx.CreateTask(task); err != nil {
			return err
		}
		_, err := tx.Append(s.th.ID,
			conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolStarted{}},
			conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.TaskLaunched{Task: task.ID}},
			conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolResult{Output: output}})
		return err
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
	if err := r.st.Update(ctx, func(tx store.Tx) error { return tx.StartTask(id, time.Now().UTC()) }); err != nil {
		return err
	}
	var c tool.Call
	if err := json.Unmarshal(t.Call, &c); err != nil {
		return fmt.Errorf("run: the call of task %s: %w", id, err)
	}
	set, err := r.tools(ctx, t.User)
	if err != nil {
		return fmt.Errorf("run: the tools of the user: %w", err)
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
	if err := tx.DeleteTask(id); err != nil {
		return err
	}
	_, err = tx.Append(t.Thread, conversation.Entry{Turn: t.Turn, Item: uuid.NewString(),
		Body: conversation.TaskReported{Launch: t.Item, Task: id, Output: res.Output, Error: res.Error}})
	return err
}

func (r *Runner) recordResult(tx store.Tx, s *step, it conversation.Item, res tool.Result) error {
	entry := conversation.Entry{Turn: s.turn.ID, Item: it.ID}
	switch {
	case res.Ask != nil:
		entry.Body = conversation.InputAsked{Request: res.Ask}
	case res.Launch != nil:
		return launch(tx, s, it, *res.Launch)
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
		entry.Body = conversation.ToolResult{Output: res.Output, Artifacts: res.Artifacts}
		if err := s.window.CheckArtifacts(res.Artifacts); err != nil {
			entry.Body = conversation.ToolResult{Error: "apply tool context: " + err.Error()}
		}
	}
	_, err := tx.Append(s.th.ID, entry)
	return err
}

type Launched struct {
	Subagent    string `json:"subagent"`
	Description string `json:"description"`
	Note        string `json:"note"`
}

func launch(tx store.Tx, s *step, it conversation.Item, l tool.Launch) error {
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
	note := "It works on its own; its report comes back to this conversation when it ends."
	output, _ := json.Marshal(Launched{Subagent: child.ID, Description: l.Title, Note: note})
	_, err = tx.Append(s.th.ID,
		conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ChildLaunched{Child: child.ID}},
		conversation.Entry{Turn: s.turn.ID, Item: it.ID, Body: conversation.ToolResult{Output: output}})
	return err
}
