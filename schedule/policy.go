package schedule

import (
	"maps"

	"github.com/0xfakeSpike/ollupi/store"
)

// Choose the indexed order before SQLite limits the candidate set.
func threadQueue(r store.Reader, limit int, full []string) ([]store.Runnable, error) {
	return r.RunnableBy(limit, full, store.RootsFirst)
}

// admissionPolicy owns the candidate window, capacity and per-user limits.
// Scheduler owns the worker lifecycle and synchronization.
type admissionPolicy struct{ slots, userSlots int }

func (p admissionPolicy) candidates(running int, counts map[string]int) (int, []string) {
	if running >= p.slots {
		return 0, nil
	}
	var full []string
	for user, n := range counts {
		if n >= p.userSlots {
			full = append(full, user)
		}
	}
	// Running entries may still appear in the queue.
	return p.slots, full
}

func (p admissionPolicy) selectJobs(queued []store.Runnable, running map[string]*worker, counts map[string]int) []store.Runnable {
	if len(queued) == 0 {
		return nil
	}
	used := maps.Clone(counts)
	selected := make(map[string]bool)
	var jobs []store.Runnable
	for _, job := range queued {
		if len(jobs)+len(running) >= p.slots {
			break
		}
		if _, busy := running[job.ID]; busy || selected[job.ID] || used[job.User] >= p.userSlots {
			continue
		}
		jobs = append(jobs, job)
		selected[job.ID] = true
		used[job.User]++
	}
	return jobs
}
