package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/tool"
)

func refusals(t *testing.T) (string, func(name string, args map[string]any) error) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	box, err := harnessbox.New(root)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Options{Boxes: sandbox.Fixed(box)})
	if err != nil {
		t.Fatal(err)
	}
	return root, func(name string, args map[string]any) error {
		ctx, call := context.Background(), tool.Call{Tool: name, Arguments: args}
		p, err := r.locals()[name].prepare(ctx, call)
		if err != nil {
			return err
		}
		_, err = r.locals()[name].run(ctx, call, p)
		return err
	}
}

func TestAPathOutsideIsToldWhereFilesGo(t *testing.T) {
	root, act := refusals(t)
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(elsewhere, "probe.py")
	err = act(ToolWriteFile, map[string]any{"path": file, "content": "x"})
	if err == nil || !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), "written in "+root+",") || !strings.Contains(err.Error(), "temporary") {
		t.Errorf("a write outside: %v", err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused file: %v", err)
	}
	err = act(ToolRunCommand, map[string]any{"program": "ls", "work_dir": elsewhere})
	if err == nil || !strings.HasSuffix(err.Error(), "work_dir must be in "+root) {
		t.Errorf("a command outside: %v", err)
	}
}

type protectedBox struct{ sandbox.Box }

func (protectedBox) CheckWrite([]string, string) error { return errors.New("protected file") }

func TestARefusalInsideIsLeftAsTheBoxSaidIt(t *testing.T) {
	d := dirs{box: protectedBox{}, roots: []string{"/w"}}
	if err := d.checkWrite("/w/.git/config"); err == nil || err.Error() != "protected file" {
		t.Errorf("a protected file: %v", err)
	}
}

func TestACommandLineInProgramIsExplainedNotSplit(t *testing.T) {
	root, act := refusals(t)
	const hint = "program takes only the executable"
	for _, program := range []string{"touch made", "ls -la ./src", "head -1 a.txt | wc"} {
		if err := act(ToolRunCommand, map[string]any{"program": program}); err == nil || !strings.Contains(err.Error(), hint) {
			t.Errorf("%q: %v", program, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "made")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a command line was run: %v", err)
	}
	if err := act(ToolRunCommand, map[string]any{"program": "no-such-program-here"}); err == nil || strings.Contains(err.Error(), hint) {
		t.Errorf("a missing program: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "my tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := act(ToolRunCommand, map[string]any{"program": "./my tool"}); err != nil {
		t.Errorf("a program with a space in its name: %v", err)
	}
}
