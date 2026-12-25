package main

import (
	"context"
	"errors"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/0xfakeSpike/ollupi/auth"
	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/sandbox/macrunner"
	"github.com/0xfakeSpike/ollupi/skill"
)

func TestContractRecorder(t *testing.T) {
	home := os.Getenv("OLLUPI_RECORDER_HOME")
	if home == "" {
		t.Skip("started by the Desktop protocol recorder")
	}
	// The protocol recorder follows a fixed script of literal calls.
	t.Setenv("OLLUPI_TOOL_MODE", "all")
	port := os.Getenv("OLLUPI_RECORDER_PORT")
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	h, err := newServer(ctx, home, os.Getenv("OLLUPI_GATEWAY_TOKEN"), os.Getenv("OLLUPI_OPERATOR_TOKEN"), options{
		sandboxes: map[string]sandbox.Provider{"harness": harnessbox.Provider{Dir: filepath.Join(home, "users")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Serve(ctx, ln); err != nil && ctx.Err() == nil {
		t.Fatal(err)
	}
}

func testServerOptions(t *testing.T) options {
	t.Helper()
	p, err := macrunner.New("http://127.0.0.1:59191", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	return options{sandboxes: map[string]sandbox.Provider{"mac": p}}
}

func TestServeNeedsBothTokens(t *testing.T) {
	t.Setenv("OLLUPI_GATEWAY_TOKEN", "")
	t.Setenv("OLLUPI_OPERATOR_TOKEN", "")
	if code := serve([]string{"--home", t.TempDir()}); code != 2 {
		t.Fatalf("got %d; want 2", code)
	}
}

func TestServeRefusesOneSecretForBoth(t *testing.T) {
	t.Setenv("OLLUPI_GATEWAY_TOKEN", "same")
	t.Setenv("OLLUPI_OPERATOR_TOKEN", "same")
	if code := serve([]string{"--home", t.TempDir()}); code != 2 {
		t.Fatalf("got %d; want 2", code)
	}
}

func TestANewStoreStartsWithTheAdmin(t *testing.T) {
	ctx := context.Background()
	h, err := newServer(ctx, t.TempDir(), "gateway", "operator", testServerOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if got := h.Profiles(ctx); !slices.Equal(got, []string{AdminProfile}) {
		t.Fatalf("the store holds %v", got)
	}
	u, err := h.App.User(ctx, AdminProfile)
	if err != nil || u.Name != AdminName {
		t.Fatalf("the admin is %+v, %v", u, err)
	}

	// The operator's token connects as it, with the operator's rights.
	id, err := h.Authenticate(ctx, "operator."+AdminProfile)
	if err != nil || id.User != AdminProfile || !id.Operator {
		t.Fatalf("got %+v, %v", id, err)
	}
	// The gateway's token connects as it too, without them.
	id, err = h.Authenticate(ctx, "gateway."+AdminProfile)
	if err != nil || id.User != AdminProfile || id.Operator {
		t.Fatalf("got %+v, %v", id, err)
	}

	// Connecting does not make other profiles.
	if _, err := h.Authenticate(ctx, "operator.other"); !errors.Is(err, auth.ErrUnknownToken) {
		t.Fatalf("a profile was made by connecting: %v", err)
	}
}

func TestASecondStartKeepsTheStore(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	h, err := newServer(ctx, home, "gateway", "operator", testServerOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.App.CreateUser(ctx, "Work"); err != nil {
		t.Fatal(err)
	}
	h.Close()

	h, err = newServer(ctx, home, "gateway", "operator", testServerOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if got := h.Profiles(ctx); len(got) != 2 {
		t.Fatalf("the store holds %v", got)
	}
}

func TestANewProfileStartsWithTheStarterSkills(t *testing.T) {
	ctx := context.Background()
	opts := testServerOptions(t)
	opts.starter = skill.Starter("../../examples/skills", mainRoles)
	h, err := newServer(ctx, t.TempDir(), "gateway", "operator", opts)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	// A profile the operator makes later is welcomed the same way, by user/create.
	for _, user := range []string{AdminProfile} {
		skills, _, err := h.App.Skills(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range skills {
			names = append(names, s.Name)
			if !slices.Equal(slices.Sorted(slices.Values(s.Roles)), slices.Sorted(slices.Values(mainRoles))) {
				t.Errorf("%s's skill %s has the roles %v", user, s.Name, s.Roles)
			}
		}
		slices.Sort(names)
		if want := []string{"database-migrations", "web-interface", "zhou-shenghua-woodcut-style"}; !slices.Equal(names, want) {
			t.Fatalf("%s's skills are %v, want %v", user, names, want)
		}
	}
}

func TestBuiltinsSeedOnce(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	opts := testServerOptions(t)
	h, err := newServer(ctx, home, "gateway", "operator", opts)
	if err != nil {
		t.Fatal(err)
	}
	skills, _, err := h.App.Skills(ctx, AdminProfile)
	if err != nil || len(skills) != 60 {
		t.Fatalf("initial skills %d, %v", len(skills), err)
	}
	if err := h.App.DeleteSkill(ctx, AdminProfile, "pdf-proof"); err != nil {
		t.Fatal(err)
	}
	custom := skill.Package{Name: "diff-review", Description: "custom", Instructions: "local", Roles: []string{"verify-sub-agent"}}
	if _, err := h.App.SetSkill(ctx, AdminProfile, custom); err != nil {
		t.Fatal(err)
	}
	h.Close()
	h, err = newServer(ctx, home, "gateway", "operator", opts)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	skills, _, err = h.App.Skills(ctx, AdminProfile)
	if err != nil || len(skills) != 59 {
		t.Fatalf("after restart %d, %v", len(skills), err)
	}
	got, _, err := h.App.Skill(ctx, AdminProfile, custom.Name)
	if err != nil || got.Instructions != custom.Instructions || !slices.Equal(got.Roles, custom.Roles) {
		t.Fatal("custom skill lost", err)
	}
}

func TestEmptyProfileStaysEmptyAfterUpgrade(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	opts := testServerOptions(t)
	for _, off := range []bool{true, false} {
		opts.noStarterSkills = off
		h, err := newServer(ctx, home, "gateway", "operator", opts)
		if err != nil {
			t.Fatal(err)
		}
		skills, _, err := h.App.Skills(ctx, AdminProfile)
		h.Close()
		if err != nil || len(skills) != 0 {
			t.Fatalf("disabled=%v got %d skills, %v", off, len(skills), err)
		}
	}
}
