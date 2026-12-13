package memory

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLegacyInventoryDoesNotMatchIncidentalWords(t *testing.T) {
	old := kept("old", GlobalPlace, "Development environment", Fact, strings.Repeat("Docker and 8GB RAM. ", 30))
	current := kept("new", GlobalPlace, "Current hardware", Fact, "32GB RAM")
	current.Keywords = []string{"RAM"}
	for _, query := range []string{"RAM", "Docker"} {
		r := Recall([]Memory{old, current}, 3200, query)
		if strings.Contains(r.Text, "8GB") || query == "RAM" && !strings.Contains(r.Text, "32GB") {
			t.Fatalf("%s: %s", query, r.Text)
		}
	}
	if len(Search([]Memory{old}, "Docker", 1)) != 1 {
		t.Fatal("lost explicit lookup")
	}
}

func TestReviewJobsCompareChangedNotesOnlyWithinScope(t *testing.T) {
	old := kept("old", GlobalPlace, "hardware", Fact, "previous machine")
	current := kept("new", GlobalPlace, "machine", Fact, "current machine")
	current.Updated = base.Add(time.Hour)
	unrelated := kept("other", Local("other"), "machine", Fact, "other")
	gone := kept("gone", GlobalPlace, "gone", Fact, "forgotten secret")
	gone.Status = Forgotten
	notes := []Memory{current, old, unrelated, gone}
	jobs := ReviewJobs(notes, base)
	if len(jobs) != 1 || !slices.Equal(jobs[0].Review, []string{"new", "old"}) {
		t.Fatalf("%+v", jobs)
	}
	if len(ReviewJobs(notes, current.Updated)) != 0 {
		t.Fatal("unchanged pass repeated")
	}
	if payload, shown := Comparison(notes, []string{"new", "gone", "old"}); len(shown) != 2 || strings.Contains(payload, "secret") {
		t.Fatal(payload)
	}
	old.Place = Local("other")
	if _, shown := Comparison([]Memory{current, old}, jobs[0].Review); len(shown) > 0 {
		t.Fatal("crossed scopes after move")
	}
}

func TestReviewRequiresRetainedReplacementAndPreservesProvenance(t *testing.T) {
	old := kept("old", GlobalPlace, "environment", Fact, "8GB")
	current := kept("new", GlobalPlace, "hardware", Fact, "32GB")
	current.EvidenceSeq = 10
	notes := []Memory{old, current}
	for _, pairs := range []string{`[{"old":1,"keep":1}]`, `[{"old":1,"keep":3}]`, `[{"old":1,"keep":2},{"old":2,"keep":1}]`, `[{"old":1,"keep":2,"text":"rewrite"}]`, `[{"old":2,"keep":1}]`} {
		if changes, _ := RetireReplaced(fmt.Sprintf(`{"retire":%s}`, pairs), notes, base); len(changes) != 0 {
			t.Fatal(pairs)
		}
	}
	const response = `{"retire":[{"old":1,"keep":2}]}`
	changes, err := RetireReplaced(response, notes, base)
	if err != nil || len(changes) != 1 || changes[0].Status != Retired || changes[0].Text != old.Text || !slices.Equal(changes[0].Sources, old.Sources) {
		t.Fatal(changes, err)
	}
	notes[0].UserEdited = true
	if changes, _ := RetireReplaced(response, notes, base); len(changes) > 0 {
		t.Fatal("overrode user")
	}
	if changes := Apply(Batch{Existing: changes, EndedSeq: 10, Place: GlobalPlace}, []Operation{{Action: Add, Topic: old.Topic, Text: old.Text, Kind: Fact}}, base, nil); len(changes) != 0 {
		t.Fatal("replayed old evidence")
	}
}
