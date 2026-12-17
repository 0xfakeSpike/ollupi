package host

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
)

type pausedCall struct {
	messages []llm.ChatMessage
	answer   chan string
}
type pausedModel chan pausedCall

func (m pausedModel) Limits(string) (llm.Limits, error) { return window, nil }
func (m pausedModel) Chat(ctx context.Context, req llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	c := pausedCall{req.Messages, make(chan string, 1)}
	select {
	case m <- c:
	case <-ctx.Done():
		return llm.ChatResponse{}, ctx.Err()
	}
	select {
	case answer, ok := <-c.answer:
		if !ok {
			return llm.ChatResponse{Usage: llm.Usage{PromptTokens: 17}}, errors.New("stream interrupted")
		}
		return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: answer}, FinishReason: "stop"}, nil
	case <-ctx.Done():
		return llm.ChatResponse{}, ctx.Err()
	}
}

func (m pausedModel) next(t *testing.T, want string) pausedCall {
	t.Helper()
	select {
	case c := <-m:
		if !slices.ContainsFunc(c.messages, func(msg llm.ChatMessage) bool { return msg.Role == llm.RoleUser && strings.Contains(msg.Content, want) }) {
			t.Fatalf("expected a request containing %q, got %q", want, c.messages[len(c.messages)-1].Content)
		}
		return c
	case <-time.After(5 * time.Second):
		t.Fatalf("no model call for %q", want)
	}
	return pausedCall{}
}

func (m pausedModel) start(t *testing.T, home string, limit time.Duration) (*Host, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	h, err := New(ctx, Config{Home: home, Name: "Ollupi", Slots: 1, UserSlots: 1, RunLimit: limit,
		Dial:      func(account.ModelProvider, account.ProviderModel) (llm.Client, error) { return m, nil },
		Sandboxes: thisMachine(t), Sandbox: "local"})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.Run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return h, stop
}

func setupCalls(t *testing.T, h *Host) {
	t.Helper()
	p := provider("main", "slow", "fast")
	for i := range p.Models {
		p.Models[i].Calls = 1
	}
	if err := h.App.SetCatalog(t.Context(), []account.ModelProvider{p}); err != nil {
		t.Fatal(err)
	}
	if err := h.App.EnsureUser(t.Context(), "u"); err != nil {
		t.Fatal(err)
	}
}

type pendingTurn struct{ thread, id string }

func sendCall(t *testing.T, h *Host, model, text string) pendingTurn {
	t.Helper()
	th, err := h.App.StartThread(t.Context(), "u", "", "", text)
	if err != nil {
		t.Fatal(err)
	}
	turn, _, err := h.App.Send(t.Context(), "u", th.ID, app.Input{Text: text, Connection: "main/" + model})
	if err != nil {
		t.Fatal(err)
	}
	return pendingTurn{th.ID, turn.ID}
}

func (p pendingTurn) wait(t *testing.T, h *Host, status conversation.End) conversation.View {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		var v conversation.View
		if err := h.Store.Read(t.Context(), func(r store.Reader) (err error) { v, err = r.View(p.thread); return err }); err != nil {
			t.Fatal(err)
		}
		for _, turn := range v.Turns {
			if turn.ID == p.id && turn.Ended != nil {
				if turn.Ended.Status != status {
					t.Fatalf("want %s, got %+v", status, turn.Ended)
				}
				return v
			}
		}
	}
	t.Fatalf("turn %s did not end", p.id)
	return conversation.View{}
}

func TestInferenceReleasesAgentSlotAndRechecksQueuedInput(t *testing.T) {
	m := make(pausedModel, 8)
	h, _ := m.start(t, t.TempDir(), time.Minute)
	setupCalls(t, h)
	a := sendCall(t, h, "slow", "hold connection")
	first := m.next(t, "hold connection")
	b := sendCall(t, h, "slow", "queued request")
	c := sendCall(t, h, "slow", "cancel queued")
	d := sendCall(t, h, "fast", "independent request")
	m.next(t, "independent request").answer <- "fast answer"
	d.wait(t, h, conversation.Completed)
	if _, err := h.App.Steer(t.Context(), "u", b.thread, b.id, app.Input{Text: "while queued"}); err != nil {
		t.Fatal(err)
	}
	if err := h.App.Interrupt(t.Context(), "u", c.thread, c.id); err != nil {
		t.Fatal(err)
	}
	first.answer <- "first answer"
	second := m.next(t, "while queued")
	if _, err := h.App.Steer(t.Context(), "u", b.thread, b.id, app.Input{Text: "during inference"}); err != nil {
		t.Fatal(err)
	}
	second.answer <- "superseded"
	m.next(t, "during inference").answer <- "fresh answer"
	v := b.wait(t, h, conversation.Completed)
	var answers []string
	for _, item := range v.Items {
		if item.Kind == conversation.ItemAgentMessage {
			answers = append(answers, item.Text)
		}
	}
	if !slices.Equal(answers, []string{"fresh answer"}) {
		t.Fatal(answers)
	}
	a.wait(t, h, conversation.Completed)
	c.wait(t, h, conversation.Interrupted)
	if len(m) != 0 {
		t.Fatal("unexpected extra inference")
	}
}

func TestRestartReissuesUncommittedInference(t *testing.T) {
	home := t.TempDir()
	m := make(pausedModel, 4)
	h, stop := m.start(t, home, time.Minute)
	setupCalls(t, h)
	p := sendCall(t, h, "slow", "survive restart")
	m.next(t, "survive restart")
	stop()
	h, _ = m.start(t, home, time.Minute)
	m.next(t, "survive restart").answer <- "recovered"
	v := p.wait(t, h, conversation.Completed)
	if len(v.Turns) != 1 || len(v.Responses) != 1 {
		t.Fatalf("got %d turns and %d responses", len(v.Turns), len(v.Responses))
	}
}

func TestInferenceTimeoutReleasesConnection(t *testing.T) {
	m := make(pausedModel, 4)
	h, _ := m.start(t, t.TempDir(), time.Second)
	setupCalls(t, h)
	p := sendCall(t, h, "slow", "block until timeout")
	m.next(t, "block until timeout")
	v := p.wait(t, h, conversation.Failed)
	if !strings.Contains(v.Turns[0].Ended.Reason, "time limit") {
		t.Fatal(v.Turns[0].Ended)
	}
	q := sendCall(t, h, "slow", "after timeout")
	m.next(t, "after timeout").answer <- "done"
	q.wait(t, h, conversation.Completed)
}

func TestFailedGenerationYieldsToSteering(t *testing.T) {
	m := make(pausedModel, 4)
	h, _ := m.start(t, t.TempDir(), time.Minute)
	setupCalls(t, h)
	p := sendCall(t, h, "slow", "initial input")
	first := m.next(t, "initial input")
	if _, err := h.App.Steer(t.Context(), "u", p.thread, p.id, app.Input{Text: "updated input"}); err != nil {
		t.Fatal(err)
	}
	close(first.answer)
	m.next(t, "updated input").answer <- "new answer"
	v := p.wait(t, h, conversation.Completed)
	if v.Turns[0].Usage.InputTokens != 17 || slices.ContainsFunc(v.Items, func(it conversation.Item) bool { return it.Kind == conversation.ItemError }) {
		t.Fatal(v.Turns[0], v.Items)
	}
}
