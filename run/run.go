package run

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/memory/lookup"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

type Models interface {
	Limits(user string, m llm.Model) (llm.Limits, error)
	Client(user string, m llm.Model) (llm.Client, error)
}

type Attachments interface {
	Get(ctx context.Context, key string) ([]byte, error)
}

// Lifecycle is told when a turn starts and ends. It is the one point where
// the runtime touches something outside the conversation, and it does not
// know what that something is: a workspace history, an audit log, or nothing.
// A lifecycle failure is logged, never returned: it must not fail the turn.
type Lifecycle interface {
	TurnStarted(ctx context.Context, th store.Thread, ws account.Workspace, turn string) error
	TurnEnded(ctx context.Context, th store.Thread, ws account.Workspace, turn string, status conversation.End) error
}

// Profile adapts a deployment's roles to the generic execution loop.
// Configure may narrow or describe the per-step tools. Completed runs in
// the normal completion transaction and must not perform external I/O.
type Profile interface {
	Resolve(agent.Name) (agent.Role, bool)
	Configure(store.Thread, account.Workspace, conversation.View, conversation.Turn, agent.Role, map[string]tool.Spec) agent.Role
	Completed(store.Tx, store.Thread, conversation.View) error
}

type Runner struct {
	memory           memory.Recaller
	allTools         bool
	profile          Profile
	st               store.Store
	models           Models
	tools            tool.Tools
	attachments      Attachments
	name             string
	prompt           string
	deployment       policy.Settings
	optIn            []string
	allowlist        []string
	environment      func(ctx context.Context, user, environment string, fullAccess bool) (string, error)
	prepareWorkspace func(context.Context, store.Thread, account.Workspace) (account.Workspace, error)
	lifecycle        Lifecycle
	devices          Devices
}

type Deployment struct {
	Memory      memory.Recaller
	AllTools    bool
	Profile     Profile
	Name        string
	Prompt      string
	Permissions policy.Settings
	Allowlist   []string
	OptIn       []string
	// Environment says where a conversation's commands and files are, for
	// the system prompt: the environment it runs in.
	Environment      func(ctx context.Context, user, environment string, fullAccess bool) (string, error)
	PrepareWorkspace func(context.Context, store.Thread, account.Workspace) (account.Workspace, error)
	// Lifecycle is told when a turn starts and ends; nil turns it off.
	Lifecycle Lifecycle
	// Devices are the user's connected devices, which run the tools they
	// declare; nil when none can connect.
	Devices Devices
}

func New(st store.Store, models Models, tools tool.Tools, attachments Attachments, d Deployment) *Runner {
	if d.Memory == nil {
		d.Memory = lookup.Service{Store: st}
	}
	return &Runner{memory: d.Memory, allTools: d.AllTools, profile: d.Profile, st: st, models: models, tools: tools, attachments: attachments,
		name: d.Name, prompt: d.Prompt, deployment: d.Permissions, allowlist: d.Allowlist, optIn: d.OptIn, environment: d.Environment,
		devices: d.Devices, prepareWorkspace: d.PrepareWorkspace, lifecycle: d.Lifecycle}
}

// Execution keeps the lifecycle of one run across model and tool handoffs. No prompt
// or conversation view survives a handoff. Its methods are serial.
type Execution struct {
	runner               *Runner
	thread, turn         string
	initialized, started bool
	checkout             *account.Workspace
	last                 account.Workspace
	tools                tool.Set
	modelHead            int64
}

func (r *Runner) Execution(thread, turn string) *Execution {
	return &Execution{runner: r, thread: thread, turn: turn}
}

// Run drives the same execution synchronously for standalone callers.
func (r *Runner) Run(ctx context.Context, thread string) error {
	x := r.Execution(thread, "")
	for {
		req, err := x.Advance(ctx)
		if err != nil || req == nil {
			return err
		}
		if req.Tools != nil {
			err = req.Tools.inline(ctx)
		} else {
			err = x.Infer(ctx, nil)
		}
		if err != nil {
			return err
		}
	}
}

// Request hands one model step or a group of independent calls to the
// scheduler. Execution stays with the same thread until the request settles.
type Request struct {
	Model *llm.Model
	Tools *ToolBatch
}

// Advance returns nil when the run has ended or is waiting for an event.
func (x *Execution) Advance(ctx context.Context) (*Request, error) {
	x.modelHead = 0
	r := x.runner
	if !x.initialized {
		if err := r.closeStranded(ctx, x.thread, x.turn); err != nil {
			return nil, err
		}
		x.initialized = true
	}
	for {
		s, err := x.load(ctx, false)
		if err != nil || s == nil {
			return nil, err
		}
		switch a := s.action.(type) {
		case agent.Wait:
			return nil, nil
		case agent.Finish:
			s.workspace = x.last
			resume, err := r.finish(ctx, s)
			if err != nil || !resume {
				return nil, err
			}
		case agent.SkipTools:
			err = r.skip(ctx, s, a)
		case agent.CallModel:
			x.modelHead = s.v.Head
			// Prepare on the agent slot. No model permit or rendered prompt
			// is held while checkout, start snapshots or tool lookup block.
			x.tools = nil
			if err = x.prepareResources(ctx, s); err != nil {
				return nil, x.failed(ctx, s, err)
			}
			m := s.turn.Model.Clone()
			return &Request{Model: &m}, nil
		case agent.RunTools:
			if err = x.prepareResources(ctx, s); err == nil {
				err = s.prepare(ctx, r, x.tools)
			}
			if err != nil {
				return nil, x.failed(ctx, s, err)
			}
			first := a.Calls[0]
			switch {
			case s.specs[first.Call.Tool].Client || first.Client != nil:
				err = r.runOnDevice(ctx, s, first)
			case background(s, first):
				err = r.launchTask(ctx, s, first)
			default:
				return &Request{Tools: r.toolBatch(s, a.Calls)}, nil
			}
		}
		if err != nil {
			return nil, x.failed(ctx, s, err)
		}
	}
}

// Infer rechecks the turn after admission, before constructing the prompt.
func (x *Execution) Infer(ctx context.Context, client llm.Client) error {
	s, err := x.load(ctx, true)
	if err != nil || s == nil {
		return err
	}
	a, ok := s.action.(agent.CallModel)
	if !ok {
		return nil
	}
	x.modelHead = s.v.Head
	s.client = client
	if x.checkout != nil && s.workspace.RepositoryProject() {
		s.workspace.Root, s.workspace.Environment = x.checkout.Root, x.checkout.Environment
	}
	x.last = s.workspace
	if err = s.prepare(ctx, x.runner, x.tools); err == nil {
		err = x.runner.callModel(ctx, s, a)
	}
	if err != nil {
		return x.failed(ctx, s, err)
	}
	return nil
}

func (x *Execution) failed(ctx context.Context, s *step, err error) error {
	if x.last.Kind != "" {
		s.workspace = x.last
	}
	endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	status := conversation.Failed
	if ctx.Err() != nil {
		status = conversation.Interrupted
	}
	x.runner.turnEnded(endCtx, s, status)
	return err
}

func (x *Execution) prepareResources(ctx context.Context, s *step) error {
	r := x.runner
	if r.prepareWorkspace != nil && s.workspace.RepositoryProject() {
		if x.checkout == nil {
			prepared, err := r.prepareWorkspace(ctx, s.th, s.workspace)
			if err != nil {
				return err
			}
			x.checkout = &prepared
		}
		s.workspace.Root, s.workspace.Environment = x.checkout.Root, x.checkout.Environment
	}
	x.last = s.workspace
	if !x.started {
		r.turnStarted(ctx, s)
		x.started = true
	}

	if x.tools == nil {
		set, err := r.tools(ctx, s.th.User)
		if err != nil {
			return fmt.Errorf("run: the tools of the user: %w", err)
		}
		x.tools = set
	}
	return nil
}

const stranded = "the call was cut off when the run that made it stopped; it may have taken effect in part or in full, so check before trying it again"

func (r *Runner) closeStranded(ctx context.Context, thread, expected string) error {
	return r.st.Update(ctx, func(tx store.Tx) error {
		v, err := tx.WorkingView(thread)
		if err != nil {
			return err
		}
		turn, ok := v.Active()
		if !ok || (expected != "" && turn.ID != expected) {
			return nil
		}
		var entries []conversation.Entry
		for _, it := range v.ItemsOf(turn.ID) {
			// A call waiting for the user or a device is still theirs to answer.
			cutOff := it.Kind == conversation.ItemToolCall && it.Status == conversation.InProgress && !it.WaitsForInput() && !it.WaitsForClient()
			if cutOff {
				entries = append(entries, conversation.Entry{Turn: turn.ID, Item: it.ID, Body: conversation.ToolResult{Error: stranded}})
			}
		}
		if len(entries) == 0 {
			return nil
		}
		return tx.Advance(thread, entries...)
	})
}

type step struct {
	action     agent.Action
	th         store.Thread
	workspace  account.Workspace
	settings   account.Settings
	v          conversation.View
	items      []conversation.Item
	turn       conversation.Turn
	role       agent.Role
	window     prompt.Window
	client     llm.Client
	delegation []llm.ChatMessage

	set        tool.Set
	checker    *policy.Checker
	fullAccess bool
	specs      map[string]tool.Spec
	visible    []prompt.Tool
	sent       []prompt.Tool
	deferred   []prompt.Tool
}

func (x *Execution) next(rd store.Reader) (*step, error) {
	s := &step{}
	var err error
	if s.th, err = rd.Thread(x.thread); err != nil {
		return nil, err
	}
	if s.v, err = rd.WorkingView(x.thread); err != nil {
		return nil, err
	}
	var active bool
	if s.turn, active = s.v.Active(); !active || (x.turn != "" && s.turn.ID != x.turn) {
		return nil, nil
	}
	x.turn = s.turn.ID
	resolve := agent.RoleOf
	if x.runner.profile != nil {
		resolve = x.runner.profile.Resolve
	}
	role, ok := agent.ResolveTurn(agent.Name(s.turn.Role), resolve)
	if !ok {
		return nil, fmt.Errorf("run: turn %s names unknown role %q", s.turn.ID, s.turn.Role)
	}
	s.role = role
	s.action = agent.Next(s.v, role)
	return s, nil
}

func (x *Execution) load(ctx context.Context, forModel bool) (*step, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var s *step
	err := x.runner.st.Read(ctx, func(rd store.Reader) (err error) {
		if s, err = x.next(rd); err != nil || s == nil {
			return err
		}
		_, model := s.action.(agent.CallModel)
		if model && !forModel {
			s.workspace, err = rd.Workspace(s.th.User, s.th.Workspace)
			return err
		}
		if !model && forModel {
			return nil
		}
		switch s.action.(type) {
		case agent.Wait, agent.Finish, agent.SkipTools:
			return nil
		}
		if model {
			s.delegation = delegationTail(s.v, s.turn)
		}
		// Check the action and read its context from the same snapshot.
		if model || needsToolHistory(s.action, x.tools) {
			if s.v, err = rd.PromptView(x.thread, s.turn); err != nil {
				return err
			}
		}
		if s.settings, err = rd.Settings(s.th.User); err != nil {
			return err
		}
		s.workspace, err = rd.Workspace(s.th.User, s.th.Workspace)
		return err
	})
	return s, err
}

func needsToolHistory(action agent.Action, set tool.Set) bool {
	tools, ok := action.(agent.RunTools)
	if !ok {
		return false
	}
	// On resume we don't know yet if a device or loader needs context.
	if set == nil {
		return true
	}
	specs := set.Specs()
	return slices.ContainsFunc(tools.Calls, func(it conversation.Item) bool {
		return it.Call.Tool == agent.LoadToolsTool || it.Client != nil || slices.ContainsFunc(specs, func(t tool.Spec) bool { return t.Name == it.Call.Tool && t.Client })
	})
}

func (s *step) prepare(ctx context.Context, r *Runner, set tool.Set) error {
	limits, err := r.models.Limits(s.th.User, s.turn.Model)
	if err != nil {
		return fmt.Errorf("run: model %s: %w", s.turn.Model.Name, err)
	}
	if a, ok := s.action.(agent.CallModel); ok && a.Notice == nil {
		if s.client == nil {
			s.client, err = r.models.Client(s.th.User, s.turn.Model)
			if err != nil {
				return fmt.Errorf("run: the model client of the user: %w", err)
			}
		}
		limits = llm.ResolveLimits(ctx, s.client, s.turn.Model.Name, limits)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.window = prompt.NewWindow(s.turn.Model.Name, limits)
	s.items = prompt.Transcript(s.v)
	if s.role.FreshScheduled && s.turn.CronJob != "" {
		s.items = s.v.ItemsOf(s.turn.ID)
	}
	box := tool.Toolbox(set)
	s.specs = map[string]tool.Spec{}
	var allowlist []string
	if r.allowlist != nil {
		allowlist = []string{}
	}
	for _, t := range set.Specs() {
		s.specs[t.Name] = t
		if slices.Contains(r.allowlist, t.Name) {
			allowlist = append(allowlist, t.Name)
		}
	}
	if r.profile != nil {
		s.role = r.profile.Configure(s.th, s.workspace, s.v, s.turn, s.role, s.specs)
	}
	layers := slices.Concat(s.role.Own, account.Layers(account.Deployment(r.deployment), r.optIn,
		s.settings, s.workspace, s.th.Layer()))
	checker, err := policy.New(layers, allowlist, box)
	if err != nil {
		return fmt.Errorf("run: the permission settings: %w", err)
	}
	// Read-only roles never inherit unrestricted commands by default.
	s.fullAccess = checker.FullAccess() && !agent.RestrictedCommands(s.role.Name)
	var visible []prompt.Tool
	// The product profile can remove tools from this turn's registry.
	authorized := slices.DeleteFunc(slices.Clone(checker.Tools()), func(t policy.Tool) bool {
		_, ok := s.specs[t.Name]
		return !ok
	})
	for _, t := range agent.Launchable(authorized) {
		spec := s.specs[t.Name]
		if spec.Provider == agent.SubagentsProvider && spec.Name == string(agent.VerifySub) {
			spec.Description += verificationAccess(authorized)
		}
		if spec.Provider == agent.WorkspaceProvider && agent.RestrictedCommands(s.role.Name) {
			spec = nonInteractive(spec)
		}
		if s.fullAccess && spec.Provider == agent.WorkspaceProvider && spec.Name == agent.RunCommandTool {
			// The registry is shared by concurrent conversations. Customize
			// only the schema offered to this model.
			if props, ok := spec.Schema["properties"].(map[string]any); ok {
				props = maps.Clone(props)
				delete(props, "sandbox_permissions")
				delete(props, "justification")
				spec.Schema = maps.Clone(spec.Schema)
				spec.Schema["properties"] = props
				if deps, ok := spec.Schema["dependentSchemas"].(map[string]any); ok {
					deps = maps.Clone(deps)
					delete(deps, "sandbox_permissions")
					if len(deps) == 0 {
						delete(spec.Schema, "dependentSchemas")
					} else {
						spec.Schema["dependentSchemas"] = deps
					}
				}
			}
		}
		visible = append(visible, prompt.Tool{Name: spec.Name, Provider: spec.Provider, Description: spec.Description, Schema: spec.Schema})
	}
	s.set, s.checker = set, checker
	core := s.role.Core
	if r.allTools {
		core = nil
	}
	s.sent, s.deferred = s.window.Offer(visible, core, s.items)
	if len(core) > 0 && llm.InlineTools(s.client, s.turn.Model.Name) {
		s.visible = visible
	}
	return nil
}

func (s *step) caller(item string) tool.Caller {
	c := tool.Caller{User: s.th.User, Thread: s.th.ID, Workspace: s.th.Workspace, Environment: s.workspace.Environment,
		Root: s.workspace.Root, FullAccess: s.fullAccess, Subagent: s.th.Parent != "", Role: string(s.role.Name), Item: item, Images: s.turn.Model.Images}
	for _, t := range s.deferred {
		c.Deferred = append(c.Deferred, t.Name)
	}
	return c
}

func (r *Runner) turnStarted(ctx context.Context, s *step) {
	if r.lifecycle == nil || s == nil {
		return
	}
	if err := r.lifecycle.TurnStarted(ctx, s.th, s.workspace, s.turn.ID); err != nil {
		slog.Warn("run: the turn start", "thread", s.th.ID, "turn", s.turn.ID, "error", err)
	}
}

func (r *Runner) turnEnded(ctx context.Context, s *step, status conversation.End) {
	if r.lifecycle == nil || s == nil {
		return
	}
	if err := r.lifecycle.TurnEnded(ctx, s.th, s.workspace, s.turn.ID, status); err != nil {
		slog.Warn("run: the turn end", "thread", s.th.ID, "turn", s.turn.ID, "status", status, "error", err)
	}
}

func (r *Runner) append(ctx context.Context, thread string, entries ...conversation.Entry) error {
	return r.st.Update(ctx, func(tx store.Tx) error {
		return tx.Advance(thread, entries...)
	})
}
