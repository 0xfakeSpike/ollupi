package macrunner

import (
	"context"
	"os"
	"strings"
	"testing"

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
