// Package harnessbox gives tests and evaluation harnesses a filesystem and
// subprocess fixture. Execution has the harness's own OS permissions.
package harnessbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/creack/pty"
)

const Name = "Harness workspace"

type Provider struct{ Dir string }

func (Provider) Name() string { return Name }
func (Provider) Check(data json.RawMessage) error {
	switch strings.TrimSpace(string(data)) {
	case "", "{}", "null":
		return nil
	default:
		return errors.New("harness workspace takes no configuration")
	}
}
func (p Provider) EnvironmentRoot(e sandbox.Env) string {
	if !filepath.IsLocal(e.User) || !filepath.IsLocal(e.ID) || filepath.Base(e.User) != e.User || filepath.Base(e.ID) != e.ID {
		return ""
	}
	return filepath.Join(p.Dir, e.User, e.ID)
}
func (p Provider) Open(_ context.Context, e sandbox.Env) (sandbox.Box, error) {
	root := p.EnvironmentRoot(e)
	if root == "" {
		return nil, errors.New("invalid harness workspace identity")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	return New(root)
}
func (Provider) Remove(context.Context, sandbox.Env) error { return nil }

func New(root string, denied ...string) (sandbox.Box, error) {
	path, err := sandbox.CanonicalDirectory(root)
	if err != nil {
		return nil, err
	}
	return &box{Box: sandbox.Remote(machine{}, []string{path}, Name), denied: denied}, nil
}

type box struct {
	sandbox.Box
	denied []string
}

func (b *box) Summary() string            { return Name }
func (*box) Enforced() bool               { return false }
func (*box) Transport() http.RoundTripper { return http.DefaultTransport }
func (b *box) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	if err := b.CheckRead(path); err != nil {
		return nil, err
	}
	return b.Box.Open(ctx, path)
}
func (b *box) CheckRead(path string) error {
	for _, dir := range b.denied {
		if sandbox.Within(dir, path) {
			return fmt.Errorf("%s: %w", path, fs.ErrPermission)
		}
	}
	return nil
}
func (b *box) WriteFile(_ context.Context, path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
}
func (*box) Canonical(_ context.Context, path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("expected an absolute path: %s", path)
	}
	var unresolved []string
	for path = filepath.Clean(path); ; path = filepath.Dir(path) {
		found, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(append([]string{found}, unresolved...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(path) == path {
			return "", err
		}
		unresolved = append([]string{filepath.Base(path)}, unresolved...)
	}
}
func (*box) Directory(_ context.Context, path string) (string, error) {
	return sandbox.CanonicalDirectory(path)
}

type machine struct{}

func (machine) Stat(_ context.Context, path string) (fs.FileInfo, error) { return os.Stat(path) }
func (machine) ReadDir(_ context.Context, path string) ([]fs.DirEntry, error) {
	return os.ReadDir(path)
}
func (machine) Open(_ context.Context, path string) (io.ReadCloser, error) { return os.Open(path) }
func (machine) WriteFile(_ context.Context, path string, data []byte, mode fs.FileMode) error {
	return os.WriteFile(path, data, mode)
}
func (machine) Close() error { return nil }

func command(ctx context.Context, c sandbox.Command) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.Program, c.Args...)
	cmd.Dir = c.Cwd
	cmd.Env = os.Environ()
	for key, value := range c.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	return cmd
}

// grouped is a command that is stopped with everything it started: killing
// only a shell leaves its children running, holding their output and locks.
func grouped(ctx context.Context, c sandbox.Command) *exec.Cmd {
	cmd := command(ctx, c)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd) }
	cmd.WaitDelay = outputGrace
	return cmd
}

func killGroup(cmd *exec.Cmd) error {
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

// outputGrace is how long a command's output may take to end after the command
// itself did. Something it left running, such as a server, can hold it open.
const outputGrace = 500 * time.Millisecond

// output collects what a command prints until it is taken. What arrives later,
// from something the command left running, is read and dropped, so that a
// server that keeps printing is not stopped by a closed pipe.
type output struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	taken bool
	write *os.File
	ended chan struct{}
}

func newOutput() (*output, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	o := &output{write: write, ended: make(chan struct{})}
	go func() {
		defer close(o.ended)
		defer read.Close()
		_, _ = io.Copy(o, read)
	}()
	return o, nil
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.taken {
		o.buf.Write(p)
	}
	return len(p), nil
}

func (o *output) take(grace context.Context) string {
	select {
	case <-o.ended:
	case <-grace.Done():
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.taken = true
	text := o.buf.String()
	o.buf = bytes.Buffer{}
	return text
}

func (machine) Run(ctx context.Context, c sandbox.Command) (sandbox.Result, error) {
	limited := ctx
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	cmd := grouped(limited, c)
	out, err := newOutput()
	if err != nil {
		return sandbox.Result{}, err
	}
	stderr, err := newOutput()
	if err != nil {
		out.write.Close()
		return sandbox.Result{}, err
	}
	cmd.Stdout, cmd.Stderr = out.write, stderr.write
	err = cmd.Start()
	out.write.Close()
	stderr.write.Close()
	if err == nil {
		err = cmd.Wait()
	}
	var exited *exec.ExitError
	if err != nil && !errors.As(err, &exited) {
		return sandbox.Result{}, err
	}
	grace, cancel := context.WithTimeout(context.Background(), outputGrace)
	defer cancel()
	res := sandbox.Result{Stdout: out.take(grace), Stderr: stderr.take(grace), ExitCode: cmd.ProcessState.ExitCode()}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		res.Signal = status.Signal().String()
		res.TimedOut = status.Signal() == syscall.SIGKILL && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded)
	}
	return res, nil
}

type process struct {
	io.ReadCloser
	io.WriteCloser
	cmd  *exec.Cmd
	once sync.Once
}

func (p *process) Close() error {
	p.once.Do(func() {
		_ = p.WriteCloser.Close()
		_ = killGroup(p.cmd)
		_ = p.cmd.Wait()
	})
	return nil
}

func (machine) Start(ctx context.Context, c sandbox.Command, stderr io.Writer) (sandbox.Process, error) {
	cmd := grouped(ctx, c)
	cmd.Stderr = stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		out.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	return &process{ReadCloser: out, WriteCloser: in, cmd: cmd}, nil
}

type terminal struct {
	*os.File
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func (machine) Terminal(_ context.Context, spec sandbox.TerminalSpec) (sandbox.Terminal, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := command(context.Background(), sandbox.Command{Program: shell, Cwd: spec.Cwd, Env: spec.Env})
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(spec.Cols), Rows: uint16(spec.Rows)})
	if err != nil {
		return nil, err
	}
	t := &terminal{File: f, cmd: cmd, done: make(chan struct{})}
	go func() {
		t.err = cmd.Wait()
		close(t.done)
	}()
	return t, nil
}
func (t *terminal) Resize(cols, rows int) error {
	return pty.Setsize(t.File, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}
func (t *terminal) Wait() (int, error) {
	<-t.done
	var exited *exec.ExitError
	if errors.As(t.err, &exited) {
		return exited.ExitCode(), nil
	}
	return t.cmd.ProcessState.ExitCode(), t.err
}
func (t *terminal) Close() error {
	_ = t.cmd.Process.Kill()
	return t.File.Close()
}
