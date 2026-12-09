package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// FileChange is one file's line-level difference between two commits, in the
// direction a → b. It is what a person changed when they fixed a turn.
type FileChange struct {
	Path    string
	Added   []string // lines only in b
	Removed []string // lines only in a
	New     bool     // the file did not exist in a
	Deleted bool     // the file does not exist in b
	Binary  bool     // no line diff; content differs but cannot be read as text
}

// Changes reads the line difference between two commits. Both states are
// commits, so the repository itself has the content: no worktree is needed.
func Changes(ctx context.Context, repo string, a, b Ref) ([]FileChange, error) {
	if a.Commit == "" || b.Commit == "" {
		return nil, errors.New("snapshot: changes need two commits")
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "diff", "--unified=0", "--no-color", a.Commit, b.Commit)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("snapshot: changes %s..%s: %w: %s", a.Commit, b.Commit, err, out)
	}
	return parseChanges(string(out)), nil
}

// parseChanges reads `git diff --unified=0` output from a repository, where
// the labels are a/<path> and b/<path>.
func parseChanges(out string) []FileChange {
	var changes []FileChange
	var cur *FileChange
	flush := func() {
		if cur != nil && cur.Path != "" && (len(cur.Added) > 0 || len(cur.Removed) > 0 || cur.New || cur.Deleted || cur.Binary) {
			changes = append(changes, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			cur = &FileChange{}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "+++ "):
			if p := strings.TrimPrefix(line, "+++ "); p != "/dev/null" {
				cur.Path = diffPath(p)
			}
		case strings.HasPrefix(line, "--- "):
			if p := strings.TrimPrefix(line, "--- "); p == "/dev/null" {
				cur.New = true
			} else if cur.Path == "" {
				cur.Path = diffPath(p)
			}
		case strings.HasPrefix(line, "new file mode"):
			cur.New = true
		case strings.HasPrefix(line, "deleted file mode"):
			cur.Deleted = true
		case strings.HasPrefix(line, "Binary files "):
			// A binary block has no ---/+++ headers, so the path comes from
			// "Binary files a/x and b/x differ".
			cur.Binary = true
			if a, b := binaryPaths(strings.TrimPrefix(line, "Binary files ")); b != "/dev/null" {
				cur.Path = diffPath(b)
			} else if a != "" {
				cur.Path = diffPath(a)
			}
		case strings.HasPrefix(line, "@@"), strings.HasPrefix(line, "\\"):
			continue
		case strings.HasPrefix(line, "+"):
			cur.Added = append(cur.Added, strings.TrimPrefix(line, "+"))
		case strings.HasPrefix(line, "-"):
			cur.Removed = append(cur.Removed, strings.TrimPrefix(line, "-"))
		}
	}
	flush()
	return changes
}

// binaryPaths splits the two labels of a binary diff line.
func binaryPaths(rest string) (string, string) {
	rest = strings.TrimSuffix(rest, " differ")
	left, right, ok := strings.Cut(rest, " and ")
	if !ok {
		return "", ""
	}
	return left, right
}

// diffPath trims git's a/ or b/ prefix from a label, leaving the workspace
// path.
func diffPath(label string) string {
	label = strings.TrimPrefix(label, "a/")
	return strings.TrimPrefix(label, "b/")
}
