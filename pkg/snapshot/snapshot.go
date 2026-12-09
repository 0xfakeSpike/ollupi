// Package snapshot turns a committed workspace state into a git worktree and
// reads the difference between two commits. A snapshot is a commit id, not a
// copy of the files: only a clean turn start is a state a replay can return
// to, and the repository itself keeps the content.
package snapshot

// Ref is one committed state a replay starts from.
type Ref struct {
	Commit string
}
