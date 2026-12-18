package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/ask"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/products"
	"github.com/0xfakeSpike/ollupi/run"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

const (
	maxQueued      = 20
	maxAnswerRunes = 4000
	messagePercent = 25
)

type Input struct {
	RequestID   string
	Text        string
	Attachments []AttachmentInput
	Connection  string
	// Device is the user's device the message is sent from, whose tools the
	// turn's calls go to first.
	Device string
	// From is the id of the conversation that sends the message on the user's behalf; empty when the user writes it.
	From string
}

func (a *App) Send(ctx context.Context, user, id string, in Input) (turn conversation.Turn, inProgress bool, err error) {
	// A retry can arrive after its uploads have already been consumed.
	turnID, err := submissionID(id, in.RequestID)
	if err != nil {
		return turn, false, err
	}
	atts, attachErr := a.attach(ctx, user, id, in.Attachments)
	return a.sendAttached(ctx, user, id, in, turnID, atts, attachErr)
}

func (a *App) sendAttached(ctx context.Context, user, id string, in Input, turnID string, atts []conversation.Attachment, attachErr error) (turn conversation.Turn, inProgress bool, err error) {
	var duplicate bool
	err = a.st.Update(ctx, func(tx store.Tx) error {
		th, err := thread(tx, user, id)
		if err != nil {
			return err
		}
		if turnID != "" {
			turn, duplicate, err = tx.LookupTurn(id, turnID)
			if err != nil {
				return err
			}
			if duplicate {
				v, e := tx.WorkingView(id)
				if e != nil {
					return e
				}
				active, _ := v.Active()
				inProgress = active.ID == turnID
				return nil
			}
		}
		if attachErr != nil {
			return attachErr
		}
		from, err := sender(tx, user, in.From)
		if err != nil {
			return err
		}
		turn, inProgress, err = a.queue(tx, th, conversation.UserMessage{Text: in.Text, Attachments: atts, From: from}, in.Connection, in.Device, "", submissionIDs{turn: turnID})
		return err
	})
	if err != nil || duplicate {
		a.detach(ctx, atts)
	}
	return turn, inProgress, err
}

func (a *App) Scheduled(tx store.Tx, id, prompt, job string) error {
	th, err := tx.Thread(id)
	if err != nil {
		return err
	}
	_, _, err = a.queue(tx, th, conversation.UserMessage{Text: prompt}, "", "", job, submissionIDs{})
	return err
}

func sender(r store.Reader, user, id string) (*conversation.Sender, error) {
	if id == "" {
		return nil, nil
	}
	th, err := thread(r, user, id)
	if err != nil {
		return nil, fmt.Errorf("the conversation sending the message: %w", err)
	}
	return &conversation.Sender{Thread: th.ID, Title: th.Title}, nil
}

// InheritedConnection is the model a send without a choice will use.
// Empty means the user's default.
func InheritedConnection(th store.Thread, v conversation.View) string {
	if th.NextConnection != "" || len(v.Turns) == 0 {
		return th.NextConnection
	}
	return v.Turns[len(v.Turns)-1].Model.Connection
}

// SetConversationModel changes a project conversation without starting a turn
// or modifying the model snapshots of running or queued turns.
func (a *App) SetConversationModel(ctx context.Context, user, id, connection string) error {
	if connection == "" {
		return fmt.Errorf("%w: choose a model connection", ErrInvalidMessage)
	}
	_, err := a.changeThread(ctx, user, id, func(tx store.Tx, th *store.Thread) error {
		if th.Archived != nil {
			return ErrThreadArchived
		}
		w, err := a.usableWorkspace(tx, *th)
		if err != nil {
			return err
		}
		if products.ForWorkspace(w.Kind).Managed() || th.Parent != "" {
			return fmt.Errorf("%w: choose a top-level project conversation", ErrInvalidMessage)
		}
		model, err := a.pickModel(tx, user, connection)
		if err != nil {
			return err
		}
		if _, err := a.fits(tx, id, model, "", nil); err != nil {
			return err
		}
		th.NextConnection = model.Connection
		return nil
	})
	return err
}

type submissionIDs struct {
	turn, item string
}

func (a *App) queue(tx store.Tx, th store.Thread, msg conversation.UserMessage, connection, device, job string, ids submissionIDs) (conversation.Turn, bool, error) {
	text, err := message(msg.Text, len(msg.Attachments))
	if err != nil {
		return conversation.Turn{}, false, err
	}
	if th.Archived != nil {
		return conversation.Turn{}, false, ErrThreadArchived
	}
	w, err := a.usableWorkspace(tx, th)
	if err != nil {
		return conversation.Turn{}, false, err
	}
	v, err := tx.WorkingView(th.ID)
	if err != nil {
		return conversation.Turn{}, false, err
	}
	if len(v.Queued()) >= maxQueued {
		return conversation.Turn{}, false, ErrQueueFull
	}
	if connection == "" {
		connection = InheritedConnection(th, v)
	}
	product := products.ForWorkspace(w.Kind)
	if product.Connection != nil {
		connection, err = product.Connection(a.catalog.Providers())
		if err != nil {
			return conversation.Turn{}, false, err
		}
	}
	model, err := a.pickModel(tx, th.User, connection)
	if err != nil {
		return conversation.Turn{}, false, err
	}
	limits, err := a.fits(tx, th.ID, model, text, msg.Attachments)
	if err != nil {
		return conversation.Turn{}, false, err
	}
	role := th.Role
	if role == "" {
		role = string(product.Role)
	}
	if role == "" {
		role = string(agent.MainRole(limits.Input()))
	}
	id := ids.turn
	if id == "" {
		id = uuid.NewString()
	}
	if ids.item == "" {
		ids.item = uuid.NewString()
	}
	// After this commit the new turn itself supplies the inherited model.
	if th.NextConnection != "" {
		th.NextConnection = ""
		if err := tx.UpdateThread(th); err != nil {
			return conversation.Turn{}, false, err
		}
	}
	msg.Text = text
	err = tx.Advance(th.ID,
		conversation.Entry{Turn: id, Body: conversation.TurnQueued{Model: model, Role: role, CronJob: job, Device: device}},
		conversation.Entry{Turn: id, Item: ids.item, Body: msg})
	if err != nil {
		return conversation.Turn{}, false, err
	}
	v, err = tx.WorkingView(th.ID)
	if err != nil {
		return conversation.Turn{}, false, err
	}
	turn, _ := v.TurnOf(id)
	active, _ := v.Active()
	return turn, active.ID == id, nil
}

func submissionID(thread, key string) (string, error) {
	if key == "" {
		return "", nil
	}
	if len(key) > 128 {
		return "", ErrInvalidMessage
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(thread+"\x00"+key)).String(), nil
}

// Steer accepts input on the expected active turn. If normal completion
// won the race, it returns the new turn actually queued for this message.
func (a *App) Steer(ctx context.Context, user, id, expected string, in Input) (conversation.Turn, error) {
	itemID, err := submissionID(id, in.RequestID)
	if err != nil {
		return conversation.Turn{}, err
	}
	atts, attachErr := a.attach(ctx, user, id, in.Attachments)
	var turn conversation.Turn
	var duplicate bool
	err = a.st.Update(ctx, func(tx store.Tx) error {
		th, err := thread(tx, user, id)
		if err != nil {
			return err
		}
		if itemID == "" {
			itemID = uuid.NewString()
		}
		// Both outcomes keep the same item identity. Binding the follow-up to
		// the expected turn also rejects reuse of a request key on another turn.
		followup := uuid.NewSHA1(uuid.NameSpaceOID, []byte("steer\x00"+expected+"\x00"+itemID)).String()
		prior, err := tx.ItemTurn(id, itemID)
		if err != nil {
			return err
		}
		if prior != "" {
			if prior != expected && prior != followup {
				return ErrInvalidMessage
			}
			turn, duplicate, err = tx.LookupTurn(id, prior)
			if err != nil {
				return err
			}
			if !duplicate {
				return ErrInvalidMessage
			}
			return nil
		}
		if attachErr != nil {
			return attachErr
		}
		from, err := sender(tx, user, in.From)
		if err != nil {
			return err
		}
		v, err := tx.WorkingView(th.ID)
		if err != nil {
			return err
		}
		turn, err = activeTurn(v, expected)
		if err != nil {
			// Preserve FIFO and never steer a different active turn.
			target, known, lookupErr := tx.LookupTurn(id, expected)
			if lookupErr != nil {
				return lookupErr
			}
			if !known || target.Ended == nil {
				return err
			}
			if target.Ended.Status != conversation.Completed {
				return fmt.Errorf("%w: cannot resume a %s turn", ErrInvalidMessage, target.Ended.Status)
			}
			msg := conversation.UserMessage{Text: in.Text, Attachments: atts, From: from}
			turn, _, err = a.queue(tx, th, msg, in.Connection, in.Device, "", submissionIDs{turn: followup, item: itemID})
			return err
		}
		text, err := message(in.Text, len(atts))
		if err != nil {
			return err
		}
		if _, err := a.fits(tx, th.ID, turn.Model, text, atts); err != nil {
			return err
		}
		var entries []conversation.Entry
		for _, it := range v.Requests() {
			body := conversation.Body(conversation.Answered{Skipped: true})
			if it.Approval != nil {
				body = conversation.Decided{Decision: conversation.Decline, By: user}
			}
			entries = append(entries, conversation.Entry{Turn: turn.ID, Item: it.ID, Body: body})
		}
		// A description has no side effects. A dispatched call may already
		// have acted, so keep waiting for its actual result.
		for _, it := range v.ClientRequests() {
			if it.Client.Stage == conversation.ClientDescribe {
				entries = append(entries, conversation.Entry{Turn: turn.ID, Item: it.ID,
					Body: conversation.ToolResult{Declined: true, Error: run.SupersededTool}})
			}
		}
		entries = append(entries, conversation.Entry{Turn: turn.ID, Item: itemID, Body: conversation.UserMessage{Text: text, Attachments: atts, From: from}})
		return tx.Advance(th.ID, entries...)
	})
	if err != nil || duplicate {
		a.detach(ctx, atts)
	}
	return turn, err
}

func (a *App) Interrupt(ctx context.Context, user, id, expected string) error {
	if a.beforeEnd != nil {
		// Validate before observing: a request for another user's conversation
		// must not take a snapshot of it.
		if err := a.st.Read(ctx, func(r store.Reader) error {
			v, err := workingView(r, user, id)
			if err != nil {
				return err
			}
			_, err = activeTurn(v, expected)
			return err
		}); err != nil {
			return err
		}
		a.beforeEnd(ctx, id, expected, conversation.Interrupted)
	}
	return a.st.Update(ctx, func(tx store.Tx) error {
		v, err := workingView(tx, user, id)
		if err != nil {
			return err
		}
		if _, err := activeTurn(v, expected); err != nil {
			return err
		}
		return run.EndTurn(tx, id, expected, conversation.Interrupted, "interrupted by the user")
	})
}

func activeTurn(v conversation.View, expected string) (conversation.Turn, error) {
	turn, ok := v.Active()
	if !ok {
		return conversation.Turn{}, ErrNoActiveTurn
	}
	if turn.ID != expected {
		return conversation.Turn{}, fmt.Errorf("%w (named %s, in progress %s)", ErrTurnMismatch, expected, turn.ID)
	}
	return turn, nil
}

func message(text string, attachments int) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" && attachments == 0 {
		return "", fmt.Errorf("%w: empty message", ErrInvalidMessage)
	}
	return text, nil
}

func (a *App) fits(r store.Reader, thread string, model llm.Model, text string, atts []conversation.Attachment) (llm.Limits, error) {
	_, m, ok := account.Find(a.catalog.Providers(), model.Connection)
	if !ok {
		return llm.Limits{}, fmt.Errorf("%w: model %q is no longer served; select another model", ErrInvalidMessage, model.Connection)
	}
	limits := m.Limits.WithDefaults()
	if tokens, budget := llm.EstimateTokens(text), max(256, limits.Input()*messagePercent/100); tokens > budget {
		return llm.Limits{}, fmt.Errorf("%w: the message takes about %d tokens, and model %s takes at most %d in one message; send long text as a file attachment",
			ErrInvalidMessage, tokens, model.Name, budget)
	}
	if model.Images {
		return limits, nil
	}
	if slices.ContainsFunc(atts, isImage) {
		return llm.Limits{}, fmt.Errorf("%w: model %s does not accept images; pick a model that does", ErrInvalidMessage, model.Name)
	}
	has, err := r.HasUserImages(thread)
	if err != nil {
		return llm.Limits{}, err
	}
	if has {
		return llm.Limits{}, fmt.Errorf("%w: this conversation shows the model images, and model %s does not accept them; pick a model that does", ErrInvalidMessage, model.Name)
	}
	return limits, nil
}

func isImage(att conversation.Attachment) bool { return att.Kind == imageKind }

func (a *App) usableWorkspace(tx store.Tx, th store.Thread) (account.Workspace, error) {
	w, err := tx.Workspace(th.User, th.Workspace)
	if err != nil {
		return account.Workspace{}, err
	}
	if err := w.Usable(); err != nil {
		return account.Workspace{}, err
	}
	return w, nil
}

type Request struct {
	Thread store.Thread
	Item   conversation.Item
}

func (a *App) Requests(ctx context.Context, user, id string) ([]Request, error) {
	var out []Request
	err := a.st.Read(ctx, func(r store.Reader) error {
		var threads []store.Thread
		if id == "" {
			ids, err := r.Waiting(user)
			if err != nil {
				return err
			}
			for _, w := range ids {
				th, err := r.Thread(w)
				if err != nil {
					return err
				}
				threads = append(threads, th)
			}
		} else {
			th, err := thread(r, user, id)
			if err != nil {
				return err
			}
			children, err := r.Children(id)
			if err != nil {
				return err
			}
			threads = append([]store.Thread{th}, children...)
		}
		for _, t := range threads {
			v, err := r.WorkingView(t.ID)
			if err != nil {
				return err
			}
			for _, it := range v.Requests() {
				out = append(out, Request{Thread: t, Item: it})
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return askedAt(out[i].Item).Before(askedAt(out[j].Item)) })
	return out, err
}

func askedAt(it conversation.Item) time.Time {
	if it.Approval != nil {
		return it.Approval.AskedAt
	}
	return it.Input.AskedAt
}

func (a *App) Decide(ctx context.Context, user, id, approval string, decision conversation.Decision) error {
	box, err := a.toolbox(ctx, user)
	if err != nil {
		return err
	}
	return a.st.Update(ctx, func(tx store.Tx) error {
		v, err := workingView(tx, user, id)
		if err != nil {
			return err
		}
		requests := v.Requests()
		asked := func(it conversation.Item) bool { return it.Approval != nil && it.Approval.Approval == approval }
		i := slices.IndexFunc(requests, asked)
		if i < 0 {
			return ErrNoSuchRequest
		}
		it := requests[i]
		if available := it.Approval.Decisions(); !slices.Contains(available, decision) {
			return fmt.Errorf("%w: %q is not one of %q", ErrInvalidDecision, decision, available)
		}
		if err := tx.Advance(id, conversation.Entry{Turn: it.Turn, Item: it.ID, Body: conversation.Decided{Decision: decision, By: user}}); err != nil {
			return err
		}
		if decision != conversation.AcceptAlways {
			return nil
		}
		return a.allowAlways(tx, box, id, it.Approval.ApprovalAsked)
	})
}

func (a *App) Answer(ctx context.Context, user, id, item string, answers ask.Answers) error {
	return a.st.Update(ctx, func(tx store.Tx) error {
		v, err := workingView(tx, user, id)
		if err != nil {
			return err
		}
		requests := v.Requests()
		asked := func(it conversation.Item) bool { return it.ID == item && it.Input != nil }
		i := slices.IndexFunc(requests, asked)
		if i < 0 {
			return ErrNoSuchRequest
		}
		it := requests[i]
		answered := conversation.Answered{Skipped: true}
		if answers != nil {
			req, err := ask.Decode(it.Input.Request)
			if err != nil {
				return err
			}
			if err := req.Check(answers, maxAnswerRunes); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidAnswer, err)
			}
			output, _ := json.Marshal(answers)
			answered = conversation.Answered{Output: output}
		}
		return tx.Advance(id, conversation.Entry{Turn: it.Turn, Item: it.ID, Body: answered})
	})
}
