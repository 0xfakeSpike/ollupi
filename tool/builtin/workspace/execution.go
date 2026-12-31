package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

type commandArgs struct {
	Interactive        bool              `json:"interactive,omitempty" jsonschema:"Keep stdin open with background=true. Use command_session for input and EOF."`
	Program            string            `json:"program" jsonschema:"Executable only, e.g. git, python3 or sh. Put flags and scripts in args."`
	Args               []string          `json:"args,omitempty" jsonschema:"JSON array of separate strings, e.g. [\"-c\", \"print(1)\"] for python3. Never stringify the array."`
	WorkDir            string            `json:"work_dir,omitempty" jsonschema:"Optional command directory, relative to the current project/default command directory; must stay within this turn's allowed directories"`
	TimeoutSec         int               `json:"timeout_sec,omitempty" jsonschema:"Optional timeout in seconds"`
	Env                map[string]string `json:"env,omitempty" jsonschema:"Optional environment variables"`
	SandboxPermissions string            `json:"sandbox_permissions,omitempty" jsonschema:"Default sandbox or require_escalated for full access with user-visible justification."`
	Justification      string            `json:"justification,omitempty" jsonschema:"For escalation explain why sandbox limits prevent this command."`
}

func (commandArgs) Constrain(s *jsonschema.Schema) {
	constrainRun(s)
	// Some decoders treat a bare \S as a one-character limit. Check whitespace at runtime.
	s.Properties["program"].MinLength = jsonschema.Ptr(1)
	s.If = &jsonschema.Schema{Required: []string{"interactive"}, Properties: map[string]*jsonschema.Schema{"interactive": {Enum: []any{true}}}}
	s.Then = &jsonschema.Schema{Required: []string{"background"}, Properties: map[string]*jsonschema.Schema{"background": {Enum: []any{true}}}}
	s.DependentSchemas = map[string]*jsonschema.Schema{"sandbox_permissions": {
		If:   &jsonschema.Schema{Properties: map[string]*jsonschema.Schema{"sandbox_permissions": {Enum: []any{sandboxRequireEscalated}}}},
		Then: &jsonschema.Schema{Required: []string{"justification"}, Properties: map[string]*jsonschema.Schema{"justification": {MinLength: jsonschema.Ptr(1)}, "interactive": {Enum: []any{false}}}},
	}}
	s.Properties["sandbox_permissions"].Enum = []any{sandboxUseDefault, sandboxRequireEscalated}
}

func constrainRun(s *jsonschema.Schema) {
	s.Properties["work_dir"].MinLength = jsonschema.Ptr(1)
	s.Properties["timeout_sec"].Minimum = jsonschema.Ptr(1.0)
}

func (r *Provider) inputSchema() *jsonschema.Schema {
	s := kit.InputSchema[commandArgs]()
	timeout := s.Properties["timeout_sec"]
	timeout.Maximum = jsonschema.Ptr(float64(r.maxTimeoutSec))
	timeout.Description = fmt.Sprintf("Seconds the command may run before it is stopped: %d by default, %d with background true. "+
		"A background command is stopped at this limit too, so it cannot keep a server running.", r.timeoutSec, r.maxTimeoutSec)
	return s
}

func commandOf(args map[string]any) (commandArgs, error) {
	a, err := kit.DecodeArguments[commandArgs](args)
	if err != nil {
		return a, err
	}
	if a.Program = strings.TrimSpace(a.Program); a.Program == "" {
		return a, errProgram
	}
	for k, v := range a.Env {
		if sandbox.ValidateEnvNames([]string{k}) != nil || strings.ContainsRune(v, 0) {
			return a, fmt.Errorf("workspace: invalid environment variable %q; names are letters, digits and _, not starting with a digit", k)
		}
	}
	return a, nil
}

func (r *Provider) prepareCommand(ctx context.Context, call tool.Call) (*Prepared, error) {
	d, err := r.dirs(ctx, call.Caller)
	if err != nil {
		return nil, err
	}
	a, err := commandOf(call.Arguments)
	if err != nil {
		return nil, err
	}
	cwd, err := d.resolve(ctx, a.WorkDir)
	if err != nil {
		return nil, err
	}
	if a.Interactive && agent.RestrictedCommands(agent.Name(call.Role)) {
		return nil, fmt.Errorf("interactive input unavailable for read-only roles")
	}
	if a.Interactive && (call.Arguments[tool.BackgroundArgument] != true || a.SandboxPermissions == sandboxRequireEscalated || !d.box.Enforced() || len(r.blacklist) > 0) {
		return nil, fmt.Errorf("interactive input requires background=true, an enforced sandbox, no escalation and no command blacklist")
	}
	content := contentOf(a.Program, a.Args)
	for _, blocked := range r.blacklist {
		if blacklisted(content, blocked) {
			return nil, fmt.Errorf("workspace: command is forbidden by the blacklist entry %q: %s", blocked, strings.Join(append([]string{a.Program}, a.Args...), " "))
		}
	}
	escalated, err := escalation(d.box, a, call.FullAccess)
	if err != nil {
		return nil, err
	}
	program, err := d.box.Executable(ctx, a.Program, cwd)
	if err != nil {
		return nil, wholeCommand(a.Program, err)
	}
	timeout := r.timeoutSec
	if call.Arguments[tool.BackgroundArgument] == true {
		timeout = r.maxTimeoutSec
	}
	p := &Prepared{
		Cwd: cwd, SettingsDigest: r.settingsDigest(d), ArgumentsDigest: digest(call.Arguments),
		Program: program, Args: a.Args, Env: a.Env, TimeoutSec: cmp.Or(a.TimeoutSec, timeout),
		Sandboxed: d.box.Enforced() && !escalated, Escalated: escalated,
	}
	if escalated && !call.FullAccess {
		p.Justification = strings.TrimSpace(a.Justification)
	}
	return p, nil
}

func escalation(box sandbox.Box, a commandArgs, fullAccess bool) (bool, error) {
	if a.SandboxPermissions == sandboxRequireEscalated && strings.TrimSpace(a.Justification) == "" {
		return false, fmt.Errorf("workspace: sandbox_permissions %q needs a justification for the user", sandboxRequireEscalated)
	}
	// Interactive stdin stays confined. A provider may never grant host
	// access, even when the conversation requests it.
	if fullAccess && !a.Interactive && supportsFullAccess(box) {
		return box.Enforced(), nil
	}
	if a.SandboxPermissions != sandboxRequireEscalated {
		return false, nil
	}
	if !box.Enforced() {
		return false, fmt.Errorf("workspace: this sandbox puts no limits on commands, so they already have full access; omit sandbox_permissions")
	}
	if !box.CanEscalate() {
		return false, fmt.Errorf("workspace: this sandbox cannot give a command full access; omit sandbox_permissions")
	}
	return true, nil
}

type CommandOutput struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
	WorkDir  string `json:"work_dir"`
	Signal   string `json:"signal,omitempty"`
	// TimedOutAfterSec is the limit a command was stopped at, so that a
	// timeout never reads as a crash; it is absent when the command ended by itself.
	TimedOutAfterSec int      `json:"timed_out_after_sec,omitempty"`
	Truncated        bool     `json:"truncated,omitempty"`
	SandboxDenials   []string `json:"sandbox_denials,omitempty"`
	Sandbox          string   `json:"sandbox,omitempty"`
}

func commandOutput(res sandbox.Result, p *Prepared) CommandOutput {
	stdout, stderr, cut := keepStreams(res.Stdout, res.Stderr, maxStreamsBytes)
	out := CommandOutput{Stdout: stdout, Stderr: stderr, ExitCode: res.ExitCode, WorkDir: p.Cwd,
		Signal: res.Signal, Truncated: res.Truncated || cut, SandboxDenials: res.Denials}
	if res.TimedOut {
		out.TimedOutAfterSec = p.TimeoutSec
	}
	return out
}

func (r *Provider) execute(ctx context.Context, call tool.Call, p *Prepared, program string) (sandbox.Result, error) {
	d, err := r.dirs(ctx, call.Caller)
	if err != nil {
		return sandbox.Result{}, err
	}
	if err := r.validatePrepared(ctx, d, p, call.Arguments); err != nil {
		return sandbox.Result{}, err
	}
	current, err := d.box.Executable(ctx, program, p.Cwd)
	if err != nil {
		return sandbox.Result{}, err
	}
	if current != p.Program {
		return sandbox.Result{}, fmt.Errorf("workspace: approved executable now resolves to a different path")
	}
	cmd := sandbox.Command{
		Program: p.Program, Args: p.Args, Cwd: p.Cwd, Env: p.Env,
		Timeout: time.Duration(p.TimeoutSec) * time.Second,

		Roots:      d.roots,
		FullAccess: p.Escalated,
	}
	if call.Task != "" && call.Tool == ToolRunCommand {
		return r.sessions.run(ctx, call, d.box, cmd)
	}
	res, err := d.box.Run(ctx, cmd)
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		err = wholeCommand(program, err)
	}
	return res, err
}

// wholeCommand explains a program that was not found when it looks like a
// command line. It is only explained: splitting it would be guessing at quotes.
func wholeCommand(program string, err error) error {
	if !strings.ContainsAny(program, " \t\n") {
		return err
	}
	return fmt.Errorf("%w; program takes only the executable: put each argument in args, or run a shell command with program \"sh\" and args [\"-c\", \"the command\"]", err)
}

func (r *Provider) runCommand(ctx context.Context, call tool.Call, p *Prepared) (kit.Result, error) {
	a, err := commandOf(call.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	res, err := r.execute(ctx, call, p, a.Program)
	if err != nil {
		return kit.Result{}, err
	}
	out := commandOutput(res, p)
	if p.Escalated && p.Justification != "" {
		out.Sandbox = "escalated: ran with full access, without the sandbox's limits"
	}
	return kit.Result{Output: out}, nil
}

const ToolRunCommand = "run_command"

const (
	sandboxUseDefault       = "use_default"
	sandboxRequireEscalated = "require_escalated"
)

func (r *Provider) commandTool() kit.Spec {
	desc := "Run a program in the project or environment folder. Check exit_code. Use command_session with the task from background=true. See ENVIRONMENT for access."

	return kit.Spec{
		Name:         ToolRunCommand,
		Description:  desc,
		InputSchema:  r.inputSchema(),
		ArgumentHint: `Use separate arguments, e.g. {"program":"python3","args":["-m","unittest"]}. Interactive commands require background=true.`,
		Annotations:  tool.Annotations{DestructiveHint: new(true), OpenWorldHint: new(true)},
		Background:   tool.BackgroundOptional,

		Content: permissionContent,
		Prepare: r.locals()[ToolRunCommand].plan,
	}
}
