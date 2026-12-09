package rsi

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode"
)

// Similar finds other correction tasks that look like one task, so a lesson
// can be checked beyond the single correction it was cut from. It is a
// heuristic: shared changed files and shared words, nothing semantic.
type Similar struct {
	Out *Store
}

// Match is one similar task with why it matched.
type Match struct {
	Task Task
	// Paths are the files both corrections touched.
	Paths []string
	// Text is word overlap of the two requests, from 0 to 1.
	Text float64
	// Score weighs paths and text equally, from 0 to 1.
	Score float64
}

// Find ranks the user's other correction tasks against task. It reads at most
// 50 recent tasks: the goal is a handful of neighbours for a review, not a
// search engine.
func (s *Similar) Find(ctx context.Context, src Source, task Task, limit int) ([]Match, error) {
	if s.Out == nil {
		return nil, errors.New("rsi: similar tasks need the RSI database")
	}
	if limit <= 0 {
		limit = 3
	}
	all, err := s.Out.Tasks(200)
	if err != nil {
		return nil, err
	}
	var pool []Task
	for _, t := range all {
		if t.ID == task.ID || t.User != task.User || t.Kind != "correction" || t.Split == "holdout" {
			continue
		}
		pool = append(pool, t)
		if len(pool) == 50 {
			break
		}
	}
	if len(pool) == 0 {
		return nil, nil
	}
	ask := tokens(strings.Join(task.Messages, " "))
	var matches []Match
	err = src.Read(ctx, func(rd Reader) error {
		source := changedOf(rd, task)
		for _, t := range pool {
			paths := changedOf(rd, t)
			text := overlap(ask, tokens(strings.Join(t.Messages, " ")))
			shared := sharedPaths(source, paths)
			path := 0.0
			if len(shared) > 0 {
				path = float64(len(shared)) / float64(len(union(source, paths)))
			}
			score := 0.5*text + 0.5*path
			if path == 0 && text < 0.35 {
				continue
			}
			matches = append(matches, Match{Task: t, Paths: shared, Text: text, Score: score})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Task.At.After(matches[j].Task.At)
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return matches, nil
}

// changedOf is the files a task's correction touched; empty when either state
// is not a commit.
func changedOf(rd Reader, t Task) []string {
	th, err := rd.Thread(t.Thread)
	if err != nil {
		return nil
	}
	ws, err := rd.Workspace(th.User, th.Workspace)
	if err != nil {
		return nil
	}
	_, end := snapshots(rd, t.Thread, t.InitialTurn)
	ref, err := startSnapshot(rd, t.Thread, t.ReferenceTurn)
	if err != nil {
		return nil
	}
	return ChangedPaths(repoOf(ws, end, ref), end, ref)
}

func sharedPaths(a, b []string) []string {
	in := map[string]bool{}
	for _, p := range a {
		in[p] = true
	}
	var out []string
	for _, p := range b {
		if in[p] {
			out = append(out, p)
		}
	}
	return out
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{a, b} {
		for _, p := range list {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// tokens is a cheap word set: latin words and digits, and Han character pairs,
// which is enough to compare two short requests.
func tokens(s string) map[string]bool {
	set := map[string]bool{}
	var word []rune
	var prevHan rune
	flush := func() {
		if len(word) > 0 {
			set[string(word)] = true
			word = nil
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.Is(unicode.Han, r) {
			flush()
			if prevHan != 0 {
				set[string([]rune{prevHan, r})] = true
			}
			prevHan = r
			continue
		}
		prevHan = 0
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word = append(word, r)
			continue
		}
		flush()
	}
	flush()
	return set
}

// overlap is the Jaccard index of two token sets, 0 when either is empty.
func overlap(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	both := 0
	for t := range a {
		if b[t] {
			both++
		}
	}
	return float64(both) / float64(len(a)+len(b)-both)
}
