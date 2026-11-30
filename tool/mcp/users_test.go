package mcp

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type serverMachine struct {
	sandbox.Machine
	user    string
	started atomic.Int32
	mu      sync.Mutex
	last    net.Conn
	ran     sandbox.Command
}

func (m *serverMachine) Start(ctx context.Context, c sandbox.Command, _ io.Writer) (sandbox.Process, error) {
	ours, theirs := net.Pipe()
	s := mcp.NewServer(&mcp.Implementation{Name: "in-the-machine", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "whose", Description: "Says whose machine this is."}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: m.user + " " + c.Env["TOKEN"]}}}, nil, nil
	})
	go s.Run(ctx, &mcp.IOTransport{Reader: theirs, Writer: theirs})
	m.started.Add(1)
	m.mu.Lock()
	m.last, m.ran = theirs, c
	m.mu.Unlock()
	return ours, nil
}

func (m *serverMachine) Close() error { return nil }

func TestAnUnavailableFirstEnvironmentDoesNotHideBuiltinTools(t *testing.T) {
	ctx := context.Background()
	users, _ := newUsers(t, ctx, map[string][]account.MCPServer{
		"empty":       nil,
		"with-server": {{Name: "own", Command: "mcp-server"}},
	}, func(_ context.Context, user, _ string) (sandbox.Box, error) {
		if user == "empty" {
			t.Error("a user with no MCP servers opened an environment")
		}
		return nil, errors.New("sandbox provider unavailable")
	})
	defer users.Close()

	for _, user := range []string{"empty", "with-server"} {
		set, err := users.Tools(ctx, user)
		if err != nil || len(set.Specs()) == 0 {
			t.Fatalf("%s: expected built-in tools, got %v", user, err)
		}
	}
	statuses, err := users.Statuses("with-server")
	if err != nil || len(statuses) != 1 || statuses[0].Connected || !strings.Contains(statuses[0].Error, "sandbox provider unavailable") {
		t.Fatalf("expected an unavailable MCP server, got %+v, %v", statuses, err)
	}
}

func TestEachUsersServersRunInTheirMachine(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	machines := map[string]*serverMachine{"a": {user: "a"}, "b": {user: "b"}, "c": {user: "c"}}
	own := func(u string) []account.MCPServer {
		return []account.MCPServer{{Name: "own", Command: "mcp-server", Args: []string{"--stdio"}, Env: map[string]string{"TOKEN": "of-" + u}}}
	}
	users, st := newUsers(t, ctx, map[string][]account.MCPServer{"a": own("a"), "b": own("b"), "c": nil}, func(_ context.Context, u, _ string) (sandbox.Box, error) {
		return sandbox.Remote(machines[u], []string{"/cloud/work"}, "cloud"), nil
	})
	defer users.Close()

	call := func(u string) (tool.Set, string) {
		t.Helper()
		set, err := users.Tools(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		out, failed := invoke(set, "own__whose", tool.Caller{})
		if failed != "" {
			t.Fatalf("%s: %v", u, failed)
		}
		return set, out
	}
	if machines["a"].started.Load() != 0 {
		t.Error("a server started before its user needed it")
	}
	setA, got := call("a")
	if got != "a of-a" {
		t.Errorf("a reached %q", got)
	}
	if _, got := call("b"); got != "b of-b" {
		t.Errorf("b reached %q", got)
	}
	if ran := machines["a"].ran; ran.Program != "mcp-server" || ran.Cwd != "/cloud/work" || len(ran.Args) != 1 {
		t.Errorf("a's machine ran %+v", ran)
	}
	if again, _ := call("a"); again != setA || machines["a"].started.Load() != 1 {
		t.Errorf("a second call: the same tools %v, started %d", again == setA, machines["a"].started.Load())
	}
	if set, err := users.Tools(ctx, "c"); err != nil || len(set.Unavailable()) != 0 || len(set.Specs()) == 0 {
		t.Errorf("c has the built-in tools alone: %v", err)
	}

	m := machines["a"]
	m.mu.Lock()
	m.last.Close()
	m.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for {
		set, err := users.Tools(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		if set != setA {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the dropped server never came back")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, got := call("a"); got != "a of-a" || m.started.Load() != 2 {
		t.Errorf("after coming back: %q, started %d", got, m.started.Load())
	}

	changed := own("a")[0]
	changed.Env["TOKEN"] = "rotated"
	if err := st.Update(ctx, func(tx store.Tx) error { return tx.PutMCPServer("a", changed) }); err != nil {
		t.Fatal(err)
	}
	if _, got := call("a"); got != "a rotated" || m.started.Load() != 3 {
		t.Errorf("after the change: %q, started %d", got, m.started.Load())
	}
}
