package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

const ToolSession = "command_session"

type sessionArgs struct {
	Task   string `json:"task" jsonschema:"Background run_command task ID in this conversation."`
	Action string `json:"action"`
	Offset int    `json:"offset,omitempty" jsonschema:"Byte offset from next_offset for read."`
	Input  string `json:"input,omitempty" jsonschema:"Exact stdin, including any newline, for write."`
}

func (sessionArgs) Constrain(s *jsonschema.Schema) {
	s.If = &jsonschema.Schema{Properties: map[string]*jsonschema.Schema{"action": {Enum: []any{"write"}}}}
	s.Then = &jsonschema.Schema{Required: []string{"input"}, Properties: map[string]*jsonschema.Schema{"input": {MinLength: jsonschema.Ptr(1)}}}
	s.Properties["action"].Enum = []any{"status", "read", "cancel", "write", "eof"}
	s.Properties["task"].MinLength = jsonschema.Ptr(1)
	s.Properties["offset"].Minimum = jsonschema.Ptr(0.)
	s.Properties["input"].MaxLength = jsonschema.Ptr(4096)
}

func sessionTool() kit.Spec {
	return kit.Spec{
		Name:         ToolSession,
		Description:  "Manage a background run_command task. Read logs, check status, cancel, or send input and EOF to interactive tasks. Handles expire 10 minutes after exit.",
		Serial:       true,
		ArgumentHint: `Use task and action. For write include nonempty input. Use eof to close stdin.`,
		InputSchema:  kit.InputSchema[sessionArgs](), Annotations: tool.Annotations{DestructiveHint: new(true), OpenWorldHint: new(true)},
		Content: func(_ context.Context, c tool.Call) (policy.Content, error) {
			a, _ := kit.DecodeArguments[sessionArgs](c.Arguments)
			return policy.Content{Text: a.Action + " task " + a.Task + " " + a.Input, Match: a.Action}, nil
		},
		Prepare: func(_ context.Context, c tool.Call) (tool.Plan, error) {
			// Input and cancellation remain independent, policy-checked actions.
			a, _ := kit.DecodeArguments[sessionArgs](c.Arguments)
			return tool.Plan{Sandboxed: a.Action == "read" || a.Action == "status"}, nil
		}}
}

type owner struct{ user, thread, environment, workspace, role, root string }

func owned(c tool.Call) owner {
	return owner{c.User, c.Thread, c.Environment, c.Workspace, c.Role, c.Root}
}

type sessions struct {
	mu   sync.Mutex
	live map[string]*session
}
type session struct {
	mu     sync.Mutex
	owner  owner
	state  string
	exit   int
	signal string
	cancel context.CancelFunc
	input  sandbox.CommandStream
	log    []byte
	offset int
}

const logLimit = 256 << 10

func (s *session) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(p)
	if n >= logLimit {
		s.offset += len(s.log) + n - logLimit
		s.log = append(s.log[:0], p[n-logLimit:]...)
	} else {
		s.log = append(s.log, p...)
		if drop := len(s.log) - logLimit; drop > 0 {
			s.offset += drop
			s.log = s.log[drop:]
		}
	}
	// The rolling buffer can evict the first byte of a character.
	if s.offset > 0 {
		for len(s.log) > 0 && !utf8.RuneStart(s.log[0]) {
			s.log = s.log[1:]
			s.offset++
		}
	}
	return n, nil
}

type bounded struct {
	data []byte
	cut  bool
}

func (b *bounded) Write(p []byte) (int, error) {
	n := min(len(p), maxStreamsBytes-len(b.data))
	b.data = append(b.data, p[:n]...)
	b.cut = b.cut || n < len(p)
	return len(p), nil
}

func (m *sessions) run(parent context.Context, c tool.Call, box sandbox.Box, cmd sandbox.Command) (res sandbox.Result, err error) {
	ctx, cancel := context.WithTimeout(parent, cmd.Timeout)
	defer cancel()
	s := &session{owner: owned(c), state: "running", cancel: cancel}
	m.mu.Lock()
	if m.live == nil {
		m.live = map[string]*session{}
	}
	if m.live[c.Task] != nil || len(m.live) >= 512 {
		m.mu.Unlock()
		return res, fmt.Errorf("command session unavailable or at capacity")
	}
	m.live[c.Task] = s
	m.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.input = nil
		s.exit = res.ExitCode
		s.signal = res.Signal
		switch {
		case res.TimedOut || errors.Is(ctx.Err(), context.DeadlineExceeded):
			s.state = "timed_out"
			err = fmt.Errorf("background command timed out after %s", cmd.Timeout)
		case ctx.Err() != nil:
			s.state = "cancelled"
			err = fmt.Errorf("command cancelled; verify any partial side effects")
		case err != nil:
			s.state = "failed"
		default:
			s.state = "exited"
		}
		s.mu.Unlock()
		time.AfterFunc(10*time.Minute, func() { m.mu.Lock(); delete(m.live, c.Task); m.mu.Unlock() })
	}()
	interactive := c.Arguments["interactive"] == true
	var stdout, stderr bounded
	if starter, ok := box.(sandbox.CommandStarter); ok {
		stream, e := starter.StartCommand(ctx, cmd, io.MultiWriter(s, &stderr), interactive)
		if e == nil {
			defer stream.Close()
			if interactive {
				s.mu.Lock()
				s.input = stream
				s.mu.Unlock()
			}
			_, readErr := io.Copy(io.MultiWriter(s, &stdout), stream)
			code, waitErr := stream.Wait()
			return sandbox.Result{Stdout: string(stdout.data), Stderr: string(stderr.data), ExitCode: code, Truncated: stdout.cut || stderr.cut}, errors.Join(readErr, waitErr)
		}
		if !errors.Is(e, errors.ErrUnsupported) {
			return res, e
		}
	}
	if interactive {
		return res, fmt.Errorf("this runner does not support interactive command streams")
	}
	res, err = box.Run(ctx, cmd)
	s.Write([]byte(res.Stdout))
	s.Write([]byte(res.Stderr))
	return res, err
}

func (m *sessions) control(ctx context.Context, c tool.Call) (kit.Result, error) {
	a, err := kit.DecodeArguments[sessionArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	m.mu.Lock()
	s := m.live[a.Task]
	m.mu.Unlock()
	if s == nil || s.owner != owned(c) || c.Thread == "" {
		return kit.Result{}, fmt.Errorf("no live command with that task in this conversation; check the launch or final report")
	}
	s.mu.Lock()
	out := map[string]any{"task": a.Task, "status": s.state, "stdin_open": s.input != nil}
	if s.state == "exited" {
		out["exit_code"] = s.exit
	}
	if s.signal != "" {
		out["signal"] = s.signal
	}
	switch a.Action {
	case "read":
		start := max(a.Offset, s.offset)
		if start > s.offset+len(s.log) {
			s.mu.Unlock()
			return kit.Result{}, fmt.Errorf("offset beyond end of log")
		}
		data := s.log[start-s.offset:]
		// The cursor is in bytes, but do not consume a partial rune at a
		// page boundary or while waiting for the next stream write.
		n := 0
		for n < len(data) {
			if (s.state == "running" || s.state == "cancelling") && !utf8.FullRune(data[n:]) {
				out["pending_bytes"] = len(data) - n
				break
			}
			_, width := utf8.DecodeRune(data[n:])
			if n+width > 16<<10 {
				break
			}
			n += width
		}
		end := start + n
		out["output"] = strings.ToValidUTF8(string(data[:n]), "�")
		out["offset"] = start
		out["next_offset"] = end
		out["dropped"] = start - a.Offset
		out["more"] = n < len(data) && out["pending_bytes"] == nil
	case "status":
	case "cancel":
		if s.state == "running" {
			s.state = "cancelling"
			out["status"] = s.state
			s.cancel()
		}
	case "write", "eof":
		stream := s.input
		if stream == nil || s.state != "running" {
			s.mu.Unlock()
			return kit.Result{}, fmt.Errorf("stdin is not open; start with interactive=true")
		}
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return kit.Result{}, err
		}
		if a.Action == "eof" {
			s.input = nil
			out["stdin_open"] = false
		}
		s.mu.Unlock()
		if a.Action == "eof" {
			err = stream.CloseInput()
		} else if a.Input == "" {
			err = fmt.Errorf("write requires input")
		} else {
			out["written"], err = io.WriteString(stream, a.Input)
		}
		return kit.Result{Output: out}, err
	default:
		s.mu.Unlock()
		return kit.Result{}, fmt.Errorf("unknown command session action")
	}
	s.mu.Unlock()
	return kit.Result{Output: out}, nil
}
