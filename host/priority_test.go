package host

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/extract"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

type blockingLearner struct {
	llm.Client
	started chan struct{}
}

func (m blockingLearner) Chat(ctx context.Context, req llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	if req.Model.Name == "learn" {
		close(m.started)
		<-ctx.Done()
		return llm.ChatResponse{}, ctx.Err()
	}
	return llm.ChatResponse{}, nil
}

func TestLearningYieldsToInteractiveCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client := blockingLearner{started: make(chan struct{})}
	fg := scheduledClient{Client: client, gate: &modelGate{}}
	bg := fg
	bg.background = true
	done := make(chan error, 1)
	go func() {
		_, err := bg.Chat(ctx, llm.ChatRequest{Model: llm.Model{Name: "learn"}}, nil)
		done <- err
	}()
	select {
	case <-client.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := fg.Chat(ctx, llm.ChatRequest{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, extract.ErrBusy) {
		t.Fatalf("preemption: %v", err)
	}
	if _, err := bg.Chat(ctx, llm.ChatRequest{}, nil); !errors.Is(err, extract.ErrBusy) {
		t.Fatalf("did not wait for idle: %v", err)
	}
	fg.gate.quietUntil = time.Time{}
	if _, err := bg.Chat(ctx, llm.ChatRequest{}, nil); err != nil {
		t.Fatalf("did not resume: %v", err)
	}
}
