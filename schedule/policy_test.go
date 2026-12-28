package schedule

import (
	"testing"

	"github.com/ollupi/ollupi/store"
)

func TestAdmissionPolicyUsesOneSnapshot(t *testing.T) {
	p := admissionPolicy{slots: 3, userSlots: 1}
	running := []store.Runnable{{ID: "a", User: "alice"}}
	var q readyQueue
	for _, user := range []string{"alice", "bob", "carol", "dave", "erin"} {
		q.add(store.Runnable{ID: user, User: user})
	}
	candidates := p.candidates(&q, running)
	if len(candidates) != 3 || candidates[0].User != "bob" || candidates[2].User != "dave" {
		t.Fatal(candidates)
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

// Changing the candidate window changes fairness. Keep the current window, including when the window contains only jobs for the same user.
func TestPolicyKeepsCandidateWindowAndQueueOrder(t *testing.T) {
	p := admissionPolicy{slots: 3, userSlots: 2}
	a := store.Runnable{ID: "a", User: "alice"}
	b := store.Runnable{ID: "b", User: "alice"}
	c := store.Runnable{ID: "c", User: "alice"}
	var q readyQueue
	for _, job := range []store.Runnable{a, b, c} {
		q.add(job)
	}
	if jobs := p.candidates(&q, []store.Runnable{a, b, c}); len(jobs) != 0 {
		t.Fatal(jobs)
	}
	queued := p.candidates(&q, []store.Runnable{a})
	if len(queued) != 3 {
		t.Fatal(queued)
	}
	if got := p.selectJobs(queued, nil); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatal(got)
	}
	if got := p.selectJobs([]store.Runnable{a, a, b}, nil); len(got) != 2 || got[1] != b {
		t.Fatal(got)
	}
	// Once a finishes, its ID is eligible again.
	if got := p.selectJobs([]store.Runnable{a, b, c}, []store.Runnable{b}); len(got) != 1 || got[0] != a {
		t.Fatal(got)
	}
}

func TestReadyQueueDeduplicatesAndPrioritizesRoots(t *testing.T) {
	p := admissionPolicy{slots: 2, userSlots: 2}
	var q readyQueue
	q.add(store.Runnable{ID: "child", Child: true})
	q.add(store.Runnable{ID: "a", Turn: "old"})
	q.add(store.Runnable{ID: "b"})
	q.add(store.Runnable{ID: "a", Turn: "current"})
	if jobs := p.candidates(&q, nil); len(jobs) != 2 || jobs[0].Turn != "current" || jobs[1].ID != "b" {
		t.Fatal(jobs)
	}
	q.remove("a")
	if jobs := p.candidates(&q, nil); len(jobs) != 2 || jobs[0].ID != "b" || jobs[1].ID != "child" {
		t.Fatal(jobs)
	}
}

func TestSingleToolSlotAlternatesQueuesAndHonorsUserLimit(t *testing.T) {
	p := admissionPolicy{slots: 1, userSlots: 1}
	bg := []store.Runnable{{ID: "bg", User: "alice"}}
	var fg readyQueue
	fg.add(store.Runnable{ID: "fg", User: "bob"})
	for _, want := range []string{"fg", "bg", "fg", "bg"} {
		if selected := p.selectTools(bg, &fg, nil); len(selected) != 1 || selected[0].ID != want {
			t.Fatalf("want %s, got %v", want, selected)
		}
	}
	p.slots = 2
	if selected := p.selectTools(bg, &fg, []store.Runnable{{ID: "running", User: "bob"}}); len(selected) != 1 || selected[0].ID != "bg" {
		t.Fatal(selected)
	}
}

func TestToolQueueSkipsFullUsersWithoutReordering(t *testing.T) {
	p := admissionPolicy{slots: 3, userSlots: 1}
	var fg readyQueue
	for _, id := range []string{"a", "b", "c", "d"} {
		fg.add(store.Runnable{ID: id, User: "busy"})
	}
	fg.add(store.Runnable{ID: "e", User: "free"})
	fg.add(store.Runnable{ID: "f", User: "free"})
	got := p.selectTools([]store.Runnable{{ID: "bg", User: "other"}}, &fg, []store.Runnable{{ID: "running", User: "busy"}})
	if len(got) != 2 || got[0].ID != "bg" || got[1].ID != "e" {
		t.Fatal(got)
	}
}

func TestOwnerPressureLooksPastCandidatePrefix(t *testing.T) {
	s := New(nil, Threads(nil), 2, 2, 0)
	s.ownerLimit = 4
	// Three owners waiting for I/O have released all execution slots.
	for _, id := range []string{"a1", "a2", "a3"} {
		s.runs[id] = &worker{job: store.Runnable{ID: id, User: "a"}}
		s.ownedByUser["a"]++
	}
	for _, id := range []string{"a4", "a5", "a6", "b1", "b2"} {
		s.ready.add(store.Runnable{ID: id, User: id[:1]})
	}
	if got := s.newOwners(); len(got) != 1 || got[0].ID != "b1" {
		t.Fatalf("the next owner should be the first peer: %v", got)
	}
	s.ready.remove("b1")
	s.ready.remove("b2")
	if got := s.newOwners(); len(got) != 1 || got[0].ID != "a4" {
		t.Fatalf("single user could not borrow the last place: %v", got)
	}
}

func TestOwnerSharePreservesPriorityAndLimits(t *testing.T) {
	s := New(nil, Threads(nil), 4, 2, 0)
	s.ownerLimit = 4
	for _, id := range []string{"a1", "a2", "a3", "b1", "b2", "c1"} {
		s.ready.add(store.Runnable{ID: id, User: id[:1], Child: id == "c1"})
	}
	// With three users, each gets one first-pass offer. Unused capacity
	// goes to roots in FIFO order, still respecting UserSlots.
	got := s.newOwners()
	if len(got) != 4 || got[0].ID != "a1" || got[1].ID != "b1" || got[2].ID != "a2" || got[3].ID != "b2" {
		t.Fatalf("unexpected owners: %v", got)
	}
	s.ready.remove("b2")
	got = s.newOwners()
	if len(got) != 4 || got[3].ID != "c1" {
		t.Fatalf("child could not use spare capacity: %v", got)
	}
}
