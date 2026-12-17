package schedule

import (
	"testing"

	"github.com/0xfakeSpike/ollupi/store"
)

func TestAdmissionPolicyUsesOneSnapshot(t *testing.T) {
	p := admissionPolicy{slots: 3, userSlots: 1}
	running := []store.Runnable{{ID: "a", User: "alice"}}
	reads := 0
	_, err := p.candidates(running, func(limit int, full []string) ([]store.Runnable, error) {
		reads++
		if limit != 3 || len(full) != 1 || full[0] != "alice" {
			t.Fatal(limit, full)
		}
		return nil, nil
	})
	if err != nil || reads != 1 {
		t.Fatal(reads, err)
	}
	jobs := p.selectJobs([]store.Runnable{
		{ID: "a", User: "alice"}, {ID: "a2", User: "alice"},
		{ID: "b", User: "bob"}, {ID: "b2", User: "bob"},
		{ID: "c", User: "carol"}, {ID: "d", User: "david"},
	}, running)
	if len(jobs) != 2 || jobs[0].ID != "b" || jobs[1].ID != "c" || len(running) != 1 || running[0].ID != "a" {
		t.Fatal(jobs, running)
	}
}

// Changing the candidate window changes fairness. Keep the current single
// read, including when the window contains only jobs for the same user.
func TestPolicyKeepsCandidateWindowAndQueueOrder(t *testing.T) {
	p := admissionPolicy{slots: 3, userSlots: 2}
	a := store.Runnable{ID: "a", User: "alice"}
	b := store.Runnable{ID: "b", User: "alice"}
	c := store.Runnable{ID: "c", User: "alice"}
	reads := 0
	read := func(limit int, full []string) ([]store.Runnable, error) {
		reads++
		if limit != 3 || len(full) != 0 {
			t.Fatal(limit, full)
		}
		return []store.Runnable{a, b, c}, nil
	}
	if _, err := p.candidates([]store.Runnable{a, b, c}, read); err != nil || reads != 0 {
		t.Fatal(reads, err)
	}
	queued, err := p.candidates([]store.Runnable{a}, read)
	if err != nil || reads != 1 {
		t.Fatal(reads, err)
	}
	if got := p.selectJobs(queued, nil); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatal(got)
	}
	if got := p.selectJobs([]store.Runnable{a, a, b}, nil); len(got) != 2 || got[1] != b {
		t.Fatal(got)
	}
	// The worker for a finished during the read. Its ID is eligible again.
	if got := p.selectJobs([]store.Runnable{a, b, c}, []store.Runnable{b}); len(got) != 1 || got[0] != a {
		t.Fatal(got)
	}
}
