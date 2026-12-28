package schedule

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/run"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

func TestMixedOverflowAdmitsPeersWithoutReordering(t *testing.T) {
	s := New(nil, Agents(&run.Runner{}, nil, nil), 2, 2, time.Minute)
	s.readyLimit = 8
	for _, id := range []string{"a1", "b1", "a2", "b2", "a3", "b3", "a4", "b4", "a5", "b5", "c1", "c2", "d1"} {
		s.offer(store.Runnable{ID: id, User: id[:1]})
	}
	if !s.spilled["a"] || !s.spilled["b"] || s.spilled["c"] || len(s.ready.index) != 8 {
		t.Fatalf("spills=%v queue=%v", s.spilled, s.ready.index)
	}
	for _, id := range []string{"a1", "a2", "b1", "b2", "c1", "c2", "d1"} {
		if s.ready.index[id] == nil {
			t.Fatalf("missing %s", id)
		}
	}
	s.ready.remove("c1")
	s.offer(store.Runnable{ID: "a6", User: "a"})
	if s.ready.index["a6"] != nil {
		t.Fatal("a6 jumped a5")
	}
	s.offer(store.Runnable{ID: "c3", User: "c"})
	if s.ready.index["c3"] == nil {
		t.Fatal("blocked peer despite available room")
	}
}

func TestMixedOverflowRestoresHiddenPeers(t *testing.T) {
	st := open(t)
	for i := range 8 {
		for _, u := range []string{"a", "b"} {
			queueUserCalls(t, st, u, fmt.Sprintf("%s%d", u, i))
		}
	}
	queueUserCalls(t, st, "c", "c1")
	s := New(st, Agents(&run.Runner{}, nil, nil), 2, 2, time.Minute)
	s.readyLimit = 6
	if err := s.restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !s.more || len(s.ready.index) != 6 || s.ready.index["c1"] == nil {
		t.Fatalf("snapshot missed peer: %v", s.ready.index)
	}
	for _, id := range []string{"a0", "b0", "a1", "b1"} {
		if s.ready.index[id] == nil {
			t.Fatalf("evicted protected root %s", id)
		}
	}
}

func TestSharedLimiterRotatesAndSkipsCancellation(t *testing.T) {
	st := open(t)
	p := &poolProbe{model: make(chan string, 8)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	slots := llm.NewCallSlots(1)
	_, release, err := slots.TryReserve(t.Context(), nil)
	if err != nil || release == nil {
		t.Fatal(err)
	}
	work := Agents(r, func(string, llm.Model) (*ModelRequest, error) {
		return &ModelRequest{Client: probeClient{p}, Slots: slots}, nil
	}, &ToolPool{})
	s := New(st, work, 4, 4, time.Minute)
	stop := start(t, s)
	defer stop()
	wait := func(n int) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for s.Stats().WaitingModel != n {
			if time.Now().After(deadline) {
				t.Fatalf("want %d queued: %+v", n, s.Stats())
			}
			time.Sleep(time.Millisecond)
		}
	}
	for i, id := range []string{"a1", "a2", "a3", "a4", "b1", "b2", "c1"} {
		queueUserCalls(t, st, id[:1], id)
		wait(i + 1)
	}
	for i, id := range []string{"a2", "c1"} {
		if err := end(st, id, conversation.Interrupted, "cancel"); err != nil {
			t.Fatal(err)
		}
		wait(6 - i)
	}
	release()
	for _, want := range []string{"a1", "b1", "a3", "b2", "a4"} {
		if got := receive(t, p.model); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
	wait(0)
}

func TestToolSharesCountActiveCallsAndLendIdleSlots(t *testing.T) {
	p := admissionPolicy{slots: 6, userSlots: 4}
	var q readyQueue
	for _, id := range []string{"a1", "a2", "a3", "a4", "a5", "b1", "b2"} {
		q.add(store.Runnable{ID: id, User: id[:1]})
	}
	var got []string
	for _, j := range p.selectTools(nil, &q, []store.Runnable{{ID: "a0", User: "a"}}) {
		got = append(got, j.ID)
	}
	if !slices.Equal(got, []string{"b1", "a1", "b2", "a2", "a3"}) {
		t.Fatal(got)
	}
	if got := p.selectTools([]store.Runnable{{ID: "c1", User: "c"}}, &q, []store.Runnable{{ID: "a0", User: "a"}, {ID: "b0", User: "b"}}); len(got) != 4 || got[0].ID != "c1" {
		t.Fatal(got)
	}
}

func TestToolPeerCanUseFirstReleasedSlot(t *testing.T) {
	st := open(t)
	p, pool, _ := runPool(t, st, 2, 2)
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		queueUserCalls(t, st, "a", id, agent.ReadFileTool)
	}
	a, b := receive(t, p.calls), receive(t, p.calls)
	waitPending(t, pool, 2)
	queueUserCalls(t, st, "b", "b1", agent.ReadFileTool)
	waitPending(t, pool, 3)
	close(a.release)
	peer := receive(t, p.calls)
	if peer.Thread != "b1" {
		t.Fatalf("waiting behind heavy user: %s", peer.Thread)
	}
	close(b.release)
	close(peer.release)
	for range 2 {
		close(receive(t, p.calls).release)
	}
	for range 5 {
		receive(t, p.model)
	}
}

func TestToolSharesRotateWithOneSlot(t *testing.T) {
	p := admissionPolicy{slots: 1, userSlots: 1}
	var q readyQueue
	for _, id := range []string{"a1", "a2", "a3", "b1", "b2", "c1"} {
		q.add(store.Runnable{ID: id, User: id[:1]})
	}
	for _, id := range []string{"a1", "b1", "c1", "a2", "b2", "a3"} {
		got := p.selectTools(nil, &q, nil)
		if len(got) != 1 || got[0].ID != id {
			t.Fatalf("want %s, got %v", id, got)
		}
		q.remove(id)
	}
}

func TestToolGraceExpiresAndDoesNotLimitOneUser(t *testing.T) {
	p := admissionPolicy{slots: 4, userSlots: 4}
	var q readyQueue
	for i := range 4 {
		q.add(store.Runnable{ID: fmt.Sprint(i), User: "a"})
	}
	now := time.Now()
	p.history.observe("a", now.Add(-4*time.Second), now)
	if got := p.selectTools(nil, &q, nil); len(got) != 4 {
		t.Fatal(got)
	}
	p.history.observe("b", now.Add(-time.Millisecond), now)
	if got := p.selectTools(nil, &q, nil); len(got) != 3 {
		t.Fatalf("expected one temporarily free slot, got %v", got)
	}
	q.add(store.Runnable{ID: "peer", User: "b"})
	if got := p.selectTools(nil, &q, nil); len(got) != 4 || got[0].ID != "peer" {
		t.Fatal(got)
	}
	q.remove("peer")
	if got := p.history.remaining(4, nil, now.Add(toolGrace)); got != 4 {
		t.Fatal(got)
	}
	if got := p.selectTools(nil, &q, nil); len(got) != 4 {
		t.Fatal(got)
	}
}

func TestMixedOverflowBoundsSpillTracking(t *testing.T) {
	s := New(nil, Agents(&run.Runner{}, nil, nil), 2, 2, time.Minute)
	s.readyLimit = 4
	for i := range 20 {
		id := fmt.Sprint(i)
		s.offer(store.Runnable{ID: id, User: id})
	}
	if !s.sealed || len(s.spilled) > s.readyLimit || len(s.ready.index) != s.readyLimit {
		t.Fatal(s.spilled, s.ready.index)
	}
	s.ready.remove("0")
	s.offer(store.Runnable{ID: "late", User: "19"})
	if s.ready.index["late"] != nil {
		t.Fatal("late job jumped over older work on disk")
	}
}

// No feed change or completion is needed to lend the last slot back.
func TestToolGraceWakesIdleSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		work := Tools(func(context.Context, string) error { return nil }, &ToolPool{})
		s := New(nil, work, 4, 4, time.Minute)
		for _, id := range []string{"a1", "a2", "a3"} {
			s.active[id] = store.Runnable{ID: id, User: "a"}
		}
		s.ready.add(store.Runnable{ID: "a4", User: "a"})
		now := time.Now()
		s.policy.history.observe("a", now.Add(-4*time.Second), now)
		s.policy.history.observe("b", now.Add(-time.Millisecond), now)
		s.admitTools(t.Context())
		if s.alarm == nil || len(s.active) != 3 {
			t.Fatal("missing grace timer")
		}
		<-s.alarm
		if time.Since(now) != toolGrace {
			t.Fatal(time.Since(now))
		}
		s.admitTools(t.Context())
		s.done.Wait()
		if len(s.active) != 4 || len(s.ready.index) != 0 {
			t.Fatal("idle slot not lent back")
		}
	})
}
