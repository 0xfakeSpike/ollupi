package rsi

import (
	"context"
	"fmt"
	"strings"

	"github.com/0xfakeSpike/ollupi/pkg/snapshot"
	"github.com/0xfakeSpike/ollupi/store"
)

// CheckDraft is what one correction suggests as checks, before a person
// reviews it. Skipped names the changed paths no file check can judge;
// Truncated says the limit cut the list.
type CheckDraft struct {
	Checks    []Check
	Files     []string
	Skipped   []string
	Truncated bool
}

// DraftChecks turns the user's own fix into candidate checks: a line they
// removed must be gone, a line they added must be present, a file they created
// must exist. It is a draft, not a judge — the user's correction is the
// standard answer, but one exact line is a crude assertion, so a person
// reviews and edits before it is written.
func DraftChecks(ctx context.Context, src Source, repo string, task Task, limit int) (CheckDraft, error) {
	if task.Kind != "correction" {
		return CheckDraft{}, fmt.Errorf("rsi: task %s is a %s; only a correction has a fix to learn checks from", task.ID, task.Kind)
	}
	if limit <= 0 {
		limit = 12
	}
	var end, ref store.Snapshot
	err := src.Read(ctx, func(rd Reader) error {
		_, end = snapshots(rd, task.Thread, task.InitialTurn)
		if end.Hash == "" {
			return fmt.Errorf("rsi: turn %s has no end snapshot", task.InitialTurn)
		}
		var err error
		ref, err = startSnapshot(rd, task.Thread, task.ReferenceTurn)
		return err
	})
	if err != nil {
		return CheckDraft{}, err
	}
	changes, err := snapshot.Changes(ctx, repo, refOf(end), refOf(ref))
	if err != nil {
		return CheckDraft{}, err
	}
	draft := CheckDraft{}
	for _, ch := range changes {
		if ch.Binary || ch.Deleted {
			draft.Skipped = append(draft.Skipped, ch.Path)
			continue
		}
		var file []Check
		if ch.New {
			file = append(file, Check{Kind: "file", Name: "exists " + ch.Path, Path: ch.Path})
		}
		// Removed lines first: a correction usually deletes the wrong thing.
		for _, line := range meaningful(ch.Removed) {
			file = append(file, Check{Kind: "file", Name: "absent " + short(ch.Path, line), Path: ch.Path, Absent: line})
		}
		for _, line := range meaningful(ch.Added) {
			file = append(file, Check{Kind: "file", Name: "contains " + short(ch.Path, line), Path: ch.Path, Contains: line})
		}
		if len(file) == 0 {
			draft.Skipped = append(draft.Skipped, ch.Path)
			continue
		}
		draft.Files = append(draft.Files, ch.Path)
		for _, c := range file {
			if len(draft.Checks) >= limit {
				draft.Truncated = true
				break
			}
			draft.Checks = append(draft.Checks, c)
		}
	}
	return draft, nil
}

// meaningful keeps the lines worth asserting: not blank, not a lone brace or
// punctuation mark, and not a duplicate. Indentation is dropped so a code
// formatter does not break the check.
func meaningful(lines []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range lines {
		text := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if len([]rune(text)) < 3 {
			continue
		}
		if strings.Trim(text, "{}()[];,.<>-+*/=:") == "" {
			continue
		}
		text = shorten(text, 200)
		if seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
	}
	return out
}

func short(path, line string) string {
	return path + ": " + shorten(line, 40)
}
