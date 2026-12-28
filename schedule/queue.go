package schedule

import (
	"container/list"
	"context"
	"errors"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/store"
)

// Only the scheduler loop touches the queue. Store snapshots arrive in
// runnable order and the feed delivers subsequent commits in sequence.
type readyQueue struct {
	roots, children list.List
	index           map[string]*list.Element
}

func (q *readyQueue) remove(id string) {
	if e := q.index[id]; e != nil {
		if e.Value.(store.Runnable).Child {
			q.children.Remove(e)
		} else {
			q.roots.Remove(e)
		}
		delete(q.index, id)
	}
}

func (q *readyQueue) add(job store.Runnable) {
	if e := q.index[job.ID]; e != nil {
		if e.Value.(store.Runnable).Child == job.Child {
			e.Value = job
			return
		}
		q.remove(job.ID)
	}
	if q.index == nil {
		q.index = make(map[string]*list.Element)
	}
	queue := &q.roots
	if job.Child {
		queue = &q.children
	}
	q.index[job.ID] = queue.PushBack(job)
}

// A notice contains only scheduling facts. Never retain the feed's views,
// attachments or complete log entries while a consumer is busy.
type notice struct {
	seq               int64
	job               store.Runnable
	runnable, deleted bool
}

// Feed delivery is synchronous with write acknowledgments. Never wait for
// room here. A dropped notice forces a new consistent snapshot instead.
func (s *Scheduler) notify(n notice) {
	select {
	case s.inbox <- event{change: &n}:
	default:
		s.overflow.Store(true)
		s.signal()
	}
}

func (s *Scheduler) hear(e store.Event) {
	if s.work.runner != nil && e.Owned != nil && e.Owned.Catalog != nil {
		s.signal()
	}
	c := e.Change
	if c == nil {
		return
	}
	n := notice{seq: e.Seq, job: store.Runnable{Thread: e.Thread, User: e.User}, deleted: c.Deleted}
	if s.work.tasks {
		if c.Deleted {
			s.notify(n)
			return
		}
		for _, entry := range c.Entries {
			switch b := entry.Body.(type) {
			case conversation.TaskLaunched:
				n.job.ID = b.Task
				n.runnable = true
			case conversation.TaskReported:
				n.job.ID = b.Task
				n.runnable = false
			default:
				continue
			}
			s.notify(n)
		}
		return
	}
	// A metadata-only change (including a parent roll-up) doesn't carry
	// the active turn. Only log appends change the runnable decision.
	if !c.Deleted && (c.Header == nil || len(c.Entries) == 0) {
		return
	}
	n.job.ID, n.job.Turn = e.Thread, c.Active
	if !c.Deleted {
		n.job.Child = c.Header.Parent != ""
		n.runnable = c.Header.Runnable
	}
	s.notify(n)
}

func (s *Scheduler) change(n notice) {
	if n.seq <= s.watermark {
		return
	}
	job := n.job
	if n.deleted && s.work.tasks {
		for id, e := range s.ready.index {
			if e.Value.(store.Runnable).Thread == job.Thread {
				s.ready.remove(id)
			}
		}
		for _, w := range s.runs {
			if w.job.Thread == job.Thread {
				w.next = store.Runnable{}
				s.stop(w)
			}
		}
		return
	}
	if w := s.runs[job.ID]; w != nil {
		// Keep the latest committed decision until the old owner has exited.
		// In particular, a newly queued turn cannot overlap one being stopped.
		w.next = store.Runnable{}
		if n.runnable {
			w.next = job
		}
		if n.deleted || job.Turn != w.job.Turn || s.work.tasks && !n.runnable {
			s.stop(w)
		}
		return
	}
	if n.runnable {
		s.offer(job)
	} else {
		s.ready.remove(job.ID)
	}
}

// Preserve FIFO for a user whose older roots are still on disk, without
// closing the window to every other user. Protect the older half of the
// queue so new arrivals cannot continually displace work about to run.
func (s *Scheduler) offer(job store.Runnable) {
	full := len(s.ready.index) >= s.readyLimit
	if s.ready.index[job.ID] == nil && (s.more || full) {
		s.more = true
		switch {
		case job.Child:
			return
		case s.ready.children.Len() > 0:
			if full {
				s.ready.remove(s.ready.children.Back().Value.(store.Runnable).ID)
			}
		case s.work.runner == nil || s.sealed || s.spilled[job.User]:
			return
		case full && !s.makeRoom(job.User):
			s.spill(job.User)
			return
		}
	}
	s.ready.add(job)
}

// Keep bookkeeping bounded even if every incoming job has its own user.
func (s *Scheduler) spill(user string) {
	if len(s.spilled) >= s.readyLimit {
		s.sealed = true
		return
	}
	if s.spilled == nil {
		s.spilled = make(map[string]bool)
	}
	s.spilled[user] = true
}

func (s *Scheduler) makeRoom(user string) bool {
	counts := s.ready.rootCounts()
	// Only replace a newer root if it reduces the imbalance. Removing
	// the newest for its user leaves the rest in submission order.
	var victim store.Runnable
	most := counts[user] + 1
	for e, i := s.ready.roots.Back(), 0; e != nil && i < s.readyLimit/2; e, i = e.Prev(), i+1 {
		job := e.Value.(store.Runnable)
		if counts[job.User] > most {
			victim, most = job, counts[job.User]
		}
	}
	if victim.ID == "" {
		return false
	}
	s.spill(victim.User)
	s.ready.remove(victim.ID)
	return true
}

func (q *readyQueue) rootCounts() map[string]int {
	counts := make(map[string]int)
	for e := q.roots.Front(); e != nil; e = e.Next() {
		counts[e.Value.(store.Runnable).User]++
	}
	return counts
}

// Amortize snapshot reads across at least half a window of admissions.
// No feed event is required from a job waiting on disk.
func (s *Scheduler) needsRefill() bool {
	return s.more && len(s.ready.index) <= s.readyLimit/2 && len(s.runs) < s.ownerLimit
}

// Subscribe first, then read the sequence and queue in one transaction.
// Ignore notifications already covered by that snapshot, including those
// which were in flight when a full inbox requested recovery.
func (s *Scheduler) restore(ctx context.Context) error {
	s.ready = readyQueue{}
	s.more, s.spilled, s.sealed = false, nil, false
	for _, w := range s.runs {
		w.next = store.Runnable{}
	}
	return s.st.Read(ctx, func(rd store.Reader) error {
		seq, err := rd.Seq()
		if err != nil {
			return err
		}
		s.watermark = seq
		s.snapshotReads.Add(1)
		// Currently owned jobs can still be runnable in SQLite. Allow for
		// all of them plus one lookahead row to detect a durable backlog.
		limit := s.readyLimit + len(s.runs) + 1
		var truncated bool
		load := func(except []string) error {
			jobs, err := s.work.Queue(rd, limit, except)
			if err != nil {
				return err
			}
			truncated = len(jobs) == limit && !jobs[len(jobs)-1].Child
			for _, job := range jobs {
				if w := s.runs[job.ID]; w != nil {
					w.next = job
				} else {
					s.offer(job)
				}
			}
			return nil
		}
		if err := load(nil); err != nil {
			return err
		}
		// A truncated root prefix can hide other users on restart. Look past
		// the backlogged users in one more bounded query in this snapshot.
		// If that too truncates, unseen roots may belong to any user.
		if truncated && s.work.runner != nil {
			for u, n := range s.ready.rootCounts() {
				if n > 1 {
					s.spill(u)
				}
			}
			if len(s.spilled) != 0 && !s.sealed {
				except := make([]string, 0, len(s.spilled))
				for u := range s.spilled {
					except = append(except, u)
				}
				if err := load(except); err != nil {
					return err
				}
			}
			s.sealed = s.sealed || truncated
		}
		for _, w := range s.runs {
			// Absence from a bounded snapshot does not imply cancellation.
			if w.next.ID == "" && s.work.tasks && s.more {
				if _, err := rd.Task(w.job.ID); err == nil {
					w.next = w.job
				} else if !errors.Is(err, store.ErrNotFound) {
					return err
				}
			}
			if w.next.ID == "" && !s.work.tasks {
				// A suspended turn is not runnable but may still be settling.
				turn, found, err := rd.LookupTurn(w.job.ID, w.job.Turn)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				if found && turn.Ended == nil {
					continue
				}
			}
			if w.next.ID == "" || w.next.Turn != w.job.Turn {
				s.stop(w)
			}
		}
		return nil
	})
}
