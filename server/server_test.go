package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/auth"
	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/products"
	hubrole "github.com/0xfakeSpike/ollupi/products/hub"
	"github.com/0xfakeSpike/ollupi/sandbox/macrunner"
	"github.com/0xfakeSpike/ollupi/skill"
	"github.com/0xfakeSpike/ollupi/tool"
)

func TestANewStoreGetsItsFirstProfile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	starter := func() ([]skill.Package, error) {
		return []skill.Package{{Name: "starter", Description: "d", Instructions: "i", Roles: []string{string(agent.FullMain)}}}, nil
	}
	h, err := New(ctx, Config{
		Home: t.TempDir(), Token: "secret", OperatorToken: "boss",
		First: Profile{ID: "admin", Name: "Admin"}, StarterSkills: starter, Sandboxes: testSandboxes(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if got := h.Profiles(ctx); !slices.Equal(got, []string{"admin"}) {
		t.Fatalf("the store holds %v", got)
	}
	u, err := h.App.User(ctx, "admin")
	if err != nil || u.Name != "Admin" {
		t.Fatalf("the first profile is %+v, %v", u, err)
	}
	list, _, err := h.App.Skills(ctx, "admin")
	if err != nil || !slices.ContainsFunc(list, func(s skill.Skill) bool { return s.Name == "starter" }) {
		t.Fatalf("skills = %+v, %v", list, err)
	}

	// The operator's token acts as it, with the operator's rights; the
	// gateway's as a user. Connecting makes no other profile.
	id, err := h.Authenticate(ctx, "boss.admin")
	if err != nil || id.User != "admin" || !id.Operator {
		t.Fatalf("got %+v, %v", id, err)
	}
	id, err = h.Authenticate(ctx, "secret.admin")
	if err != nil || id.User != "admin" || id.Operator {
		t.Fatalf("got %+v, %v", id, err)
	}
	if _, err := h.Authenticate(ctx, "secret.other"); !errors.Is(err, auth.ErrUnknownToken) {
		t.Fatalf("a profile was made by connecting: %v", err)
	}
}

func TestABuildWithAProfileLeavesIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	home := t.TempDir()
	h, err := New(ctx, Config{Home: home, Token: "secret", OperatorToken: "boss", First: Profile{ID: "admin", Name: "Admin"}, Sandboxes: testSandboxes(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.App.CreateUser(ctx, "Work"); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h, err = New(ctx, Config{Home: home, Token: "secret", OperatorToken: "boss", First: Profile{ID: "admin", Name: "Admin"}, Sandboxes: testSandboxes(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if got := h.Profiles(ctx); len(got) != 2 {
		t.Fatalf("the store holds %v", got)
	}
}

func TestServingAnIdleProfileWithMCPLeavesItsSandboxClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	s, err := New(ctx, Config{Home: t.TempDir(), Token: "secret", OperatorToken: "boss", First: Profile{ID: "u"},
		Sandboxes: map[string]sandbox.Provider{"fixture": harnessbox.Provider{Dir: dir}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.App.SetMCPServer(ctx, "u", account.MCPServer{Name: "idle", Command: "unused-mcp-fixture"}); err != nil {
		s.Close()
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- s.Serve(ctx, ln) }()
	res, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + ln.Addr().String() + auth.HealthPath)
	if err == nil {
		res.Body.Close()
	}
	cancel()
	if serveErr := <-stopped; serveErr != nil {
		t.Fatal(serveErr)
	}
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("gateway unavailable: %v, %v", res, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("idle startup opened a sandbox: %v, %v", files, err)
	}
}

func TestAServerCanOfferAnotherSandbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	h, err := New(ctx, Config{
		Home: t.TempDir(), Token: "secret", OperatorToken: "boss", First: Profile{ID: "admin"},
		// A cloud's sandbox would plug in here; a folder is enough to prove
		// the environment carries the provider it was made with.
		Sandboxes: map[string]sandbox.Provider{"cloud": harnessbox.Provider{Dir: t.TempDir()}},
		Sandbox:   "cloud",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	envs, _, err := h.App.Environments(ctx, "admin")
	if err != nil || len(envs) != 1 || envs[0].Provider != "cloud" {
		t.Fatalf("environments = %+v, %v", envs, err)
	}
}

func TestMacHubWorksWithoutOpeningTheRunner(t *testing.T) {
	const offline = "http://127.0.0.1:1"
	token := strings.Repeat("a", 64)
	jobs, err := macrunner.New(offline, token)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := macrunner.NewWorkspace(offline, token)
	if err != nil {
		t.Fatal(err)
	}
	for mode, provider := range map[string]sandbox.Provider{"jobs": jobs, "workspace": workspace} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s, err := New(ctx, Config{Home: t.TempDir(), Token: "secret", OperatorToken: "boss", First: Profile{ID: "u"},
				Sandboxes: map[string]sandbox.Provider{"mac": provider}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			specs, err := s.App.Tools(ctx, "u")
			if err != nil || !slices.ContainsFunc(specs, func(spec tool.Spec) bool {
				return spec.Name == hubrole.StartConversationTool && spec.Provider == products.HubProvider
			}) {
				t.Fatalf("hub tools missing: %v", err)
			}
			hub, err := s.App.StartHub(ctx, "u")
			if err != nil || hub.Kind != account.HubWorkspace {
				t.Fatalf("start hub: %+v, %v", hub, err)
			}
			display, err := s.App.ResolveWorkspace(ctx, "u", hub.ID)
			if err != nil || display.Root != "" {
				t.Fatalf("unexpected hub folder: %+v, %v", display, err)
			}
			th, err := s.App.StartThread(ctx, "u", hub.ID, "", "plan")
			if err != nil || th.Workspace != hub.ID || th.Environment != hub.Environment {
				t.Fatalf("start conversation: %+v, %v", th, err)
			}
		})
	}
}

func TestAServerRefusesAFirstSandboxItDoesNotOffer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := New(ctx, Config{Home: t.TempDir(), Token: "secret", OperatorToken: "boss", First: Profile{ID: "admin"}, Sandbox: "cloud"}); err == nil {
		t.Fatal("a server started with a sandbox it does not offer")
	}
}

func testSandboxes(t *testing.T) map[string]sandbox.Provider {
	t.Helper()
	return map[string]sandbox.Provider{"fixture": harnessbox.Provider{Dir: t.TempDir()}}
}
