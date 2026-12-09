package rsi

import (
	"os/exec"
	"sort"
	"strings"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/snapshot"
	"github.com/0xfakeSpike/ollupi/store"
)

// ChangedPaths is the files that differ between two committed snapshots. A
// turn whose state is not a commit has no comparable paths.
func ChangedPaths(repo string, a, b store.Snapshot) []string {
	if repo == "" || a.Head == "" || b.Head == "" || a.Head == b.Head {
		return nil
	}
	out, err := exec.Command("git", "-C", repo, "diff", "--name-only", a.Head, b.Head).Output()
	if err != nil {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			paths = append(paths, line)
		}
	}
	sort.Strings(paths)
	return paths
}

// repoOf is where a turn ran: the workspace's own root, or the checkout the
// snapshot recorded for a repository workspace.
func repoOf(ws account.Workspace, snaps ...store.Snapshot) string {
	if ws.Root != "" {
		return ws.Root
	}
	for _, s := range snaps {
		if s.Root != "" {
			return s.Root
		}
	}
	return ""
}

// refOf is the committed state a snapshot operation needs.
func refOf(s store.Snapshot) snapshot.Ref {
	return snapshot.Ref{Commit: s.Head}
}
