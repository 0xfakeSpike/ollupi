package rsi

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/store"
)

func revParse(t *testing.T, repo string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestChangedPathsNamesTheFilesBetweenCommits(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "a.txt")
	runGit(t, repo, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "one")
	first := revParse(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := commitAll(t, repo, "two")

	got := ChangedPaths(repo, store.Snapshot{Head: first}, store.Snapshot{Head: second})
	if len(got) != 2 || got[0] != "a.txt" || got[1] != "b.txt" {
		t.Errorf("paths %v", got)
	}
	if ChangedPaths("", store.Snapshot{Head: first}, store.Snapshot{Head: second}) != nil {
		t.Error("a missing repository still reported paths")
	}
	if ChangedPaths(repo, store.Snapshot{}, store.Snapshot{Head: second}) != nil {
		t.Error("a snapshot without a commit reported paths")
	}
}
