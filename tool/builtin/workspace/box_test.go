package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

type memoryMachine struct {
	mu    sync.Mutex
	files fstest.MapFS
	ran   []sandbox.Command
}

func (m *memoryMachine) rel(p string) string { return strings.TrimPrefix(path.Clean(p), "/") }

func (m *memoryMachine) Run(_ context.Context, c sandbox.Command) (sandbox.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ran = append(m.ran, c)
	return sandbox.Result{Stdout: "ran in the machine", ExitCode: 3}, nil
}

func (m *memoryMachine) Terminal(context.Context, sandbox.TerminalSpec) (sandbox.Terminal, error) {
	return nil, errors.New("no terminal")
}

func (m *memoryMachine) Start(context.Context, sandbox.Command, io.Writer) (sandbox.Process, error) {
	return nil, errors.New("no process runs here")
}

func (m *memoryMachine) Stat(_ context.Context, p string) (fs.FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.files.Stat(m.rel(p))
}

func (m *memoryMachine) ReadDir(_ context.Context, p string) ([]fs.DirEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.files.ReadDir(m.rel(p))
}

func (m *memoryMachine) Open(_ context.Context, p string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	body, err := m.files.ReadFile(m.rel(p))
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(body)), nil
}

func (m *memoryMachine) WriteFile(_ context.Context, p string, data []byte, perm fs.FileMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[m.rel(p)] = &fstest.MapFile{Data: data, Mode: perm, ModTime: time.Now()}
	return nil
}

func (m *memoryMachine) Close() error { return nil }

const machineRoot = "/cloud/work"

func machineWith(files map[string]string) *memoryMachine {
	m := &memoryMachine{files: fstest.MapFS{}}
	for name, body := range files {
		m.files[m.rel(machineRoot+"/"+name)] = &fstest.MapFile{Data: []byte(body), Mode: 0o644, ModTime: time.Now()}
	}
	return m
}

func TestToolsRunOnTheUsersMachine(t *testing.T) {
	machines := map[string]*memoryMachine{
		"a": machineWith(map[string]string{"src/a.go": "package a\n// needle\n", ".git/HEAD": "ref\n", ".gitignore": "gen/\n", "gen/x.go": "needle\n"}),
		"b": machineWith(map[string]string{"src/b.go": "package b\n"}),
	}
	roots := []string{machineRoot}
	r, err := New(Options{
		Boxes: func(_ context.Context, user, _ string) (sandbox.Box, error) {
			m, ok := machines[user]
			if !ok {
				return nil, errors.New("no sandbox for this user")
			}
			return sandbox.Remote(m, roots, "A cloud sandbox of your own"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	specs, err := r.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	spec := map[string]kit.Spec{}
	for _, s := range specs {
		spec[s.Name] = s
	}
	if _, ok := spec["claude"]; ok {
		t.Fatal("removed claude tool is still registered")
	}
	as := func(user string) tool.Caller { return tool.Caller{User: user} }
	read := func(user, name string, args map[string]any) any {
		t.Helper()
		res, err := r.Invoke(context.Background(), tool.Call{Caller: as(user), Tool: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s as %s: %v", name, user, err)
		}
		return res.Output
	}
	act := func(user, name string, args map[string]any) (kit.Result, error) {
		t.Helper()
		ctx, call := context.Background(), tool.Call{Caller: as(user), Tool: name, Arguments: args}
		p, err := r.locals()[name].prepare(ctx, call)
		if err != nil {
			return kit.Result{}, err
		}
		return r.locals()[name].run(ctx, call, p)
	}

	if out := read("a", ToolReadFile, map[string]any{"path": "src/a.go"}).(ReadFileOutput); !strings.Contains(out.Text, "needle") {
		t.Errorf("read: %+v", out)
	}
	if out := read("a", ToolGlob, map[string]any{"pattern": "**/*.go"}).(GlobOutput); !slices.Equal(out.Files, []string{machineRoot + "/src/a.go"}) {
		t.Errorf("glob, with gen/ ignored: %+v", out)
	}
	if out := read("a", ToolGrep, map[string]any{"pattern": "needle"}).(GrepOutput); len(out.Files) != 1 || out.Files[0].Path != machineRoot+"/src/a.go" {
		t.Errorf("grep: %+v", out)
	}
	if out := read("b", ToolGlob, map[string]any{"pattern": "**/*.go"}).(GlobOutput); !slices.Equal(out.Files, []string{machineRoot + "/src/b.go"}) {
		t.Errorf("b's files: %+v", out)
	}

	if _, err := act("a", ToolWriteFile, map[string]any{"path": "src/new.go", "content": "package new\n"}); err != nil {
		t.Fatal(err)
	}
	edit := map[string]any{"path": "src/new.go", "edits": []any{map[string]any{"old_text": "package new", "new_text": "package old"}}}
	if _, err := act("a", ToolEditFile, edit); err != nil {
		t.Fatal(err)
	}
	if got := string(machines["a"].files[strings.TrimPrefix(machineRoot, "/")+"/src/new.go"].Data); got != "package old\n" {
		t.Errorf("the file on a's machine: %q", got)
	}
	if _, ok := machines["b"].files[strings.TrimPrefix(machineRoot, "/")+"/src/new.go"]; ok {
		t.Error("a's file reached b's machine")
	}
	if _, err := act("a", ToolWriteFile, map[string]any{"path": "/etc/passwd", "content": "x"}); err == nil {
		t.Error("a write outside the roots went through")
	}

	res, err := act("a", ToolRunCommand, map[string]any{"program": "make", "args": []any{"test"}, "work_dir": "src"})
	if err != nil {
		t.Fatal(err)
	}
	if out := res.Output.(CommandOutput); out.Stdout != "ran in the machine" || out.ExitCode != 3 {
		t.Errorf("command: %+v", out)
	}
	if ran := machines["a"].ran; len(ran) != 1 || ran[0].Program != "make" || ran[0].Cwd != machineRoot+"/src" {
		t.Errorf("a's machine ran %+v", ran)
	}
	if ran := machines["b"].ran; len(ran) != 0 {
		t.Errorf("b's machine ran %+v", ran)
	}

	if _, err := act("a", ToolRunCommand, map[string]any{"program": "make", "sandbox_permissions": sandboxRequireEscalated, "justification": "x"}); err == nil {
		t.Error("a command got full access on a remote sandbox")
	}
	described := Describe("Cloud", sandbox.Remote(machines["a"], roots, "A cloud sandbox of your own"), false)
	if strings.Contains(described, "require_escalated") || !strings.Contains(described, "A cloud sandbox of your own") || !strings.Contains(described, machineRoot) {
		t.Errorf("the environment of a remote sandbox is described as: %s", described)
	}
	if !strings.Contains(spec[ToolRunCommand].Description, "ENVIRONMENT") {
		t.Errorf("the tool does not point to where it runs: %s", spec[ToolRunCommand].Description)
	}

	if _, err := r.Invoke(context.Background(), tool.Call{Caller: as("nobody"), Tool: ToolGlob, Arguments: map[string]any{"pattern": "*"}}); err == nil {
		t.Error("a user with no sandbox reached one")
	}
}

func TestACallRunsInTheEnvironmentItNames(t *testing.T) {
	roots := []string{machineRoot}
	here := machineWith(map[string]string{"here.txt": "this machine\n"})
	there := machineWith(map[string]string{"there.txt": "the cloud\n"})
	r, err := New(Options{
		Boxes: func(_ context.Context, _, environment string) (sandbox.Box, error) {
			if environment == "cloud" {
				return sandbox.Remote(there, roots, "the cloud"), nil
			}
			return sandbox.Remote(here, roots, "this machine"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	glob := func(environment string) []string {
		t.Helper()
		ctx, caller := context.Background(), tool.Caller{User: "a", Environment: environment}
		res, err := r.Invoke(ctx, tool.Call{Caller: caller, Tool: ToolGlob, Arguments: map[string]any{"pattern": "**/*.txt"}})
		if err != nil {
			t.Fatalf("glob in %q: %v", environment, err)
		}
		return res.Output.(GlobOutput).Files
	}
	if files := glob(""); !slices.Equal(files, []string{machineRoot + "/here.txt"}) {
		t.Errorf("a conversation that names no environment saw %v", files)
	}
	if files := glob("cloud"); !slices.Equal(files, []string{machineRoot + "/there.txt"}) {
		t.Errorf("a conversation on the cloud saw %v", files)
	}
}

func TestACommandPreparedOnAMachineIsConfined(t *testing.T) {
	m := machineWith(map[string]string{"a.txt": "a\n"})
	r, err := New(Options{Boxes: sandbox.Fixed(sandbox.Remote(m, []string{machineRoot}, "cloud"))})
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.prepareCommand(context.Background(), tool.Call{Tool: ToolRunCommand, Arguments: map[string]any{"program": "ls"}})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Sandboxed || p.Program != "ls" || p.Cwd != machineRoot {
		t.Errorf("prepared %s", fmt.Sprintf("%+v", p))
	}
}

type brokenMachine struct {
	*memoryMachine
	broken string
}

func (m brokenMachine) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	if p == m.broken {
		return nil, errors.New("the sandbox did not answer")
	}
	return m.memoryMachine.Open(ctx, p)
}

func TestGrepReportsWhatItCouldNotRead(t *testing.T) {
	m := brokenMachine{machineWith(map[string]string{"a.txt": "needle\n", "b.txt": "needle\n"}), machineRoot + "/b.txt"}
	r, err := New(Options{Boxes: sandbox.Fixed(sandbox.Remote(m, []string{machineRoot}, "cloud"))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, caller := context.Background(), tool.Caller{User: "a"}
	res, err := r.Invoke(ctx, tool.Call{Caller: caller, Tool: ToolGrep, Arguments: map[string]any{"pattern": "needle", "files_only": true}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Output.(GrepOutput); len(got.Files) != 1 || got.Skipped != 1 {
		t.Errorf("a folder with an unreadable file: %+v", got)
	}
	if _, err := r.Invoke(ctx, tool.Call{Caller: caller, Tool: ToolGrep, Arguments: map[string]any{"pattern": "needle", "path": "b.txt"}}); err == nil {
		t.Error("an unreadable file searched as one without matches")
	}
}

func TestInvalidArgvReturnsAnArrayExampleWithoutExecuting(t *testing.T) {
	m := machineWith(nil)
	p, err := New(Options{Boxes: sandbox.Fixed(sandbox.Remote(m, []string{machineRoot}, "cloud"))})
	if err != nil {
		t.Fatal(err)
	}
	r, err := kit.New(t.Context(), nil, p)
	if err != nil {
		t.Fatal(err)
	}
	res := r.Invoke(t.Context(), tool.Call{Tool: ToolRunCommand, Arguments: map[string]any{"program": "python3", "args": "-m unittest"}})
	if !strings.Contains(res.Error, `"args":["-m","unittest"]`) || len(m.ran) != 0 {
		t.Fatalf("expected an argv correction without running: %+v; ran %d times", res, len(m.ran))
	}
}
