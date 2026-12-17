package schedule

import (
	"github.com/0xfakeSpike/ollupi/store"
	"testing"
)

func TestAdmissionPolicyUsesOneSnapshot(t *testing.T) {
	p := admissionPolicy{slots: 3, userSlots: 1}
	running := map[string]*worker{"a": {}}
	counts := map[string]int{"alice": 1}
	limit, full := p.candidates(len(running), counts)
	if limit != 3 || len(full) != 1 || full[0] != "alice" {
		t.Fatal(limit, full)
	}
	jobs := p.selectJobs([]store.Runnable{
		{ID: "a", User: "alice"}, {ID: "a2", User: "alice"},
		{ID: "b", User: "bob"}, {ID: "b2", User: "bob"},
		{ID: "c", User: "carol"}, {ID: "d", User: "david"},
	}, running, counts)
	if len(jobs) != 2 || jobs[0].ID != "b" || jobs[1].ID != "c" || len(counts) != 1 || len(running) != 1 {
		t.Fatal(jobs, counts, running)
	}
}
