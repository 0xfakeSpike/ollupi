package extract

import (
	"context"
	"errors"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/pkg/redact"
	"github.com/0xfakeSpike/ollupi/store"
)

const reviewInterval = 24 * time.Hour

// RequestReview coalesces requests and persists the wakeup across restarts.
func (x *Extractor) RequestReview(ctx context.Context, user string) error {
	if _, ok := x.memory(user); !ok {
		return errors.New("choose a learning model before reviewing memories")
	}
	err := x.st.Update(ctx, func(tx store.Tx) error {
		s, err := tx.Settings(user)
		if err != nil {
			return err
		}
		if !s.Memory || !s.Learn {
			return errors.New("enable memory and learning before reviewing memories")
		}
		state, err := tx.MemoryState(user)
		if err != nil || state.PendingReviews() > 0 {
			return err
		}
		state.ReviewRequested = true
		return tx.SetMemoryState(user, state)
	})
	if err == nil {
		x.markDirty(user)
	}
	return err
}

// Schedule only after learning has caught up. Persist the whole plan before
// the first model call so foreground interruptions cannot lose a manual pass.
func (x *Extractor) scheduleReview(ctx context.Context, user string, now time.Time) (time.Time, error) {
	if _, ok := x.memory(user); !ok {
		return time.Time{}, nil
	}
	var notes []memory.Memory
	var snapshot memory.State
	err := x.st.Read(ctx, func(r store.Reader) (err error) {
		if snapshot, err = r.MemoryState(user); err != nil {
			return err
		}
		notes, err = r.Memories(user)
		return err
	})
	if err != nil || len(notes) == 0 && !snapshot.ReviewRequested {
		return time.Time{}, err
	}
	since := snapshot.ReviewSince
	if snapshot.ReviewRequested {
		since = time.Time{}
	}
	jobs := memory.ReviewJobs(notes, since)
	next := now.Add(reviewInterval)
	err = x.st.Update(ctx, func(tx store.Tx) error {
		s, err := tx.Settings(user)
		if err != nil || !s.Memory || !s.Learn {
			return err
		}
		state, err := tx.MemoryState(user)
		if err != nil {
			return err
		}
		if state.ReviewRequested != snapshot.ReviewRequested {
			next = now
			return nil
		}
		if len(jobs) > 0 || state.ReviewRequested {
			state.ReviewRetired = 0
		}
		state.ReviewSince = now
		state.ReviewRequested = false
		state.Jobs = append(state.Jobs, jobs...)
		if len(jobs) > 0 {
			next = now
		}
		return tx.SetMemoryState(user, state)
	})
	return next, err
}

func (x *Extractor) compare(ctx context.Context, user string, settings account.Settings, ids []string) (learned, error) {
	var all []memory.Memory
	err := x.st.Read(ctx, func(r store.Reader) (err error) { all, err = r.Memories(user); return err })
	if err != nil {
		return learned{}, err
	}
	payload, shown := memory.Comparison(all, ids)
	if len(shown) < 2 {
		return learned{}, nil
	}
	model, ok := x.memory(user)
	if !ok {
		return learned{}, failure{memory.ModelRequest, errors.New("learning model unavailable")}
	}
	client, err := x.client(user, model)
	if err != nil {
		return learned{}, failure{memory.ModelRequest, err}
	}
	limits, err := client.Limits(model.Name)
	if err != nil {
		return learned{}, failure{memory.ModelRequest, err}
	}
	if settings.Redaction {
		payload = redact.New(settings.RedactionKey).Mask(payload)
	}
	if llm.EstimateTokens(memory.CompareInstructions)+llm.EstimateTokens(payload)+32 > min(extractionTokens, limits.Input()) {
		return learned{}, failure{memory.BadEvidence, errors.New("memory comparison exceeds the model input budget")}
	}
	content, err := x.ask(ctx, client, model, memory.CompareInstructions, payload)
	if err != nil {
		return learned{}, err
	}
	changes, err := memory.RetireReplaced(content, shown, time.Now().UTC())
	if err != nil {
		return learned{}, failure{memory.InvalidResponse, err}
	}
	out := learned{places: []memory.Place{shown[0].Place}, changes: changes, read: map[string]time.Time{}, review: true}
	for _, m := range all {
		if m.Place == shown[0].Place {
			out.read[m.ID] = m.Updated
		}
	}
	return out, nil
}
