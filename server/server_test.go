package server

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/auth"
	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/skill"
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
