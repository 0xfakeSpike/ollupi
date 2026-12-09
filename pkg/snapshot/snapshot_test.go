package snapshot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	write(t, dir, "a.txt", "one\n")
	git(t, dir, "add", "a.txt")
	commit(t, dir, "one")
	return dir
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir, message string) string {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", message)
	return git(t, dir, "rev-parse", "HEAD")
}

func TestMaterializeChecksOutACommit(t *testing.T) {
	dir := repo(t)
	first := git(t, dir, "rev-parse", "HEAD")
	write(t, dir, "a.txt", "two\n")
	commit(t, dir, "two")

	dest := filepath.Join(t.TempDir(), "work")
	cleanup, err := Materialize(context.Background(), dir, Ref{Commit: first}, dest)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dest, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "one\n" {
		t.Errorf("checked out %q", body)
	}
	cleanup()
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Errorf("cleanup left %s: %v", dest, err)
	}
}

func TestDiffAndChangesReadTwoCommits(t *testing.T) {
	dir := repo(t)
	first := git(t, dir, "rev-parse", "HEAD")
	write(t, dir, "a.txt", "one\ntwo\n")
	write(t, dir, "b.txt", "hello\n")
	second := commit(t, dir, "second")

	diff, err := Diff(context.Background(), dir, Ref{Commit: first}, Ref{Commit: second})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(diff), "+two") || !strings.Contains(string(diff), "b.txt") {
		t.Errorf("diff %s", diff)
	}
	changes, err := Changes(context.Background(), dir, Ref{Commit: first}, Ref{Commit: second})
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]FileChange{}
	for _, ch := range changes {
		byPath[ch.Path] = ch
	}
	if a := byPath["a.txt"]; len(a.Added) != 1 || a.Added[0] != "two" || len(a.Removed) != 0 {
		t.Errorf("a.txt %+v", a)
	}
	if b := byPath["b.txt"]; !b.New || len(b.Added) != 1 || b.Added[0] != "hello" {
		t.Errorf("b.txt %+v", b)
	}
}

func TestChangesReportDeletesAndBinaryFiles(t *testing.T) {
	dir := repo(t)
	first := git(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{0, 1, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	second := commit(t, dir, "second")

	changes, err := Changes(context.Background(), dir, Ref{Commit: first}, Ref{Commit: second})
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]FileChange{}
	for _, ch := range changes {
		byPath[ch.Path] = ch
	}
	if a := byPath["a.txt"]; !a.Deleted {
		t.Errorf("a.txt %+v", a)
	}
	if b := byPath["blob.bin"]; !b.Binary || !b.New {
		t.Errorf("blob.bin %+v", b)
	}
}
