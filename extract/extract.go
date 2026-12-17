package extract

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/pkg/redact"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

const (
	extractionTokens    = 24000
	minExtractionTokens = 8192
	callTimeout         = 10 * time.Minute
	queuePage           = 256
)

type Extractor struct {
	st            store.Store
	excludedRoles []string
	// memory names the model that learns for a user; false for a user with
	// none of its own to learn with.
	memory func(user string) (llm.Model, bool)
	client func(user string, m llm.Model) (llm.Client, error)

	wake  chan struct{}
	mu    sync.Mutex
	dirty map[string]bool
}

// New builds an extractor: each user learns with the model memory names for
// it, and one it names none for learns nothing.
func New(st store.Store, memory func(user string) (llm.Model, bool), client func(user string, m llm.Model) (llm.Client, error), excludedRoles ...string) *Extractor {
	return &Extractor{st: st, excludedRoles: slices.Clone(excludedRoles), memory: memory, client: client, wake: make(chan struct{}, 1), dirty: map[string]bool{}}
}

func (x *Extractor) Run(ctx context.Context) error {
	sub := x.st.Feed().SubscribeAll(x.hear)
	defer sub.Close()
	var users []string
	if err := x.st.Read(ctx, func(r store.Reader) (err error) { users, err = r.Users(); return err }); err != nil {
		return err
	}
	x.markDirty(users...)
	retry := map[string]time.Time{}
	for {
		for _, u := range x.takeDirty() {
			delete(retry, u)
			due, err := x.readAll(ctx, u)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return err
			}
			if !due.IsZero() {
				retry[u] = due
			}
		}
		var timer <-chan time.Time
		if next, ok := earliest(retry); ok {
			timer = time.After(time.Until(next))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-x.wake:
		case <-timer:
			now := time.Now()
			for u, due := range retry {
				if !now.Before(due) {
					x.markDirty(u)
				}
			}
		}
	}
}

func (x *Extractor) hear(e store.Event) {
	if e.Owned != nil && e.Owned.Settings != nil {
		x.markDirty(e.User)
	}
	if e.Change == nil {
		return
	}
	for _, entry := range e.Change.Entries {
		if _, ended := entry.Body.(conversation.TurnEnded); ended {
			x.markDirty(e.User)
			return
		}
	}
}

func (x *Extractor) markDirty(users ...string) {
	x.mu.Lock()
	for _, u := range users {
		x.dirty[u] = true
	}
	x.mu.Unlock()
	select {
	case x.wake <- struct{}{}:
	default:
	}
}

func (x *Extractor) takeDirty() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	users := make([]string, 0, len(x.dirty))
	for u := range x.dirty {
		users = append(users, u)
	}
	clear(x.dirty)
	return users
}

func earliest(retry map[string]time.Time) (time.Time, bool) {
	var next time.Time
	for _, due := range retry {
		if next.IsZero() || due.Before(next) {
			next = due
		}
	}
	return next, !next.IsZero()
}

// ErrBusy is an interruption for interactive work, not a failed attempt.
var ErrBusy = errors.New("the model is serving a foreground request")

// Do one bounded piece per wake so another user, thread, or retry can run.
func (x *Extractor) readAll(ctx context.Context, user string) (time.Time, error) {
	var state memory.State
	var settings account.Settings
	var ended, audit []memory.Cursor
	var full bool
	err := x.st.Read(ctx, func(r store.Reader) (err error) {
		if state, err = r.MemoryState(user); err != nil {
			return err
		}
		if settings, err = r.Settings(user); err != nil {
			return err
		}
		if !state.Initialized && state.Cursor.Seq > 0 && settings.Memory && settings.Learn {
			if audit, err = r.ReviewTurns(user, state.Cursor); err != nil {
				return err
			}
		}
		full = len(state.Jobs) >= queuePage && settings.Memory && settings.Learn
		if !full {
			ended, err = r.EndedTurns(user, state.Cursor, queuePage)
		}
		return err
	})
	if err != nil {
		return time.Time{}, err
	}
	enabled := settings.Memory && settings.Learn
	changed := !state.Initialized || len(ended) > 0
	state.Initialized = true
	for _, turn := range ended {
		state.Cursor = turn
		state.Jobs = append(state.Jobs, memory.Job{Turn: turn})
	}
	for _, turn := range audit {
		state.Jobs = append(state.Jobs, memory.Job{Turn: turn, Audit: true})
	}
	if !enabled && (len(state.Jobs) > 0 || state.ReviewRequested) {
		if state.PendingReviews() > 0 {
			state.ReviewSince = time.Time{}
		}
		state.ReviewRequested = false
		changed = true
		state.Jobs = nil
	}
	var l learned
	if i := state.Next(time.Now()); i >= 0 {
		job := state.Jobs[i]
		if len(job.Review) > 0 {
			l, err = x.compare(ctx, user, settings, job.Review)
		} else {
			l, err = x.learn(ctx, user, settings, job)
		}
		if ctx.Err() != nil {
			return time.Time{}, ctx.Err()
		}
		if errors.Is(err, ErrBusy) {
			return time.Now().Add(2 * time.Second), nil
		}
		state.Jobs = slices.Delete(state.Jobs, i, i+1)
		changed = true
		now := time.Now().UTC()
		var f failure
		switch {
		case errors.As(err, &f):
			state.Fail(job, memory.Failure{Code: f.code, Error: f.Error()}, now)
		case err != nil:
			return time.Time{}, err
		default:
			state.LastSuccess = &now
			if l.through > 0 {
				state.Jobs = append(state.Jobs, memory.Job{Turn: job.Turn, Audit: job.Audit, AfterSeq: l.through})
			}
		}
	}
	ready := state.Next(time.Now()) >= 0
	if changed {
		if err := x.commit(ctx, user, l, state); err != nil {
			return time.Time{}, err
		}
	}
	if ready || len(ended) == queuePage || full && len(state.Jobs) < queuePage {
		return time.Now().Add(200 * time.Millisecond), nil
	}
	if enabled && (state.ReviewRequested || state.PendingReviews() == 0 && !time.Now().Before(state.ReviewSince.Add(reviewInterval))) {
		next, err := x.scheduleReview(ctx, user, time.Now().UTC())
		if err != nil || !next.IsZero() && (state.NextAttempt == nil || next.Before(*state.NextAttempt)) {
			return next, err
		}
	}
	if state.NextAttempt != nil {
		return *state.NextAttempt, nil
	}
	if enabled && time.Now().Before(state.ReviewSince.Add(reviewInterval)) {
		return state.ReviewSince.Add(reviewInterval), nil
	}
	return time.Time{}, nil
}

type failure struct {
	code memory.FailureCode
	err  error
}

func (f failure) Error() string { return f.err.Error() }
func (f failure) Unwrap() error { return f.err }

type learned struct {
	review  bool
	through int64
	places  []memory.Place
	changes []memory.Memory
	read    map[string]time.Time
}

func (x *Extractor) learn(ctx context.Context, user string, settings account.Settings, job memory.Job) (learned, error) {
	b, places, err := x.batch(ctx, user, job)
	if errors.Is(err, store.ErrNotFound) {
		return learned{}, nil
	}
	if err != nil {
		return learned{}, err
	}
	if len(b.Evidence) == 0 {
		return learned{}, nil
	}
	out := learned{places: places, read: map[string]time.Time{}}
	for _, m := range b.Existing {
		out.read[m.ID] = m.Updated
	}
	model, ok := x.memory(user)
	if !ok {
		// The profile names no model to learn with: it learns nothing.
		return out, nil
	}
	client, err := x.client(user, model)
	if err != nil {
		return learned{}, failure{memory.ModelRequest, fmt.Errorf("no model client for the user: %w", err)}
	}
	limits, err := client.Limits(model.Name)
	if err != nil {
		return learned{}, failure{memory.ModelRequest, fmt.Errorf("the extraction model's limits: %w", err)}
	}
	budget := min(extractionTokens, limits.Input())
	if budget < minExtractionTokens {
		return learned{}, failure{memory.ModelRequest, fmt.Errorf("the extraction model leaves %d tokens; it must leave at least %d so that one piece of evidence always fits", budget, minExtractionTokens)}
	}
	// Reserve space for candidates and related notes during review.
	part := memory.FirstSlice(b, budget*2/3)
	if len(part.Evidence) < len(b.Evidence) {
		out.through = part.Evidence[len(part.Evidence)-1].Seq
	}
	redactor := redact.New(settings.RedactionKey)
	analyze := func(system string) ([]memory.Operation, error) {
		payload, shown, err := memory.Prompt(part, budget)
		if err != nil {
			return nil, failure{memory.BadEvidence, err}
		}
		if part.Audit && len(shown) == 0 {
			return nil, nil
		}
		if settings.Redaction {
			payload = redactor.Mask(payload)
		}
		content, err := x.ask(ctx, client, model, system, payload)
		if err != nil {
			return nil, err
		}
		visible := part
		visible.Existing = shown
		ops, err := memory.Parse(content, visible, redactor.Restore)
		if err != nil {
			return nil, failure{memory.InvalidResponse, err}
		}
		return ops, nil
	}
	if !job.Audit {
		part.Existing = nil
		proposals, err := analyze(memory.Instructions)
		if err != nil {
			return learned{}, err
		}
		if len(proposals) == 0 {
			return out, nil
		}
		part.Candidates = proposals
	}
	part.Existing = b.Existing
	ops, err := analyze(memory.ReviewInstructions)
	if err != nil {
		return learned{}, err
	}
	// Validate IDs against the visible subset, then enforce topic uniqueness
	// and forgotten sources against the entire scope.
	out.changes = memory.Apply(part, ops, time.Now().UTC(), uuid.NewString)
	return out, nil
}

func (x *Extractor) batch(ctx context.Context, user string, job memory.Job) (b memory.Batch, places []memory.Place, err error) {
	turn := job.Turn
	err = x.st.Read(ctx, func(r store.Reader) error {
		th, err := r.Thread(turn.Thread)
		if err != nil {
			return err
		}
		if th.Parent != "" || th.User != user {
			return nil
		}
		v, err := r.LearningView(turn.Thread, turn.Turn, job.AfterSeq)
		if err != nil {
			return err
		}
		if t, ok := v.TurnOf(turn.Turn); !ok || t.CronJob != "" || slices.Contains(x.excludedRoles, t.Role) {
			return nil
		}
		places = []memory.Place{memory.GlobalPlace, memory.Local(th.Workspace)}
		existing, err := r.Memories(user, places...)
		if err != nil {
			return err
		}
		b = memory.Gather(user, turn.Thread, th.Workspace, v, turn.Turn, existing)
		b.EndedSeq = turn.Seq
		if job.Audit {
			b.Audit = true
			cited := map[memory.Source]bool{}
			for _, m := range existing {
				if m.UserEdited || m.Status != memory.Active {
					continue
				}
				for _, s := range m.Sources {
					cited[s] = true
				}
			}
			b.Evidence = slices.DeleteFunc(b.Evidence, func(e memory.Evidence) bool { return !cited[e.Source] })
		}
		return nil
	})
	return b, places, err
}

func (x *Extractor) ask(ctx context.Context, client llm.Client, model llm.Model, system, payload string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := client.Chat(ctx, llm.ChatRequest{
		Model:       model,
		Messages:    []llm.ChatMessage{{Role: llm.RoleSystem, Content: system}, {Role: llm.RoleUser, Content: payload}},
		ToolChoice:  llm.ToolChoiceNone,
		InputTokens: llm.EstimateTokens(system) + llm.EstimateTokens(payload),
	}, nil)
	if err != nil {
		return "", failure{memory.ModelRequest, fmt.Errorf("the extraction model request failed: %w", err)}
	}
	if len(resp.Message.ToolCalls) != 0 || (resp.FinishReason != "" && resp.FinishReason != "stop") {
		return "", failure{memory.InvalidResponse, errors.New("the extraction did not produce a complete text response")}
	}
	return resp.Message.Content, nil
}

func (x *Extractor) commit(ctx context.Context, user string, l learned, state memory.State) error {
	return x.st.Update(ctx, func(tx store.Tx) error {
		// A manual request may arrive while a model call is in flight.
		latest, err := tx.MemoryState(user)
		if err != nil {
			return err
		}
		if latest.ReviewRequested {
			state.ReviewRequested = true
		}
		if len(l.changes) > 0 {
			settings, err := tx.Settings(user)
			if err != nil {
				return err
			}
			if !settings.Memory || !settings.Learn {
				return tx.SetMemoryState(user, state)
			}
			now, err := tx.Memories(user, l.places...)
			if err != nil {
				return err
			}
			// A concurrent edit, move or deletion may invalidate even a new
			// topic derived from the old evidence. Discard the whole result.
			if len(now) != len(l.read) {
				return tx.SetMemoryState(user, state)
			}
			for _, m := range now {
				if !m.Updated.Equal(l.read[m.ID]) {
					return tx.SetMemoryState(user, state)
				}
			}
			if l.review {
				state.ReviewRetired += len(l.changes)
			}
			for _, m := range l.changes {
				if err := tx.PutMemory(m); err != nil {
					return err
				}
			}
		}
		return tx.SetMemoryState(user, state)
	})
}
