package schedule

import "github.com/0xfakeSpike/ollupi/store"

// Choose the indexed order before the store limits the candidate set.
// Threads prioritize roots, then runnable time. Tasks use creation order.
func threadQueue(r store.Reader, limit int, full []string) ([]store.Runnable, error) {
	return r.RunnableBy(limit, full, store.RootsFirst)
}

func taskQueue(r store.Reader, limit int, full []string) ([]store.Runnable, error) {
	return r.Tasks(limit, full)
}

// admissionPolicy reads snapshots of jobs, independent of worker lifetimes.
// The snapshot can change while the scheduler is reading the queue.
type admissionPolicy struct{ slots, userSlots int }

func userCounts(running []store.Runnable) map[string]int {
	counts := make(map[string]int)
	for _, job := range running {
		counts[job.User]++
	}
	return counts
}

// candidates owns the number and size of queue reads, so changing the
// fairness algorithm does not require changing the worker loop.
func (p admissionPolicy) candidates(running []store.Runnable, read func(limit int, full []string) ([]store.Runnable, error)) ([]store.Runnable, error) {
	if len(running) >= p.slots {
		return nil, nil
	}
	var full []string
	for user, n := range userCounts(running) {
		if n >= p.userSlots {
			full = append(full, user)
		}
	}
	// Running entries may still appear in the queue.
	return read(p.slots, full)
}

func (p admissionPolicy) selectJobs(queued, running []store.Runnable) []store.Runnable {
	if len(queued) == 0 {
		return nil
	}
	used := userCounts(running)
	busy := make(map[string]bool)
	for _, job := range running {
		busy[job.ID] = true
	}
	var jobs []store.Runnable
	for _, job := range queued {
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
