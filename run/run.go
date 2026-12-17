package run

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/prompt"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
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
	environment      func(ctx context.Context, user, environment string) (string, error)
	prepareWorkspace func(context.Context, store.Thread, account.Workspace) (account.Workspace, error)
	lifecycle        Lifecycle
	devices          Devices
}

type Deployment struct {
	Profile     Profile
	Name        string
	Prompt      string
	Permissions policy.Settings
	Allowlist   []string
	OptIn       []string
	// Environment says where a conversation's commands and files are, for
	// the system prompt: the environment it runs in.
	Environment      func(ctx context.Context, user, environment string) (string, error)
	PrepareWorkspace func(context.Context, store.Thread, account.Workspace) (account.Workspace, error)
	// Lifecycle is told when a turn starts and ends; nil turns it off.
	Lifecycle Lifecycle
	// Devices are the user's connected devices, which run the tools they
	// declare; nil when none can connect.
	Devices Devices
}

func New(st store.Store, models Models, tools tool.Tools, attachments Attachments, d Deployment) *Runner {
	return &Runner{profile: d.Profile, st: st, models: models, tools: tools, attachments: attachments,
		name: d.Name, prompt: d.Prompt, deployment: d.Permissions, allowlist: d.Allowlist, optIn: d.OptIn, environment: d.Environment,
		devices: d.Devices, prepareWorkspace: d.PrepareWorkspace, lifecycle: d.Lifecycle}
}

func (r *Runner) Run(ctx context.Context, thread string) error {
	if err := r.closeStranded(ctx, thread); err != nil {
		return err
	}
	var set tool.Set
	var checkout *account.Workspace
	var last account.Workspace
	var current *step
	started := map[string]bool{}
	ended := false
	defer func() {
		// A turn that stopped in an error or a cancellation still has an end
		// state worth keeping; a turn waiting for the user has not ended.
		if current == nil || ended {
			return
		}
		if last.Kind != "" {
			current.workspace = last
		}
		endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		status := conversation.Failed
		if ctx.Err() != nil {
			status = conversation.Interrupted
		}
		r.turnEnded(endCtx, current, status)
	}()
	for {
		s, err := r.load(ctx, thread, set)
		if err != nil || s == nil {
			return err
		}
		current = s
		switch a := s.action.(type) {
		case agent.Wait:
			ended = true
			return nil
		case agent.Finish:
			// load() stops before it reads the workspace of a finishing turn;
			// keep the one the turn worked in for the end snapshot.
			s.workspace = last
			resume, err := r.finish(ctx, s)
			if resume && err == nil {
				continue
			}
			ended = true
			return err
		case agent.SkipTools:
			if err := r.skip(ctx, s, a); err != nil {
				return err
			}
			continue
		}
		if r.prepareWorkspace != nil && s.workspace.RepositoryProject() {
			if checkout == nil {
				prepared, err := r.prepareWorkspace(ctx, s.th, s.workspace)
				if err != nil {
					return err
				}
				checkout = &prepared
			}
			s.workspace.Root, s.workspace.Environment = checkout.Root, checkout.Environment
		}
		last = s.workspace
		if !started[s.turn.ID] {
			r.turnStarted(ctx, s)
			started[s.turn.ID] = true
		}
		if set == nil {
			if set, err = r.tools(ctx, s.th.User); err != nil {
				return fmt.Errorf("run: the tools of the user: %w", err)
			}
		}
		if err := s.prepare(ctx, r, set); err != nil {
			return err
		}
		switch a := s.action.(type) {
		case agent.RunTools:
			err = r.runTools(ctx, s, a.Calls)
		case agent.CallModel:
			err = r.callModel(ctx, s, a)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
	}
}

const stranded = "the call was cut off when the run that made it stopped; it may have taken effect in part or in full, so check before trying it again"

func (r *Runner) closeStranded(ctx context.Context, thread string) error {
	return r.st.Update(ctx, func(tx store.Tx) error {
		v, err := tx.WorkingView(thread)
		if err != nil {
			return err
		}
		turn, ok := v.Active()
		if !ok {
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
	action       agent.Action
	th           store.Thread
	workspace    account.Workspace
	settings     account.Settings
	v            conversation.View
	items        []conversation.Item
	turn         conversation.Turn
	role         agent.Role
	window       prompt.Window
	client       llm.Client
	reasoningCut bool

	set      tool.Set
	checker  *policy.Checker
	specs    map[string]tool.Spec
	sent     []prompt.Tool
	deferred []prompt.Tool
}

func (r *Runner) load(ctx context.Context, thread string, set tool.Set) (*step, error) {
	s := &step{}
	var active bool
	err := r.st.Read(ctx, func(rd store.Reader) (err error) {
		if s.th, err = rd.Thread(thread); err != nil {
			return err
		}
		if s.v, err = rd.WorkingView(thread); err != nil {
			return err
		}
		if s.turn, active = s.v.Active(); !active {
			return nil
		}
		resolve := agent.RoleOf
		if r.profile != nil {
			resolve = r.profile.Resolve
		}
		role, ok := resolve(agent.Name(s.turn.Role))
		if !ok {
			return fmt.Errorf("run: turn %s names unknown role %q", s.turn.ID, s.turn.Role)
		}
		s.role = role
		s.action = agent.Next(s.v, role)
		switch s.action.(type) {
		case agent.Wait, agent.Finish, agent.SkipTools:
			return nil
		}
		// Full prompt construction, device affinity and session approvals
		// can refer to earlier turns. Keep both reads in the same snapshot.
		if _, model := s.action.(agent.CallModel); model || needsToolHistory(s.action, set) {
			if s.v, err = rd.View(thread); err != nil {
				return err
			}
		}
		if s.settings, err = rd.Settings(s.th.User); err != nil {
			return err
		}
		s.workspace, err = rd.Workspace(s.th.User, s.th.Workspace)
		return err
	})
	if err != nil || !active {
		return nil, err
	}
	return s, nil
}

func needsToolHistory(action agent.Action, set tool.Set) bool {
	tools, ok := action.(agent.RunTools)
	if !ok {
		return false
	}
	// On a resumed run the tool set hasn't been resolved yet. Preserve the
	// full history until we know whether a device or loader needs it.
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
		s.client, err = r.models.Client(s.th.User, s.turn.Model)
		if err != nil {
			return fmt.Errorf("run: the model client of the user: %w", err)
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
	var visible []prompt.Tool
	for _, t := range agent.Launchable(checker.Tools()) {
		spec, ok := s.specs[t.Name]
		if !ok {
			continue
		}
		visible = append(visible, prompt.Tool{Name: spec.Name, Provider: spec.Provider, Description: spec.Description, Schema: spec.Schema})
	}
	s.set, s.checker = set, checker
	s.sent, s.deferred = s.window.Offer(visible, s.role.Core, s.items)
	return nil
}

func (s *step) caller(item string) tool.Caller {
	c := tool.Caller{User: s.th.User, Thread: s.th.ID, Workspace: s.th.Workspace, Environment: s.workspace.Environment,
		Root: s.workspace.Root, Subagent: s.th.Parent != "", Role: string(s.role.Name), Item: item}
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
