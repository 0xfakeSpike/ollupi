package schedule

import (
	"cmp"
	"container/list"
	"iter"
	"slices"
	"time"

	"github.com/ollupi/ollupi/store"
)

// Choose the indexed order before the store limits the candidate set.
// Threads prioritize roots, then runnable time. Tasks use creation order.
func threadQueue(r store.Reader, limit int, full []string) ([]store.Runnable, error) {
	return r.RunnableBy(limit, full, store.RootsFirst)
}

func taskQueue(r store.Reader, limit int, full []string) ([]store.Runnable, error) {
	return r.Tasks(limit, full)
}

// admissionPolicy selects work from the queues owned by the scheduler.
type admissionPolicy struct {
	slots, userSlots int
	backgroundFirst  bool
	history          toolHistory
}

func userCounts(running []store.Runnable) map[string]int {
	counts := make(map[string]int)
	for _, job := range running {
		counts[job.User]++
	}
	return counts
}

// Keep the existing per-user filter and bounded candidate window. An
// owned job has already been removed, even when it is waiting for I/O.
func (p admissionPolicy) candidates(q *readyQueue, running []store.Runnable) []store.Runnable {
	if len(running) >= p.slots || len(q.index) == 0 {
		return nil
	}
	counts := userCounts(running)
	jobs := make([]store.Runnable, 0, min(p.slots, len(q.index)))
	for _, queue := range []*list.List{&q.roots, &q.children} {
		for e := queue.Front(); e != nil && len(jobs) < p.slots; e = e.Next() {
			job := e.Value.(store.Runnable)
			if counts[job.User] < p.userSlots {
				jobs = append(jobs, job)
			}
		}
	}
	return jobs
}

func (p admissionPolicy) selectJobs(queued, running []store.Runnable) []store.Runnable {
	return p.selectFrom(slices.Values(queued), running)
}

func (p admissionPolicy) selectFrom(queued iter.Seq[store.Runnable], running []store.Runnable) []store.Runnable {
	used := userCounts(running)
	busy := make(map[string]bool)
	for _, job := range running {
		busy[job.ID] = true
	}
	var jobs []store.Runnable
	for job := range queued {
		if len(jobs)+len(running) >= p.slots {
			break
		}
		if busy[job.ID] || used[job.User] >= p.userSlots {
			continue
		}
		jobs = append(jobs, job)
		busy[job.ID] = true
		used[job.User]++
	}
	return jobs
}

// A short call often returns after a model step. Immediately lending its
// slot to a multi-second backlog can make every such step wait a full
// long call. Remember only backlogged users and allow a bounded gap.
const toolGrace = 500 * time.Millisecond

type toolHistory struct {
	served   map[string]uint64
	sequence uint64
	long     map[string]bool
	until    time.Time
}

func (h *toolHistory) observe(user string, started, now time.Time) {
	elapsed := now.Sub(started)
	if elapsed >= 2*toolGrace {
		if h.long == nil {
			h.long = make(map[string]bool)
		}
		h.long[user] = true
		return
	}
	delete(h.long, user)
	if elapsed < toolGrace && len(h.long) != 0 {
		h.until = now.Add(toolGrace)
	}
}

// Only users with long calls share this ceiling. Leave at most a quarter
// free for returning peers, never reducing a one-slot pool to zero.
func (h *toolHistory) remaining(slots int, running []store.Runnable, now time.Time) int {
	if !now.Before(h.until) {
		h.until = time.Time{}
		return slots
	}
	left := slots - slots/4
	for _, job := range running {
		if h.long[job.User] {
			left--
		}
	}
	return left
}

// Interleave the two queues without changing order within either. Rotate
// the first choice so a single slot makes progress for both kinds of work.
func (p *admissionPolicy) selectTools(background []store.Runnable, foreground *readyQueue, running []store.Runnable) []store.Runnable {
	// Foreground calls are always roots.
	queue := func(yield func(store.Runnable) bool) {
		e := foreground.roots.Front()
		for i := 0; i < len(background) || e != nil; i++ {
			if p.backgroundFirst && i < len(background) && !yield(background[i]) {
				return
			}
			if e != nil {
				if !yield(e.Value.(store.Runnable)) {
					return
				}
				e = e.Next()
			}
			if !p.backgroundFirst && i < len(background) && !yield(background[i]) {
				return
			}
		}
	}
	// Rank each user's next call by the slots they would already hold.
	// For ties prefer the least recently served user, then the
	// interleaved order. This also rotates users with a single slot.
	counts := userCounts(running)
	var ranks [][]store.Runnable
	for job := range queue {
		n := counts[job.User]
		if n >= p.userSlots || n >= p.slots {
			continue
		}
		for len(ranks) <= n {
			ranks = append(ranks, nil)
		}
		ranks[n] = append(ranks[n], job)
		counts[job.User]++
	}
	for user := range p.history.served {
		if counts[user] == 0 {
			delete(p.history.served, user)
		}
	}
	for user := range p.history.long {
		if counts[user] == 0 {
			delete(p.history.long, user)
		}
	}
	left := p.history.remaining(p.slots, running, time.Now())
	jobs := p.selectFrom(func(yield func(store.Runnable) bool) {
		for _, rank := range ranks {
			slices.SortStableFunc(rank, func(a, b store.Runnable) int {
				return cmp.Compare(p.history.served[a.User], p.history.served[b.User])
			})
			for _, job := range rank {
				if p.history.long[job.User] {
					if left <= 0 {
						continue
					}
					left--
				}
				if !yield(job) {
					return
				}
			}
		}
	}, running)
	for _, job := range jobs {
		if p.history.served == nil {
			p.history.served = make(map[string]uint64)
		}
		p.history.sequence++
		p.history.served[job.User] = p.history.sequence
	}
	if len(jobs) > 0 && len(foreground.index) > 0 && len(background) > 0 {
		p.backgroundFirst = !p.backgroundFirst
	}
	return jobs
}

// newOwners gives each user a first pass at an equal share of ownership
// when the next batch can fill the window. Waiting for a model or tool
// counts against this share even after the execution slot is released.
func (s *Scheduler) newOwners() []store.Runnable {
	p := s.policy
	running := s.running()
	room := s.ownerLimit - len(s.runs)
	if s.work.tasks || room >= len(s.ready.index) || room > p.slots {
		return p.selectJobs(p.candidates(&s.ready, running), running)
	}

	// One user's backlog can fill the whole candidate prefix. Count the
	// users across the bounded ready window, including new arrivals.
	offered := make(map[string]int)
	users := len(s.ownedByUser)
	for _, e := range s.ready.index {
		u := e.Value.(store.Runnable).User
		if _, ok := offered[u]; !ok && s.ownedByUser[u] == 0 {
			offered[u] = 0
			users++
		}
	}
	share := max(1, s.ownerLimit/users)
	p.slots = min(p.slots, len(running)+room)
	return p.selectFrom(func(yield func(store.Runnable) bool) {
		for _, queue := range []*list.List{&s.ready.roots, &s.ready.children} {
			// Lend unused shares in FIFO order within the same priority.
			// selectFrom skips jobs already picked on the first pass.
			for _, borrow := range []bool{false, true} {
				for e := queue.Front(); e != nil; e = e.Next() {
					job := e.Value.(store.Runnable)
					if !borrow && s.ownedByUser[job.User]+offered[job.User] >= share {
						continue
					}
					if !yield(job) {
						return
					}
					if !borrow {
						offered[job.User]++
					}
				}
			}
		}
	}, running)
}
