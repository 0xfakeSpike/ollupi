package llm

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestReservationSharesOneConnectionPermit(t *testing.T) {
	c := NewOpenAI("", "", 1, map[string]Limits{"m": {Context: 32000, Output: 4000}})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	wake := make(chan struct{}, 1)
	call, release, err := SlotsFor(c, nil).TryReserve(ctx, wake)
	if err != nil {
		t.Fatal(err)
	}
	_, end, err := c.begin(call, ChatRequest{Model: Model{Name: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	end()
	// Neither a direct call nor a second call with the same context can
	// bypass a reservation. Cancellation makes both checks deterministic.
	for _, parent := range []context.Context{ctx, call} {
		stopped, stop := context.WithCancel(parent)
		stop()
		if _, err := c.acquire(stopped); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	if _, retry, err := SlotsFor(c, nil).TryReserve(ctx, wake); err != nil || retry != nil {
		t.Fatal("busy connection was admitted")
	}
	release()
	select {
	case <-wake:
	default:
		t.Fatal("scheduler missed release")
	}
	finish, err := c.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	finish()
}
