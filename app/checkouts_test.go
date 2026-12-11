package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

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

type cloneTimeoutBox struct {
	sandbox.Box
	timeout   time.Duration
	remaining time.Duration
}

func (b *cloneTimeoutBox) Run(ctx context.Context, c sandbox.Command) (sandbox.Result, error) {
	if c.Program == "git" && len(c.Args) > 0 && c.Args[0] == "clone" {
		b.timeout = c.Timeout
		if deadline, ok := ctx.Deadline(); ok {
			b.remaining = time.Until(deadline)
		}
		return sandbox.Result{}, context.Canceled
	}
	return b.Box.Run(ctx, c)
}

func TestMissingImportAllowsFullCloneTimeout(t *testing.T) {
	local := must[sandbox.Box](t)(harnessbox.New(t.TempDir()))
	t.Cleanup(func() { local.Close() })
	b := &cloneTimeoutBox{Box: local}
	w := account.Workspace{Root: filepath.Join(t.TempDir(), "missing"), GitHubURL: "https://github.com/owner/project"}
	_, err := migrateRepository(t.Context(), b, w, b.Roots()[0], "owner/project")
	if err == nil || b.timeout != repositoryCloneTimeout || b.remaining < b.timeout-time.Second {
		t.Fatalf("clone timeout %s, enclosing deadline in %s, error %v", b.timeout, b.remaining, err)
	}
}

type slowCloneBox struct {
	sandbox.Box
	started      time.Time
	transferFor  time.Duration
	finishAfter  time.Duration
	unobservable bool
}

func (b *slowCloneBox) CloneRepository(ctx context.Context, _, _, _ string) error {
	select {
	case <-time.After(b.finishAfter):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *slowCloneBox) ReadDir(context.Context, string) ([]fs.DirEntry, error) {
	if b.unobservable {
		return nil, fs.ErrPermission
	}
	// One byte per minute is still progress, even within the same disk block.
	n := min(time.Since(b.started), b.transferFor) / time.Minute
	return fstest.MapFS{"tmp_pack_test": {Data: make([]byte, n)}}.ReadDir(".")
}

func (b *slowCloneBox) Stat(context.Context, string) (fs.FileInfo, error) {
	return nil, fs.ErrPermission
}

func TestCloneProgressLimits(t *testing.T) {
	for _, tc := range []struct {
		name       string
		grows      time.Duration
		finishes   time.Duration
		wantTime   time.Duration
		wantErr    error
		probeFails bool
	}{
		{"stalled from start", 0, time.Hour, 5 * time.Minute, errCloneStalled, false},
		{"stalled after growth", 4 * time.Minute, time.Hour, 9 * time.Minute, errCloneStalled, false},
		{"slow but moving", time.Hour, 12 * time.Minute, 12 * time.Minute, nil, false},
		{"hard limit while moving", time.Hour, time.Hour, 30 * time.Minute, errCloneTimeout, false},
		{"failed probes", 0, 8 * time.Minute, 8 * time.Minute, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &slowCloneBox{started: time.Now(), transferFor: tc.grows, finishAfter: tc.finishes, unobservable: tc.probeFails}
				err := cloneRepository(t.Context(), b, "repo", "/base", "/stage")
				if !errors.Is(err, tc.wantErr) || time.Since(b.started) != tc.wantTime {
					t.Fatalf("finished after %s with %v, want %s and %v", time.Since(b.started), err, tc.wantTime, tc.wantErr)
				}
			})
		})
	}
}

func TestCloneSizeInStagingDirectory(t *testing.T) {
	local := must[sandbox.Box](t)(harnessbox.New(t.TempDir()))
	t.Cleanup(func() { local.Close() })
	base := local.Roots()[0]
	stage := filepath.Join(base, "clone with spaces")
	if size, ok := sampleCloneSize(t.Context(), local, base, stage); !ok || size != (cloneSize{}) {
		t.Fatalf("missing stage: size %+v, known %v", size, ok)
	}
	pack := filepath.Join(stage, ".git", "objects", "pack")
	if err := os.MkdirAll(pack, 0700); err != nil {
		t.Fatal(err)
	}
	writeCheckoutFile(t, pack, "tmp_pack_test", "123")
	if size, ok := sampleCloneSize(t.Context(), local, base, stage); !ok || size != (cloneSize{pack: true, bytes: 3}) {
		t.Fatalf("pack sample: size %+v, known %v", size, ok)
	}
	if err := os.Rename(filepath.Join(pack, "tmp_pack_test"), filepath.Join(pack, "finished.pack")); err != nil {
		t.Fatal(err)
	}
	if size, ok := sampleCloneSize(t.Context(), local, base, stage); !ok || size.pack || size.bytes == 0 {
		t.Fatalf("staging directory sample: size %+v, known %v", size, ok)
	}
}

func TestSlowCloneRespectsCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &slowCloneBox{started: time.Now(), finishAfter: time.Hour}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if err := cloneRepository(ctx, b, "repo", "/base", "/stage"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("caller deadline: %v", err)
		}
	})
}

type deniedImportBox struct {
	*checkoutTestBox
	source string
}

func (b deniedImportBox) Directory(ctx context.Context, path string) (string, error) {
	if path == b.source {
		return "", &fs.PathError{Op: "stat", Path: path, Err: fs.ErrPermission}
	}
	return b.Box.Directory(ctx, path)
}

func TestInaccessibleImportDoesNotTriggerClone(t *testing.T) {
	local := must[sandbox.Box](t)(harnessbox.New(t.TempDir()))
	t.Cleanup(func() { local.Close() })
	b := deniedImportBox{checkoutTestBox: &checkoutTestBox{Box: local}, source: t.TempDir()}
	w := account.Workspace{Root: b.source, GitHubURL: "https://github.com/owner/project"}
	_, err := migrateRepository(context.Background(), b, w, b.Roots()[0], "owner/project")
	if !errors.Is(err, fs.ErrPermission) || b.clones != 0 {
		t.Fatalf("inaccessible import: error %v, clone attempts %d", err, b.clones)
	}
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

type originCommandBox struct {
	sandbox.Box
	result sandbox.Result
	err    error
}

func (b originCommandBox) Run(context.Context, sandbox.Command) (sandbox.Result, error) {
	return b.result, b.err
}

func TestCheckoutReportsWhyItCouldNotReadOrigin(t *testing.T) {
	const url = "https://github.com/owner/project"
	const license = "You have not agreed to the Xcode and Apple SDKs license."
	dir := t.TempDir()
	checkoutGit(t, dir, "init", "-q")
	local := must[sandbox.Box](t)(harnessbox.New(dir))
	t.Cleanup(func() { local.Close() })

	for _, tc := range []struct {
		name string
		box  sandbox.Box
		want string
	}{
		{"missing origin", local, "no remote.origin.url"},
		{"empty origin", originCommandBox{Box: local, result: sandbox.Result{Stdout: "\n"}}, "no remote.origin.url"},
		{"runner error", originCommandBox{Box: local, err: context.DeadlineExceeded}, "context deadline exceeded"},
		{"runner timeout with output", originCommandBox{Box: local, err: errors.New("git timed out; stdout: https://user:secret@example.com/repo")}, "git timed out; stdout: [URL]"},
		{"license on stderr", originCommandBox{Box: local, result: sandbox.Result{ExitCode: 69, Stderr: license, Stdout: "Press enter to continue"}}, "status 69: " + license},
		{"license on stdout", originCommandBox{Box: local, result: sandbox.Result{ExitCode: 1, Stdout: "\n" + license + "\nPress enter to display the license"}}, "status 1: " + license},
		{"silent failure", originCommandBox{Box: local, result: sandbox.Result{ExitCode: 128}}, "status 128"},
		{"URL in diagnostic", originCommandBox{Box: local, result: sandbox.Result{ExitCode: 1, Stderr: "fatal: invalid URL https://user:secret@example.com/repo"}}, "status 1: fatal: invalid URL [URL]"},
		{"mismatched origin", originCommandBox{Box: local, result: sandbox.Result{Stdout: "https://user:secret@example.com/other/repo"}}, "does not match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := checkRepository(t.Context(), tc.box, url, dir)
			if !errors.Is(err, ErrInvalidPath) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("error includes origin credentials: %v", err)
			}
		})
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

func TestMissingImportFallsBackToManagedRepository(t *testing.T) {
	f := setup(t)
	source := t.TempDir()
	const url = "https://github.com/owner/project"
	initCheckout(t, source, url)
	writeCheckoutFile(t, source, "tracked.txt", "from repository\n")
	checkoutGit(t, source, "add", ".")
	checkoutGit(t, source, "commit", "-qm", "initial")
	w := must[account.Workspace](t)(f.a.AddWorkspace(f.ctx, "u", "", source, "project", url))
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", w.ID, "", ""))
	box := must[sandbox.Box](t)(f.a.envs.In(f.ctx, "u", th.Environment))
	target := filepath.Join(box.Roots()[0], "repositories", "owner", "project")
	remote := filepath.Join(t.TempDir(), "upstream")
	if err := os.Rename(source, remote); err != nil {
		t.Fatal(err)
	}
	if got := must[FileKind](t)(f.a.StatFile(f.ctx, "u", w.ID, "tracked.txt")); got != "" {
		t.Fatalf("missing checkout returned file kind %q", got)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lookup prepared checkout: %v", err)
	}
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	if _, err := f.a.PrepareWorkspace(f.ctx, th, w); err == nil {
		t.Fatal("expected clone to fail while HTTPS is disabled")
	}
	if got := must[account.Workspace](t)(f.a.ResolveWorkspace(f.ctx, "u", w.ID)); got.Root != w.Root {
		t.Fatalf("failed clone changed old binding to %q", got.Root)
	}
	checkoutGit(t, remote, "config", "--global", "url."+remote+".insteadOf", url)
	got := must[account.Workspace](t)(f.a.PrepareWorkspace(f.ctx, th, w))
	if got.Root != target || string(must[[]byte](t)(os.ReadFile(filepath.Join(target, "tracked.txt")))) != "from repository\n" {
		t.Fatalf("expected repository contents in managed checkout %q, got %q", target, got.Root)
	}
	if stored := must[account.Workspace](t)(f.a.ResolveWorkspace(f.ctx, "u", w.ID)); stored.Root != target {
		t.Fatalf("successful clone left workspace bound to %q", stored.Root)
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

func TestMissingImportReusesOnlyMatchingManagedCheckout(t *testing.T) {
	f := setup(t)
	source := t.TempDir()
	const url = "https://github.com/owner/project"
	initCheckout(t, source, url)
	w := must[account.Workspace](t)(f.a.AddWorkspace(f.ctx, "u", "", source, "project", url))
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", w.ID, "", ""))
	box := must[sandbox.Box](t)(f.a.envs.In(f.ctx, "u", th.Environment))
	target := filepath.Join(box.Roots()[0], "repositories", "owner", "project")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	initCheckout(t, target, "https://github.com/owner/other")
	writeCheckoutFile(t, target, "local.txt", "keep")
	if err := os.Rename(source, filepath.Join(t.TempDir(), "moved")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.PrepareWorkspace(f.ctx, th, w); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("accepted a different repository: %v", err)
	}
	checkoutGit(t, target, "remote", "set-url", "origin", url)
	if kind := must[FileKind](t)(f.a.StatFile(f.ctx, "u", w.ID, "local.txt")); kind != FileKindFile {
		t.Fatalf("managed file not found: %q", kind)
	}
	if got := must[account.Workspace](t)(f.a.PrepareWorkspace(f.ctx, th, w)); got.Root != target {
		t.Fatalf("prepared %q, want %q", got.Root, target)
	}
	if got := must[[]byte](t)(os.ReadFile(filepath.Join(target, "local.txt"))); string(got) != "keep" {
		t.Fatalf("managed file changed to %q", got)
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
