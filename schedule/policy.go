package schedule

import (
	"container/list"
	"iter"
	"slices"

	"github.com/0xfakeSpike/ollupi/store"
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

// Interleave the two queues without changing order within either. Rotate
// the first choice so a single slot makes progress for both kinds of work.
func (p *admissionPolicy) selectTools(background []store.Runnable, foreground *readyQueue, running []store.Runnable) []store.Runnable {
	// Foreground calls are always roots. Stop walking as soon as the
	// available slots are filled, even for a large backlog.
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
	jobs := p.selectFrom(queue, running)
	if len(jobs) > 0 && len(foreground.index) > 0 && len(background) > 0 {
		p.backgroundFirst = !p.backgroundFirst
	}
	return jobs
}
