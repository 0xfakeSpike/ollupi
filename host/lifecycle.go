package host

import (
	"context"
	"log/slog"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/run"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/workspace/history"
)

// turnLifecycle is the deployment's use of the runtime's lifecycle: it keeps
// the workspace history a later turn, a person, or a replay can return to.
// The runtime itself only knows that a turn started and ended.
type turnLifecycle struct {
	rec *history.Recorder
}

func (l turnLifecycle) TurnStarted(ctx context.Context, th store.Thread, ws account.Workspace, turn string) error {
	return l.rec.Take(ctx, th, ws, turn, store.SnapshotStart)
}

func (l turnLifecycle) TurnEnded(ctx context.Context, th store.Thread, ws account.Workspace, turn string, _ conversation.End) error {
	return l.rec.TakeEnd(ctx, th, ws, turn)
}

// turnEnd observes turns that end outside the runner: an interrupt from the
// app and a time limit from the scheduler. It resolves the workspace the turn
// actually ran in before telling the lifecycle, so the history is the same as
// a normal finish.
type turnEnd struct {
	st        store.Store
	lifecycle run.Lifecycle
	prepare   func(context.Context, store.Thread, account.Workspace) (account.Workspace, error)
}

func (e *turnEnd) BeforeEnd(ctx context.Context, thread, expected string, status conversation.End) {
	if e == nil || e.st == nil || e.lifecycle == nil {
		return
	}
	// An interrupt or a time limit must not wait long for a best-effort
	// snapshot; the next turn's start still captures the state if this one
	// cannot finish in time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var (
		th     store.Thread
		ws     account.Workspace
		turnID string
	)
	active := false
	err := e.st.Read(ctx, func(r store.Reader) error {
		var err error
		if th, err = r.Thread(thread); err != nil {
			return err
		}
		v, err := r.WorkingView(thread)
		if err != nil {
			return err
		}
		turn, ok := v.Active()
		if !ok || (expected != "" && turn.ID != expected) {
			return nil
		}
		turnID = turn.ID
		if ws, err = r.Workspace(th.User, th.Workspace); err != nil {
			return err
		}
		active = true
		return nil
	})
	if err != nil {
		slog.Warn("host: the turn end", "thread", thread, "error", err)
		return
	}
	if !active {
		return
	}
	if e.prepare != nil && ws.RepositoryProject() {
		prepared, err := e.prepare(ctx, th, ws)
		if err != nil {
			slog.Warn("host: the workspace of the ending turn", "thread", thread, "error", err)
			return
		}
		ws = prepared
	}
	if err := e.lifecycle.TurnEnded(ctx, th, ws, turnID, status); err != nil {
		slog.Warn("host: the turn end history", "thread", thread, "turn", turnID, "error", err)
	}
}
