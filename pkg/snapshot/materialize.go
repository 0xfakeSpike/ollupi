package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Materialize restores a commit into a new git worktree at dest. The returned
// cleanup removes the worktree; it is safe to call more than once.
func Materialize(ctx context.Context, repo string, ref Ref, dest string) (func(), error) {
	if ref.Commit == "" {
		return nil, errors.New("snapshot: no commit")
	}
	var err error
	dest, err = filepath.Abs(dest)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return nil, err
	}
	if _, err := localGit(ctx, repo, "worktree", "add", "--detach", dest, ref.Commit); err != nil {
		return nil, err
	}
	cleanup := func() {
		ctx := context.WithoutCancel(ctx)
		if _, err := localGit(ctx, repo, "worktree", "remove", "--force", dest); err != nil {
			os.RemoveAll(dest)
			_, _ = localGit(ctx, repo, "worktree", "prune")
		}
	}
	return cleanup, nil
}

// Diff is the patch between two commits.
func Diff(ctx context.Context, repo string, a, b Ref) ([]byte, error) {
	if a.Commit == "" || b.Commit == "" {
		return nil, errors.New("snapshot: diff needs two commits")
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "diff", "--binary", "--no-color", a.Commit, b.Commit)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("snapshot: diff %s..%s: %w: %s", a.Commit, b.Commit, err, out)
	}
	return out, nil
}

func localGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("git %s: %w: %s", args[0], err, out)
	}
	return out, nil
}
