package schedule

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/run"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

type Work struct {
	runner     *run.Runner
	resolve    ResolveModel
	foreground *ToolPool
	pool       *ToolPool

	Noun  string
	Queue func(r store.Reader, limit int, full []string) ([]store.Runnable, error)
	Run   func(ctx context.Context, id string) error
	// Fail ends the job a worker ran; turn names the exact turn, so a turn
	// that became active meanwhile is left alone.
	Fail func(tx store.Tx, id, turn, reason string) error
	// BeforeEnd is told about a job the scheduler is about to fail outside
	// the runner, such as a turn that reached its time limit. It is an
	// observation: it must not fail the end.
	BeforeEnd func(ctx context.Context, id, expected string, status conversation.End)
	tasks     bool
}

func Threads(runThread func(ctx context.Context, thread string) error) Work {
	return Work{
		Noun:  "turn",
		Queue: threadQueue,
		Run:   runThread,
		Fail:  failTurn,
	}
}

func failTurn(tx store.Tx, thread, turn, reason string) error {
	return run.EndTurn(tx, thread, turn, conversation.Failed, reason)
}

func Tasks(runTask func(ctx context.Context, task string) error) Work {
	return Work{
		Noun:  "task",
		Queue: taskQueue,
		Run:   runTask,
		Fail:  failTask,
		tasks: true,
	}
}

func failTask(tx store.Tx, task, _, reason string) error {
	return run.ReportTask(tx, task, tool.Result{Error: reason})
}

const (
	inboxSize = 1024
	// A refill reads at most this many unowned jobs into the ready queue.
	defaultReadyLimit = 1024
	// Owners can be executing, waiting for I/O or ready to resume.
	defaultOwnerLimit = 1280
)

// Committed changes and worker handoffs share the same FIFO. SQLite
// delivers a commit before the worker that made it can report completion.
type event struct {
	change *notice
	owner  *worker
	model  *ModelRequest

	tools    bool
	resume   bool
	toolDone string
}

type Scheduler struct {
	st                         store.Store
	work                       Work
	policy                     admissionPolicy
	limit                      time.Duration
	readyLimit, ownerLimit     int
	readyCount, ownerCount     atomic.Int64
	activeCount, waitingResume atomic.Int64
	waitingModel, runningModel atomic.Int64
	snapshotReads              atomic.Uint64
	backlog                    atomic.Bool

	inbox    chan event
	wake     chan struct{}
	failed   chan error
	overflow atomic.Bool
	done     sync.WaitGroup

	// Below this line the Run loop is the only reader and writer.
	watermark      int64
	more           bool            // SQLite has work beyond the current ready window
	spilled        map[string]bool // users with older roots outside the ready queue
	sealed         bool            // the snapshot could not enumerate all spill users
	ready, resumes readyQueue
	runs           map[string]*worker
	ownedByUser    map[string]int
	active         map[string]store.Runnable
	alarm          <-chan time.Time
	models         map[*llm.CallSlots]*modelQueue
	toolStart      map[string]time.Time
	pending        readyQueue
	calls          map[string]invocation
}

type worker struct {
	job       store.Runnable
	ctx       context.Context
	cancel    context.CancelFunc
	execution *run.Execution

	// The scheduler owns the durable successor and the queued reservation.
	next    store.Runnable
	model   *ModelRequest
	waiter  *list.Element // in this user's FIFO until dispatch or cancellation
	inTools bool
	failure error
}

func New(st store.Store, work Work, slots, userSlots int, limit time.Duration) *Scheduler {
	s := &Scheduler{st: st, work: work, policy: admissionPolicy{slots: slots, userSlots: userSlots}, limit: limit,
		readyLimit: max(defaultReadyLimit, slots),
		ownerLimit: max(defaultOwnerLimit, slots),
		inbox:      make(chan event, inboxSize), wake: make(chan struct{}, 1), failed: make(chan error, 1),
		ownedByUser: make(map[string]int),
		runs:        make(map[string]*worker), active: make(map[string]store.Runnable), models: make(map[*llm.CallSlots]*modelQueue)}
	if work.pool != nil {
		s.toolStart = make(map[string]time.Time)
		s.calls = make(map[string]invocation)
		work.pool.requests = make(chan *submission, inboxSize)
		work.pool.signal = s.signal
	}
	return s
}

// Stats samples queue counters independently. Owned includes jobs waiting on
// model and tool calls. Backlog indicates more ready work in SQLite.
type Stats struct {
	Ready, ReadyLimit          int
	Owned, OwnerLimit          int
	Active, WaitingResume      int
	WaitingModel, RunningModel int
	WaitingTool, RunningTool   int
	Backlog                    bool
	SnapshotReads              uint64
}

// Stats is safe to sample concurrently without stopping the scheduler.
func (s *Scheduler) Stats() Stats {
	stats := Stats{
		Ready: int(s.readyCount.Load()), ReadyLimit: s.readyLimit,
		Owned: int(s.ownerCount.Load()), OwnerLimit: s.ownerLimit,
		Active: int(s.activeCount.Load()), WaitingResume: int(s.waitingResume.Load()),
		WaitingModel: int(s.waitingModel.Load()), RunningModel: int(s.runningModel.Load()),
		Backlog: s.backlog.Load(), SnapshotReads: s.snapshotReads.Load(),
	}
	if s.work.tasks {
		// Both kinds of calls compete for these execution slots.
		stats.WaitingTool, stats.RunningTool = stats.Ready, stats.Active
		if s.work.pool != nil {
			stats.WaitingTool += int(s.work.pool.waiting.Load())
		}
	}
	return stats
}

func (s *Scheduler) recordDepths() {
	s.readyCount.Store(int64(len(s.ready.index)))
	s.ownerCount.Store(int64(len(s.runs)))
	s.activeCount.Store(int64(len(s.active)))
	s.waitingResume.Store(int64(len(s.resumes.index)))
	s.backlog.Store(s.more)
}

func (s *Scheduler) Run(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	sub := s.st.Feed().SubscribeAll(s.hear)
	defer func() {
		sub.Close()
		cancel()
		s.done.Wait()
		clear(s.runs)
		clear(s.ownedByUser)
		clear(s.active)
		clear(s.models)
		s.waitingModel.Store(0)
		clear(s.calls)
		clear(s.toolStart)
		s.policy.history = toolHistory{}
		s.pending = readyQueue{}
		if pool := s.work.pool; pool != nil {
			pool.waiting.Store(0)
			for len(pool.requests) > 0 {
				<-pool.requests
			}
		}
		s.ready, s.resumes = readyQueue{}, readyQueue{}
		s.more, s.spilled, s.sealed = false, nil, false
		s.recordDepths()
		s.alarm = nil
		for len(s.inbox) > 0 {
			<-s.inbox
		}
	}()
	var tools <-chan *submission
	if s.work.pool != nil {
		tools = s.work.pool.requests
	}
	s.overflow.Store(true)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.overflow.Swap(false) || s.needsRefill() {
			if err := s.restore(ctx); err != nil {
				return fmt.Errorf("schedule: restore %ss: %w", s.work.Noun, err)
			}
		}
		// Drain a bounded batch before dispatch, including state changes that
		// raced with the snapshot. Never let a busy feed starve workers.
		for range len(s.inbox) {
			s.receive(ctx, <-s.inbox)
		}
		for range len(tools) {
			s.enqueue(<-tools)
		}
		if s.overflow.Load() || s.needsRefill() {
			continue
		}
		s.admit(ctx)
		s.recordDepths()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-s.failed:
			return err
		case e := <-s.inbox:
			s.receive(ctx, e)
		case req := <-tools:
			s.enqueue(req)
		case <-s.alarm:
			if s.work.pool != nil {
				s.alarm = nil // retry lending idle tool slots
			} else {
				s.alarm = s.nextDeadline()
				s.dispatchModels(ctx)
			}
		case <-s.wake:
			if s.work.pool != nil {
				s.pruneTools()
			} else {
				s.dispatchModels(ctx)
			}
		}
	}
}

func (s *Scheduler) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Workers may wait for channel space, but never hold a scheduler lock.
// Shutdown releases senders even when the receiver has already stopped.
func (s *Scheduler) post(ctx context.Context, e event) bool {
	select {
	case s.inbox <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *Scheduler) receive(ctx context.Context, e event) {
	if e.change != nil {
		s.change(*e.change)
		return
	}
	if e.toolDone != "" {
		s.releaseTool(e.toolDone)
		return
	}
	w := e.owner
	if s.runs[w.job.ID] != w {
		return
	}
	if s.work.pool != nil {
		s.releaseTool(w.job.ID)
	} else {
		delete(s.active, w.job.ID)
	}
	w.inTools = e.tools
	switch {
	case e.model != nil:
		w.model = e.model
		s.queueModel(ctx, w)
	case e.tools:
		// Cancellation may have raced with the handoff.
		if w.ctx.Err() != nil {
			s.work.foreground.signal()
		}
	case e.resume:
		s.resumes.add(w.job)
	default:
		delete(s.runs, w.job.ID)
		if s.ownedByUser[w.job.User] <= 1 {
			delete(s.ownedByUser, w.job.User)
		} else {
			s.ownedByUser[w.job.User]--
		}
		if w.next.ID != "" {
			s.offer(w.next)
		}
	}
}

func (s *Scheduler) stop(w *worker) {
	w.cancel()
	if w.model != nil {
		s.cancelModel(w)
	}
	if w.inTools {
		s.work.foreground.signal()
	}
}

func (s *Scheduler) nextDeadline() <-chan time.Time {
	var next time.Time
	for _, w := range s.runs {
		if w.ctx.Err() != nil {
			s.stop(w)
			continue
		}
		if d, ok := w.ctx.Deadline(); ok && (next.IsZero() || d.Before(next)) {
			next = d
		}
	}
	if next.IsZero() {
		return nil
	}
	return time.After(time.Until(next))
}

func (s *Scheduler) running() []store.Runnable {
	jobs := make([]store.Runnable, 0, len(s.active))
	for _, job := range s.active {
		jobs = append(jobs, job)
	}
	return jobs
}

func (s *Scheduler) admit(ctx context.Context) {
	if s.work.pool != nil {
		s.admitTools(ctx)
		return
	}
	if len(s.active) >= s.policy.slots {
		return
	}
	if len(s.resumes.index) > 0 {
		running := s.running()
		for _, job := range s.policy.selectJobs(s.policy.candidates(&s.resumes, running), running) {
			s.resumes.remove(job.ID)
			s.advance(ctx, s.runs[job.ID])
		}
	}
	// Existing owners must be able to resume even when the window is full.
	if len(s.ready.index) == 0 || len(s.active) >= s.policy.slots || len(s.runs) >= s.ownerLimit {
		return
	}
	for _, job := range s.newOwners() {
		s.start(ctx, job)
	}
}

var errLimit = errors.New("the time limit")

func (s *Scheduler) start(ctx context.Context, job store.Runnable) {
	s.ready.remove(job.ID)
	wctx, cancel := context.WithTimeoutCause(ctx, s.limit, errLimit)
	w := &worker{job: job, next: job, ctx: wctx, cancel: cancel}
	if s.work.runner != nil {
		w.execution = s.work.runner.Execution(job.ID, job.Turn)
		if s.alarm == nil {
			deadline, _ := wctx.Deadline()
			s.alarm = time.After(time.Until(deadline))
		}
	}
	s.runs[job.ID] = w
	s.ownedByUser[job.User]++
	s.advance(ctx, w)
}

func (s *Scheduler) advance(ctx context.Context, w *worker) {
	s.active[w.job.ID] = w.job
	s.done.Go(func() {
		if w.failure != nil || w.ctx.Err() != nil {
			s.finish(ctx, w, w.failure)
			return
		}
		if w.execution == nil {
			s.finish(ctx, w, s.work.Run(w.ctx, w.job.ID))
			return
		}
		req, err := w.execution.Advance(w.ctx)
		if err != nil || req == nil {
			s.finish(ctx, w, err)
			return
		}
		if req.Model != nil {
			reserve, err := s.work.resolve(w.job.User, *req.Model)
			if err != nil {
				s.finish(ctx, w, err)
				return
			}
			s.post(ctx, event{owner: w, model: reserve})
			return
		}
		s.submit(ctx, w, req.Tools)
	})
}

// Finalization, including lifecycle I/O, always stays on an execution slot.
func (s *Scheduler) finish(ctx context.Context, w *worker, err error) {
	job := w.job
	timedOut := context.Cause(w.ctx) == errLimit
	if ctx.Err() == nil && (timedOut || err != nil && w.ctx.Err() == nil) {
		var reason string
		if timedOut {
			reason = fmt.Sprintf("the %s reached its time limit of %s", s.work.Noun, s.limit)
		} else {
			reason = err.Error()
		}
		if s.work.BeforeEnd != nil {
			s.work.BeforeEnd(ctx, job.ID, job.Turn, conversation.Failed)
		}
		if err := s.st.Update(ctx, func(tx store.Tx) error {
			if w.execution != nil {
				if timedOut {
					return w.execution.Timeout(tx, reason)
				}
				if stale, e := w.execution.Superseded(tx); e != nil || stale {
					return e
				}
			}
			return s.work.Fail(tx, job.ID, job.Turn, reason)
		}); err != nil {
			select {
			case s.failed <- fmt.Errorf("schedule: end the failed %s %s: %w", s.work.Noun, job.ID, err):
			default:
			}
		}
	}
	w.cancel()
	s.post(ctx, event{owner: w})
}
