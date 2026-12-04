package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/store"
)

type checkoutTestBox struct {
	sandbox.Box
	fail   bool
	clones int
}

func (b *checkoutTestBox) CloneRepository(ctx context.Context, url, root, destination string) error {
	b.clones++
	if err := os.MkdirAll(destination, 0700); err != nil {
		return err
	}
	if b.fail {
		return errors.New("test: clone interrupted")
	}
	if err := repositoryCommand(ctx, b, root, "git", "init", "--quiet", destination); err != nil {
		return err
	}
	return repositoryCommand(ctx, b, destination, "git", "remote", "add", "origin", url)
}

func TestCheckoutReusesAnExistingRepositoryAndCleansUpFailure(t *testing.T) {
	ctx := context.Background()
	local := must[sandbox.Box](t)(harnessbox.New(t.TempDir()))
	t.Cleanup(func() { local.Close() })
	b := &checkoutTestBox{Box: local, fail: true}
	const url = "https://github.com/owner/project"
	const slug = "owner/project"
	root := b.Roots()[0]
	want := filepath.Join(root, "repositories", filepath.FromSlash(slug))
	if _, err := checkoutRepository(ctx, b, url, root, slug); err == nil {
		t.Fatal("an interrupted clone succeeded")
	}
	entries, err := os.ReadDir(filepath.Dir(want))
	if err != nil || len(entries) != 0 {
		t.Fatalf("the interrupted clone left files: %v, %v", entries, err)
	}
	b.fail = false
	if got := must[string](t)(checkoutRepository(ctx, b, url, root, slug)); got != want {
		t.Fatalf("checkout = %q, want %q", got, want)
	}
	marker := filepath.Join(want, "uncommitted.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := must[string](t)(checkoutRepository(ctx, b, url, root, slug)); got != want || b.clones != 2 {
		t.Fatalf("did not reuse checkout: %q after %d clone attempts", got, b.clones)
	}
	if _, err := os.Stat(marker); errors.Is(err, fs.ErrNotExist) {
		t.Fatal("reusing the checkout lost an uncommitted file")
	}
	if _, err := checkoutRepository(ctx, b, "https://github.com/owner/another", root, slug); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("reused a different repository: %v", err)
	}
}

func checkoutGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	cmd := exec.Command(git, append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgSign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func initCheckout(t *testing.T, dir, remote string) {
	t.Helper()
	checkoutGit(t, dir, "init", "-q", "-b", "main")
	checkoutGit(t, dir, "remote", "add", "origin", remote)
}

func writeCheckoutFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLookingAtRepositoryPathsDoesNotPrepareTheCheckout(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	f := setup(t)
	const url = "https://github.com/owner/project"
	w := must[account.Workspace](t)(f.a.AddWorkspace(f.ctx, "u", "", "", "project", url))
	place := must[account.Workspace](t)(f.a.ResolveWorkspace(f.ctx, "u", w.ID))
	env := must[account.Environment](t)(f.a.environment(f.ctx, "u", place.Environment))
	if _, err := os.Stat(f.a.envs.Root("u", env)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("resolving a path created the environment directory: %v", err)
	}
	box := must[sandbox.Box](t)(f.a.envs.In(f.ctx, "u", place.Environment))
	want := filepath.Join(box.Roots()[0], "repositories", "owner", "project")
	if place.Root != want {
		t.Fatalf("located %q, want %q", place.Root, want)
	}
	if kind := must[FileKind](t)(f.a.StatFile(f.ctx, "u", w.ID, "README.md")); kind != "" {
		t.Errorf("file in an absent checkout: %q", kind)
	}
	if _, err := os.Stat(filepath.Join(box.Roots()[0], "repositories")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lookup touched the checkout directory: %v", err)
	}
}

func TestPrepareWorkspaceMigratesImportedCheckoutBeforeExecuting(t *testing.T) {
	f := setup(t)
	source := t.TempDir()
	const url = "https://github.com/Owner/Project"
	initCheckout(t, source, url)
	writeCheckoutFile(t, source, "tracked.txt", "original\n")
	writeCheckoutFile(t, source, ".gitignore", "ignored.txt\n")
	checkoutGit(t, source, "add", ".")
	checkoutGit(t, source, "commit", "-qm", "initial")
	writeCheckoutFile(t, source, "tracked.txt", "staged\n")
	checkoutGit(t, source, "add", "tracked.txt")
	writeCheckoutFile(t, source, "tracked.txt", "unstaged\n")
	writeCheckoutFile(t, source, "untracked.txt", "untracked\n")
	writeCheckoutFile(t, source, "ignored.txt", "ignored\n")
	status := checkoutGit(t, source, "status", "--porcelain", "--ignored")
	head := checkoutGit(t, source, "rev-parse", "HEAD")

	w := must[account.Workspace](t)(f.a.AddWorkspace(f.ctx, "u", "", source, "project", url))
	// Reading metadata and explicitly inspecting an existing file both leave
	// the import in place until an operation needs a prepared checkout.
	located := must[account.Workspace](t)(f.a.ResolveWorkspace(f.ctx, "u", w.ID))
	if located.Root != w.Root || must[FileKind](t)(f.a.StatFile(f.ctx, "u", w.ID, "tracked.txt")) != FileKindFile {
		t.Fatalf("failed to locate the original import at %q", w.Root)
	}
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", w.ID, "", ""))
	box := must[sandbox.Box](t)(f.a.envs.In(f.ctx, "u", th.Environment))
	want := filepath.Join(box.Roots()[0], "repositories", "owner", "project")
	got := must[account.Workspace](t)(f.a.PrepareWorkspace(f.ctx, th, w))
	if got.Root != want || got.Environment != th.Environment {
		t.Fatalf("prepared workspace %+v, want %q in %s", got, want, th.Environment)
	}
	if got := checkoutGit(t, want, "status", "--porcelain", "--ignored"); got != status {
		t.Errorf("migrated status = %q, want %q", got, status)
	}
	if got := checkoutGit(t, want, "rev-parse", "HEAD"); got != head {
		t.Errorf("migrated HEAD = %q, want %q", got, head)
	}
	if got := checkoutGit(t, want, "show", ":tracked.txt"); got != "staged\n" {
		t.Errorf("migrated index = %q", got)
	}
	for name, body := range map[string]string{"tracked.txt": "unstaged\n", "untracked.txt": "untracked\n", "ignored.txt": "ignored\n"} {
		if got := must[[]byte](t)(os.ReadFile(filepath.Join(want, name))); string(got) != body {
			t.Errorf("migrated %q = %q, want %q", name, got, body)
		}
	}
	if got := checkoutGit(t, source, "status", "--porcelain", "--ignored"); got != status {
		t.Errorf("source status = %q, want %q", got, status)
	}

	var stored account.Workspace
	if err := f.st.Read(f.ctx, func(r store.Reader) (err error) { stored, err = r.Workspace("u", w.ID); return err }); err != nil {
		t.Fatal(err)
	}
	if stored.Root != "" || stored.Environment != th.Environment {
		t.Fatalf("stored workspace %+v, want its import path cleared with the same preferred environment", stored)
	}
	writeCheckoutFile(t, want, "untracked.txt", "modified in managed checkout\n")
	again := must[account.Workspace](t)(f.a.PrepareWorkspace(f.ctx, th, stored))
	if again.Root != want {
		t.Fatalf("resolved again to %q, want %q", again.Root, want)
	}
	if got := must[[]byte](t)(os.ReadFile(filepath.Join(again.Root, "untracked.txt"))); string(got) != "modified in managed checkout\n" {
		t.Errorf("repeat checkout overwrote %q", got)
	}
}

func TestPrepareWorkspaceDoesNotOverwriteExistingCheckoutDuringMigration(t *testing.T) {
	f := setup(t)
	source := t.TempDir()
	const url = "https://github.com/owner/project"
	initCheckout(t, source, url)
	writeCheckoutFile(t, source, "keep.txt", "source")
	w := must[account.Workspace](t)(f.a.AddWorkspace(f.ctx, "u", "", source, "project", url))
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", w.ID, "", ""))
	box := must[sandbox.Box](t)(f.a.envs.In(f.ctx, "u", th.Environment))
	target := filepath.Join(box.Roots()[0], "repositories", "owner", "project")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	initCheckout(t, target, url)
	writeCheckoutFile(t, target, "keep.txt", "target")
	if _, err := f.a.PrepareWorkspace(f.ctx, th, w); err == nil {
		t.Fatal("resolved the workspace despite a conflict between checkouts")
	}
	for dir, body := range map[string]string{source: "source", target: "target"} {
		if got := must[[]byte](t)(os.ReadFile(filepath.Join(dir, "keep.txt"))); string(got) != body {
			t.Errorf("%s changed to %q, want %q", dir, got, body)
		}
	}
	if err := f.st.Read(f.ctx, func(r store.Reader) error {
		stored, err := r.Workspace("u", w.ID)
		if err == nil && stored.Root != w.Root {
			t.Errorf("the stored import path changed from %q to %q", w.Root, stored.Root)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareWorkspaceUsesTheThreadEnvironmentForTheCheckout(t *testing.T) {
	f := setup(t)
	source := t.TempDir()
	const url = "https://github.com/owner/project"
	initCheckout(t, source, url)
	writeCheckoutFile(t, source, "source.txt", "only in the original import")
	w := must[account.Workspace](t)(f.a.AddWorkspace(f.ctx, "u", "", source, "project", url))
	other := must[account.Environment](t)(f.a.AddEnvironment(f.ctx, "u", "Other", "local", nil))
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", w.ID, other.ID, ""))
	if w.Environment == th.Environment {
		t.Fatal("the thread and workspace unexpectedly point to the same environment")
	}
	box := must[sandbox.Box](t)(f.a.envs.In(f.ctx, "u", th.Environment))
	target := filepath.Join(box.Roots()[0], "repositories", "owner", "project")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	initCheckout(t, target, url)
	got := must[account.Workspace](t)(f.a.PrepareWorkspace(f.ctx, th, w))
	if got.Root != target || got.Environment != other.ID {
		t.Fatalf("resolved to %+v, want %q in %s", got, target, other.ID)
	}
	if _, err := os.Stat(filepath.Join(target, "source.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the original environment's import crossed into the thread's environment: %v", err)
	}
}
