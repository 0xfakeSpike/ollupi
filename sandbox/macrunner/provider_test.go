package macrunner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
)

func TestLiveRunner(t *testing.T) {
	address := os.Getenv("OLLUPI_MAC_SANDBOX_URL")
	if address == "" {
		t.Skip("run npm test in ollupi-sandbox-macos for the live runner")
	}
	ctx := context.Background()
	p, err := New(address, os.Getenv("OLLUPI_MAC_SANDBOX_TOKEN"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Open(ctx, sandbox.Env{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	body, err := sandbox.ReadFile(ctx, b, "/workspace/hello.txt", 4096)
	if err != nil || string(body) != "workspace-fixture\n" {
		t.Fatalf("read: %q, %v", body, err)
	}
	result, err := b.Run(ctx, sandbox.Command{Program: "smoke", Cwd: "/workspace"})
	if err != nil || result.ExitCode != 0 || !strings.Contains(result.Stdout, "sandbox-ok") {
		t.Fatalf("job: %+v, %v", result, err)
	}
}

func TestLiveWorkspaceRunner(t *testing.T) {
	if os.Getenv("OLLUPI_MAC_WORKSPACE_TEST") != "1" {
		t.Skip("run the Mac runner smoke test with the Go workspace provider enabled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := NewWorkspace(os.Getenv("OLLUPI_MAC_SANDBOX_URL"), os.Getenv("OLLUPI_MAC_SANDBOX_TOKEN"))
	if err != nil {
		t.Fatal(err)
	}
	env := sandbox.Env{User: "smoke-profile", ID: "smoke-environment"}
	box, err := p.Open(ctx, env)
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()
	root := box.Roots()[0]
	if filepath.Base(root) != env.ID || filepath.Base(filepath.Dir(root)) != env.User {
		t.Fatalf("workspace root = %q", root)
	}
	path := filepath.Join(root, "fixture.txt")
	if err := box.WriteFile(ctx, path, []byte("workspace-fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body, err := sandbox.ReadFile(ctx, box, path, 4096)
	if err != nil || string(body) != "workspace-fixture\n" {
		t.Fatalf("read workspace file: %q, %v", body, err)
	}

	terminal, err := box.Terminal(ctx, sandbox.TerminalSpec{Cwd: root, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	if err := terminal.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(terminal, "echo terminal-$((1+1))\nexit 7\n"); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(terminal)
	if err != nil || !strings.Contains(string(output), "terminal-2") {
		t.Fatalf("terminal output: %q, %v", output, err)
	}
	if code, err := terminal.Wait(); err != nil || code != 7 {
		t.Fatalf("terminal exit: %d, %v", code, err)
	}
}
