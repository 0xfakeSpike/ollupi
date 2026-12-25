// Package workspacerunner implements the managed workspace HTTP and WebSocket protocol.
package workspacerunner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type Workspace struct {
	base, token, name string
	client            *http.Client
}

// EndpointURL validates the same credentials for fixed jobs and managed workspaces.
func EndpointURL(address, token string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return "", errors.New("runner requires an HTTPS URL (HTTP only on loopback)")
	}
	if ok, _ := regexp.MatchString("^[a-f0-9]{64}$", token); !ok {
		return "", errors.New("runner requires a 32-byte hex token")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func New(address, token, name string) (*Workspace, error) {
	base, err := EndpointURL(address, token)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Workspace{base: base, token: token, name: name, client: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (p *Workspace) Name() string                            { return p.name }
func (p *Workspace) Endpoint() string                        { return p.base }
func (*Workspace) Remove(context.Context, sandbox.Env) error { return nil }
func (*Workspace) Check(config json.RawMessage) error {
	switch strings.TrimSpace(string(config)) {
	case "", "null", "{}":
		return nil
	default:
		return errors.New("workspace is configured on the runner")
	}
}

type workspaceLocation struct {
	Endpoint string `json:"endpoint"`
	Root     string `json:"root"`
}

func (p *Workspace) EnvironmentRoot(env sandbox.Env) string {
	var loc workspaceLocation
	if json.Unmarshal(env.State, &loc) == nil && loc.Endpoint == p.Endpoint() && path.IsAbs(loc.Root) {
		return loc.Root
	}
	return ""
}

func (p *Workspace) Open(ctx context.Context, env sandbox.Env) (sandbox.Box, error) {
	key := workspaceEnvironment{User: env.User, ID: env.ID}
	b := &workspaceBox{runner: p, key: key, net: http.DefaultTransport.(*http.Transport).Clone()}
	var description struct {
		Roots          []string
		Summary        string
		Terminal       bool
		CanEscalate    bool
		CommandStreams bool
	}
	if err := b.call(ctx, "open", workspaceRequest{}, &description); err != nil {
		return nil, err
	}
	if len(description.Roots) == 0 || !path.IsAbs(description.Roots[0]) {
		_ = b.Close()
		return nil, errors.New("the workspace runner returned no absolute environment root")
	}
	if root := description.Roots[0]; env.Keep != nil && p.EnvironmentRoot(env) != root {
		raw, err := json.Marshal(workspaceLocation{Endpoint: p.Endpoint(), Root: root})
		if err == nil {
			err = env.Keep(raw)
		}
		if err != nil {
			slog.Warn("could not remember the workspace runner root for display", "environment", env.ID, "error", err)
		}
	}
	b.roots, b.summary, b.terminal = description.Roots, description.Summary, description.Terminal
	b.canEscalate = description.CanEscalate
	b.commandStreams = description.CommandStreams
	return b, nil
}

type workspaceEnvironment struct {
	User, ID string
}

type workspaceRequest struct {
	workspaceEnvironment
	Path, Other, Repository string
	Roots                   []string
	Data                    []byte
	Mode                    fs.FileMode
	Command                 sandbox.Command
	Interactive             bool `json:",omitempty"`
	Terminal                sandbox.TerminalSpec
}

type workspaceBox struct {
	runner         *Workspace
	key            workspaceEnvironment
	roots          []string
	summary        string
	terminal       bool
	canEscalate    bool
	commandStreams bool
	net            *http.Transport
}

type workspaceFailure struct {
	Message string
	Code    string
}

func (f workspaceFailure) asError() error {
	var sentinel error
	switch f.Code {
	case "not-exist":
		sentinel = fs.ErrNotExist
	case "exists":
		sentinel = fs.ErrExist
	case "permission":
		sentinel = fs.ErrPermission
	}
	if sentinel != nil {
		return fmt.Errorf("%s: %w", f.Message, sentinel)
	}
	return errors.New(f.Message)
}

func (b *workspaceBox) endpoint(op string) string {
	return b.runner.base + "/v1/workspaces/" + op
}

func (b *workspaceBox) request(ctx context.Context, op string, args workspaceRequest) (*http.Response, error) {
	args.workspaceEnvironment = b.key
	body, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint(op), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+b.runner.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := b.runner.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	defer res.Body.Close()
	var failure workspaceFailure
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&failure) == nil && failure.Message != "" {
		return nil, failure.asError()
	}
	return nil, fmt.Errorf("workspace runner: %s", res.Status)
}

func (b *workspaceBox) call(ctx context.Context, op string, args workspaceRequest, out any) error {
	if op != "run" && op != "cloneRepository" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	res, err := b.request(ctx, op, args)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	return json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out)
}

func workspaceValue[T any](ctx context.Context, b *workspaceBox, op string, args workspaceRequest) (T, error) {
	var value T
	err := b.call(ctx, op, args, &value)
	return value, err
}

func (b *workspaceBox) CloneRepository(ctx context.Context, repository, root, destination string) error {
	return b.call(ctx, "cloneRepository", workspaceRequest{Path: root, Other: destination, Repository: repository}, nil)
}

func (b *workspaceBox) Run(ctx context.Context, c sandbox.Command) (sandbox.Result, error) {
	return workspaceValue[sandbox.Result](ctx, b, "run", workspaceRequest{Command: c})
}

type workspaceFile struct {
	Base        string
	Bytes       int64
	Permissions fs.FileMode
	Modified    time.Time
}

func (f workspaceFile) Name() string               { return f.Base }
func (f workspaceFile) Size() int64                { return f.Bytes }
func (f workspaceFile) Mode() fs.FileMode          { return f.Permissions }
func (f workspaceFile) ModTime() time.Time         { return f.Modified }
func (f workspaceFile) IsDir() bool                { return f.Permissions.IsDir() }
func (f workspaceFile) Sys() any                   { return nil }
func (f workspaceFile) Type() fs.FileMode          { return f.Permissions.Type() }
func (f workspaceFile) Info() (fs.FileInfo, error) { return f, nil }

func (b *workspaceBox) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	f, err := workspaceValue[workspaceFile](ctx, b, "stat", workspaceRequest{Path: path})
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (b *workspaceBox) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	files, err := workspaceValue[[]workspaceFile](ctx, b, "readDir", workspaceRequest{Path: path})
	if err != nil {
		return nil, err
	}
	entries := make([]fs.DirEntry, len(files))
	for i := range files {
		entries[i] = files[i]
	}
	return entries, nil
}

func (b *workspaceBox) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	res, err := b.request(ctx, "openFile", workspaceRequest{Path: path})
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

func (b *workspaceBox) WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	return b.call(ctx, "writeFile", workspaceRequest{Path: path, Data: data, Mode: mode}, nil)
}

func (b *workspaceBox) Move(ctx context.Context, from, to string) error {
	return b.call(ctx, "move", workspaceRequest{Path: from, Other: to}, nil)
}

func (b *workspaceBox) Folder(ctx context.Context, name string) (string, error) {
	return workspaceValue[string](ctx, b, "folder", workspaceRequest{Path: name})
}

func (b *workspaceBox) MakeDir(ctx context.Context, path string) error {
	return b.call(ctx, "makeDir", workspaceRequest{Path: path}, nil)
}

func (b *workspaceBox) Trash(ctx context.Context, path string) error {
	return b.call(ctx, "trash", workspaceRequest{Path: path}, nil)
}

func (b *workspaceBox) Canonical(ctx context.Context, path string) (string, error) {
	return workspaceValue[string](ctx, b, "canonical", workspaceRequest{Path: path})
}

func (b *workspaceBox) Directory(ctx context.Context, path string) (string, error) {
	return workspaceValue[string](ctx, b, "directory", workspaceRequest{Path: path})
}

func (b *workspaceBox) Executable(ctx context.Context, program, cwd string) (string, error) {
	return workspaceValue[string](ctx, b, "executable", workspaceRequest{Path: program, Other: cwd})
}

func (b *workspaceBox) Same(ctx context.Context, a, other string) bool {
	same, err := workspaceValue[bool](ctx, b, "same", workspaceRequest{Path: a, Other: other})
	return err == nil && same
}

func (b *workspaceBox) Enforced() bool               { return true }
func (b *workspaceBox) CanEscalate() bool            { return b.canEscalate }
func (b *workspaceBox) Summary() string              { return b.summary }
func (b *workspaceBox) Roots() []string              { return append([]string(nil), b.roots...) }
func (b *workspaceBox) Transport() http.RoundTripper { return b.net }
func (b *workspaceBox) Fingerprint() any {
	return struct {
		Roots          []string
		Terminal       bool
		CanEscalate    bool
		CommandStreams bool
	}{b.Roots(), b.terminal, b.canEscalate, b.commandStreams}
}
func (b *workspaceBox) Check(dir string) error {
	return b.call(context.Background(), "check", workspaceRequest{Path: dir}, nil)
}
func (b *workspaceBox) CheckRead(path string) error {
	return b.call(context.Background(), "checkRead", workspaceRequest{Path: path}, nil)
}
func (b *workspaceBox) CheckWrite(roots []string, path string) error {
	return b.call(context.Background(), "checkWrite", workspaceRequest{Path: path, Roots: roots}, nil)
}
func (b *workspaceBox) Close() error {
	b.net.CloseIdleConnections()
	return b.call(context.Background(), "close", workspaceRequest{}, nil)
}

type workspaceFrame struct {
	Kind       string
	Data       []byte
	Cols, Rows int
	Exit       int
	Failure    *workspaceFailure
}

type workspaceStream struct {
	ctx    context.Context
	cancel context.CancelFunc
	conn   *websocket.Conn
	output *io.PipeReader
	done   chan struct{}
	exit   int
	err    error
}

func (b *workspaceBox) Start(ctx context.Context, c sandbox.Command, stderr io.Writer) (sandbox.Process, error) {
	return b.stream(ctx, "start", workspaceRequest{Command: c}, stderr)
}

// StartCommand requires a runner that can report the actual process exit code.
func (b *workspaceBox) StartCommand(ctx context.Context, c sandbox.Command, stderr io.Writer, interactive bool) (sandbox.CommandStream, error) {
	if !b.commandStreams {
		return nil, errors.ErrUnsupported
	}
	return b.stream(ctx, "command", workspaceRequest{Command: c, Interactive: interactive}, stderr)
}
func (s *workspaceStream) CloseInput() error {
	return wsjson.Write(s.ctx, s.conn, workspaceFrame{Kind: "eof"})
}

func (b *workspaceBox) Terminal(ctx context.Context, spec sandbox.TerminalSpec) (sandbox.Terminal, error) {
	if !b.terminal {
		return nil, errors.ErrUnsupported
	}
	return b.stream(ctx, "terminal", workspaceRequest{Terminal: spec}, io.Discard)
}

func (b *workspaceBox) stream(ctx context.Context, op string, args workspaceRequest, stderr io.Writer) (*workspaceStream, error) {
	if stderr == nil {
		stderr = io.Discard
	}
	setup, finish := context.WithTimeout(ctx, 10*time.Second)
	defer finish()
	conn, res, err := websocket.Dial(setup, b.endpoint(op), &websocket.DialOptions{
		HTTPClient: b.runner.client,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + b.runner.token}},
	})
	if err != nil {
		if res != nil && res.Body != nil {
			res.Body.Close()
		}
		return nil, err
	}
	conn.SetReadLimit(1 << 20)
	args.workspaceEnvironment = b.key
	if err := wsjson.Write(setup, conn, args); err != nil {
		conn.CloseNow()
		return nil, err
	}
	var ack workspaceFrame
	if err := wsjson.Read(setup, conn, &ack); err != nil {
		conn.CloseNow()
		return nil, err
	}
	if ack.Failure != nil {
		conn.CloseNow()
		return nil, ack.Failure.asError()
	}
	if ack.Kind != "ready" {
		conn.CloseNow()
		return nil, errors.New("workspace runner returned an invalid stream")
	}
	reading, writing := io.Pipe()
	owned, cancel := context.WithCancel(ctx)
	s := &workspaceStream{ctx: owned, cancel: cancel, conn: conn, output: reading, done: make(chan struct{})}
	go s.receive(writing, stderr)
	return s, nil
}

func (s *workspaceStream) receive(output *io.PipeWriter, stderr io.Writer) {
	defer close(s.done)
	defer s.cancel()
	defer s.conn.CloseNow()
	defer func() { _ = output.CloseWithError(s.err) }()
	for {
		var frame workspaceFrame
		if err := wsjson.Read(s.ctx, s.conn, &frame); err != nil {
			s.err = err
			return
		}
		switch frame.Kind {
		case "stdout":
			_, s.err = output.Write(frame.Data)
		case "stderr":
			_, s.err = stderr.Write(frame.Data)
		case "exit":
			s.exit = frame.Exit
			if frame.Failure != nil {
				s.err = frame.Failure.asError()
			}
			return
		}
		if s.err != nil {
			return
		}
	}
}

func (s *workspaceStream) Read(p []byte) (int, error) { return s.output.Read(p) }
func (s *workspaceStream) Write(p []byte) (int, error) {
	for written := 0; written < len(p); {
		n := min(32<<10, len(p)-written)
		if err := wsjson.Write(s.ctx, s.conn, workspaceFrame{Kind: "stdin", Data: p[written : written+n]}); err != nil {
			return written, err
		}
		written += n
	}
	return len(p), nil
}
func (s *workspaceStream) Resize(cols, rows int) error {
	return wsjson.Write(s.ctx, s.conn, workspaceFrame{Kind: "resize", Cols: cols, Rows: rows})
}
func (s *workspaceStream) Wait() (int, error) {
	<-s.done
	return s.exit, s.err
}
func (s *workspaceStream) Close() error {
	s.cancel()
	_ = s.output.Close()
	_ = s.conn.CloseNow()
	return nil
}
