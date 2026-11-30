package macrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Legacy is the Mac runner's desktop-only provider for existing local
// environments. It uses their original Mac paths and does not create new ones.
type Legacy struct {
	*Provider
	scratch       func(context.Context, sandbox.Env) (bool, error)
	existingOnly  bool
	workspaceMode bool
}

func NewLegacy(address, token string, scratch func(context.Context, sandbox.Env) (bool, error)) (*Legacy, error) {
	return newBoxProvider(address, token, scratch, true, false)
}

func NewDesktop(address, token string) (*Legacy, error) {
	return newBoxProvider(address, token, nil, false, false)
}

// NewWorkspace reaches the standalone runner's managed workspaces API.
func NewWorkspace(address, token string) (*Legacy, error) {
	return newBoxProvider(address, token, nil, false, true)
}

func newBoxProvider(address, token string, scratch func(context.Context, sandbox.Env) (bool, error), existingOnly, workspaceMode bool) (*Legacy, error) {
	p, err := New(address, token)
	if err != nil {
		return nil, err
	}
	u, _ := url.Parse(p.base)
	if !workspaceMode && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
		return nil, errors.New("the legacy Mac sandbox requires a loopback runner")
	}
	p.client.Timeout = 0
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	p.client.Transport = transport
	return &Legacy{Provider: p, scratch: scratch, existingOnly: existingOnly, workspaceMode: workspaceMode}, nil
}

func (p *Legacy) ExistingOnly() bool { return p.existingOnly }

func (p *Legacy) Open(ctx context.Context, env sandbox.Env) (sandbox.Box, error) {
	key := desktopEnvironment{User: env.User, ID: env.ID}
	if p.scratch != nil {
		reuse, err := p.scratch(ctx, env)
		if err != nil {
			return nil, err
		}
		key.ReuseScratch = reuse
	}
	b := &desktopBox{runner: p, key: key, net: http.DefaultTransport.(*http.Transport).Clone()}
	var description struct {
		Roots   []string
		Summary string
	}
	if err := b.call(ctx, "open", desktopRequest{}, &description); err != nil {
		return nil, err
	}
	if len(description.Roots) == 0 {
		return nil, errors.New("the Mac runner returned no environment root")
	}
	b.roots, b.summary = description.Roots, description.Summary
	return b, nil
}

type desktopEnvironment struct {
	User, ID     string
	ReuseScratch bool
}

type desktopRequest struct {
	desktopEnvironment
	Path, Other, Repository string
	Roots                   []string
	Data                    []byte
	Mode                    fs.FileMode
	Command                 sandbox.Command
	Terminal                sandbox.TerminalSpec
}

type desktopBox struct {
	runner  *Legacy
	key     desktopEnvironment
	roots   []string
	summary string
	net     *http.Transport
}

type desktopFailure struct {
	Message string
	Code    string
}

func (f desktopFailure) asError() error {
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

func (b *desktopBox) endpoint(op string) string {
	if b.runner.workspaceMode {
		return b.runner.base + "/v1/workspaces/" + op
	}
	return b.runner.base + "/v1/desktop/" + op
}

func (b *desktopBox) request(ctx context.Context, op string, args desktopRequest) (*http.Response, error) {
	args.desktopEnvironment = b.key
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
	var failure desktopFailure
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&failure) == nil && failure.Message != "" {
		return nil, failure.asError()
	}
	return nil, fmt.Errorf("Mac runner: %s", res.Status)
}

func (b *desktopBox) call(ctx context.Context, op string, args desktopRequest, out any) error {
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

func desktopValue[T any](ctx context.Context, b *desktopBox, op string, args desktopRequest) (T, error) {
	var value T
	err := b.call(ctx, op, args, &value)
	return value, err
}

func (b *desktopBox) CloneRepository(ctx context.Context, repository, root, destination string) error {
	return b.call(ctx, "cloneRepository", desktopRequest{Path: root, Other: destination, Repository: repository}, nil)
}

func (b *desktopBox) Run(ctx context.Context, c sandbox.Command) (sandbox.Result, error) {
	return desktopValue[sandbox.Result](ctx, b, "run", desktopRequest{Command: c})
}

type desktopFile struct {
	Base        string
	Bytes       int64
	Permissions fs.FileMode
	Modified    time.Time
}

func (f desktopFile) Name() string               { return f.Base }
func (f desktopFile) Size() int64                { return f.Bytes }
func (f desktopFile) Mode() fs.FileMode          { return f.Permissions }
func (f desktopFile) ModTime() time.Time         { return f.Modified }
func (f desktopFile) IsDir() bool                { return f.Permissions.IsDir() }
func (f desktopFile) Sys() any                   { return nil }
func (f desktopFile) Type() fs.FileMode          { return f.Permissions.Type() }
func (f desktopFile) Info() (fs.FileInfo, error) { return f, nil }

func (b *desktopBox) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	f, err := desktopValue[desktopFile](ctx, b, "stat", desktopRequest{Path: path})
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (b *desktopBox) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	files, err := desktopValue[[]desktopFile](ctx, b, "readDir", desktopRequest{Path: path})
	if err != nil {
		return nil, err
	}
	entries := make([]fs.DirEntry, len(files))
	for i := range files {
		entries[i] = files[i]
	}
	return entries, nil
}

func (b *desktopBox) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	res, err := b.request(ctx, "openFile", desktopRequest{Path: path})
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

func (b *desktopBox) WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	return b.call(ctx, "writeFile", desktopRequest{Path: path, Data: data, Mode: mode}, nil)
}

func (b *desktopBox) Move(ctx context.Context, from, to string) error {
	return b.call(ctx, "move", desktopRequest{Path: from, Other: to}, nil)
}

func (b *desktopBox) Folder(ctx context.Context, name string) (string, error) {
	return desktopValue[string](ctx, b, "folder", desktopRequest{Path: name})
}

func (b *desktopBox) MakeDir(ctx context.Context, path string) error {
	return b.call(ctx, "makeDir", desktopRequest{Path: path}, nil)
}

func (b *desktopBox) Trash(ctx context.Context, path string) error {
	return b.call(ctx, "trash", desktopRequest{Path: path}, nil)
}

func (b *desktopBox) Canonical(ctx context.Context, path string) (string, error) {
	return desktopValue[string](ctx, b, "canonical", desktopRequest{Path: path})
}

func (b *desktopBox) Directory(ctx context.Context, path string) (string, error) {
	return desktopValue[string](ctx, b, "directory", desktopRequest{Path: path})
}

func (b *desktopBox) Executable(ctx context.Context, program, cwd string) (string, error) {
	return desktopValue[string](ctx, b, "executable", desktopRequest{Path: program, Other: cwd})
}

func (b *desktopBox) Same(ctx context.Context, a, other string) bool {
	same, err := desktopValue[bool](ctx, b, "same", desktopRequest{Path: a, Other: other})
	return err == nil && same
}

func (b *desktopBox) Enforced() bool               { return true }
func (b *desktopBox) CanEscalate() bool            { return !b.runner.workspaceMode }
func (b *desktopBox) Summary() string              { return b.summary }
func (b *desktopBox) Roots() []string              { return append([]string(nil), b.roots...) }
func (b *desktopBox) Fingerprint() any             { return b.Roots() }
func (b *desktopBox) Transport() http.RoundTripper { return b.net }
func (b *desktopBox) Check(dir string) error {
	return b.call(context.Background(), "check", desktopRequest{Path: dir}, nil)
}
func (b *desktopBox) CheckRead(path string) error {
	return b.call(context.Background(), "checkRead", desktopRequest{Path: path}, nil)
}
func (b *desktopBox) CheckWrite(roots []string, path string) error {
	return b.call(context.Background(), "checkWrite", desktopRequest{Path: path, Roots: roots}, nil)
}
func (b *desktopBox) Close() error {
	b.net.CloseIdleConnections()
	return b.call(context.Background(), "close", desktopRequest{}, nil)
}

type desktopFrame struct {
	Kind       string
	Data       []byte
	Cols, Rows int
	Exit       int
	Failure    *desktopFailure
}

type desktopStream struct {
	ctx    context.Context
	cancel context.CancelFunc
	conn   *websocket.Conn
	output *io.PipeReader
	done   chan struct{}
	exit   int
	err    error
}

func (b *desktopBox) Start(ctx context.Context, c sandbox.Command, stderr io.Writer) (sandbox.Process, error) {
	return b.stream(ctx, "start", desktopRequest{Command: c}, stderr)
}

func (b *desktopBox) Terminal(ctx context.Context, spec sandbox.TerminalSpec) (sandbox.Terminal, error) {
	if b.runner.workspaceMode {
		return nil, errors.ErrUnsupported
	}
	return b.stream(ctx, "terminal", desktopRequest{Terminal: spec}, io.Discard)
}

func (b *desktopBox) stream(ctx context.Context, op string, args desktopRequest, stderr io.Writer) (*desktopStream, error) {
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
	args.desktopEnvironment = b.key
	if err := wsjson.Write(setup, conn, args); err != nil {
		conn.CloseNow()
		return nil, err
	}
	var ack desktopFrame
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
		return nil, errors.New("Mac runner returned an invalid stream")
	}
	reading, writing := io.Pipe()
	owned, cancel := context.WithCancel(ctx)
	s := &desktopStream{ctx: owned, cancel: cancel, conn: conn, output: reading, done: make(chan struct{})}
	go s.receive(writing, stderr)
	return s, nil
}

func (s *desktopStream) receive(output *io.PipeWriter, stderr io.Writer) {
	defer close(s.done)
	defer s.cancel()
	defer s.conn.CloseNow()
	defer func() { _ = output.CloseWithError(s.err) }()
	for {
		var frame desktopFrame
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

func (s *desktopStream) Read(p []byte) (int, error) { return s.output.Read(p) }
func (s *desktopStream) Write(p []byte) (int, error) {
	for written := 0; written < len(p); {
		n := min(32<<10, len(p)-written)
		if err := wsjson.Write(s.ctx, s.conn, desktopFrame{Kind: "stdin", Data: p[written : written+n]}); err != nil {
			return written, err
		}
		written += n
	}
	return len(p), nil
}
func (s *desktopStream) Resize(cols, rows int) error {
	return wsjson.Write(s.ctx, s.conn, desktopFrame{Kind: "resize", Cols: cols, Rows: rows})
}
func (s *desktopStream) Wait() (int, error) {
	<-s.done
	return s.exit, s.err
}
func (s *desktopStream) Close() error {
	s.cancel()
	_ = s.output.Close()
	_ = s.conn.CloseNow()
	return nil
}
