package sqlite

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/agent"
	c "github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/prompt"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestPromptViewPreservesReplayAcrossInterleavedTurns(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	model := llm.Model{Name: "m", Connection: "conn"}
	appendEntries := func(entries ...c.Entry) {
		t.Helper()
		if err := s.Update(t.Context(), func(tx store.Tx) error { return tx.Advance("th", entries...) }); err != nil {
			t.Fatal(err)
		}
	}
	appendEntries(
		c.Entry{Turn: "t1", Body: c.ModelResponded{Response: "old"}},
		c.Entry{Turn: "t1", Item: "old", Body: c.AgentMessage{Response: "old", Text: "already summarized"}},
		c.Entry{Turn: "t1", Body: c.ModelResponded{Response: "cal", Usage: c.Usage{InputTokens: 500}, Stats: c.ContextStats{Model: "m", Connection: "conn", EstimatedTokens: 250}}},
		c.Entry{Turn: "t1", Item: "file", Body: c.ToolCall{Response: "cal", Tool: "read_file"}},
		c.Entry{Turn: "t1", Item: "file", Body: c.ToolResult{Artifacts: []c.Artifact{{Name: "a", Kind: "skill", Content: "retain me"}}}},
		c.Entry{Turn: "t1", Body: c.TurnEnded{Status: c.Completed}},
		c.Entry{Turn: "t2", Body: c.TurnQueued{}},
		c.Entry{Turn: "t3", Body: c.TurnQueued{Model: model}},
		c.Entry{Turn: "t3", Item: "queued", Body: c.UserMessage{Text: "arrived before t2 ended"}},
		c.Entry{Turn: "t2", Body: c.ModelResponded{Response: "second"}},
		c.Entry{Turn: "t2", Item: "boundary", Body: c.AgentMessage{Text: "covered", Response: "second"}},
		c.Entry{Turn: "t2", Item: "extra", Body: c.UserMessage{Text: "interjection"}},
		c.Entry{Turn: "t2", Body: c.TurnEnded{Status: c.Completed}},
	)
	compare := func(trim bool) {
		t.Helper()
		full := view(t, s, "th")
		active, _ := full.Active()
		v := read(t, s, func(r store.Reader) (c.View, error) { return r.PromptView("th", active) })
		if !trim {
			if !reflect.DeepEqual(v, full) {
				t.Fatal("incomplete fallback view")
			}
			return
		}
		if _, ok := v.ItemOf("old"); ok || len(v.Responses) != len(full.Responses)-1 || v.Head != full.Head {
			t.Fatalf("unexpected projection: %d items, %d responses, head %d", len(v.Items), len(v.Responses), v.Head)
		}
		build := func(v c.View) prompt.Request {
			t.Helper()
			req, err := prompt.NewWindow(model.Name, llm.Limits{Context: 32000, Output: 4000}).Build(prompt.Context{
				Connection: model.Connection, Items: prompt.Transcript(v), Responses: v.Responses,
			})
			if err != nil {
				t.Fatal(err)
			}
			return req
		}
		if got, want := build(v), build(full); !reflect.DeepEqual(got, want) {
			t.Fatalf("projection changed request: %+v vs %+v", got, want)
		}
	}
	compare(false)
	item, _ := view(t, s, "th").ItemOf("boundary")
	appendEntries(c.Entry{Turn: "t3", Item: "checkpoint", Body: c.Compacted{Summary: "recap", ThroughSeq: item.Seq}})
	compare(true)
	appendEntries(c.Entry{Turn: "t3", Item: "broken", Body: c.Compacted{Summary: "invalid", ThroughSeq: 999999}})
	compare(false)
}

func TestPromptViewBoundsCoveredTurnsAndKeepsContext(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	const n = 64
	// Each round supersedes the previous memory, device and loaded artifact.
	// The oldest grant and first tool load still affect future decisions.
	update(t, s, func(tx store.Tx) error {
		for i := 1; i <= n; i++ {
			turn, next := fmt.Sprint("t", i), fmt.Sprint("t", i+1)
			entry := func(id string, body c.Body) c.Entry { return c.Entry{Turn: turn, Item: id + turn, Body: body} }
			call := func(tool string) c.ToolCall { return c.ToolCall{Tool: tool, Server: "browser", Response: turn} }
			var entries []c.Entry
			text := "next"
			if i == n-2 {
				text = "inspect the delivery"
			}
			if i > n-2 {
				text = "  CONTINUE "
			}
			entries = append(entries,
				entry("request", c.UserMessage{Text: text}),
				entry("recall", c.Recalled{Text: turn}),
				c.Entry{Turn: turn, Body: c.ModelResponded{Response: turn}},
				entry("load", call(agent.LoadToolsTool)),
				entry("load", c.ToolResult{Output: []byte(`{"loaded":["click"]}`)}),
				entry("skill", call("read_file")),
				entry("skill", c.ToolResult{Artifacts: []c.Artifact{{Kind: "skill", Name: "test", Content: turn}}}),
				entry("device", call("click")),
			)
			if i == 1 {
				entries = append(entries, entry("device", c.ApprovalAsked{Approval: "once"}), entry("device", c.Decided{Decision: c.AcceptForSession}))
			}
			entries = append(entries,
				entry("device", c.ToolStarted{}),
				entry("device", c.ClientAsked{Stage: c.ClientCall, Device: turn, Deadline: time.Now().Add(time.Minute)}),
				entry("device", c.ToolResult{Output: []byte(`"ok"`)}),
				c.Entry{Turn: turn, Body: c.TurnEnded{Status: c.Completed}},
				c.Entry{Turn: next, Body: c.TurnQueued{}},
			)
			if err := tx.Advance("th", entries...); err != nil {
				return err
			}
		}
		return tx.Advance("th", c.Entry{Turn: "t65", Item: "summary", Body: c.Compacted{Summary: "recap"}},
			c.Entry{Turn: "t65", Item: "later", Body: c.UserMessage{Text: "继续"}})
	})
	full := view(t, s, "th")
	active, _ := full.Active()
	v := read(t, s, func(rd store.Reader) (c.View, error) { return rd.PromptView("th", active) })
	if len(v.Turns) != 4 || len(v.Items) != 9 || len(v.Responses) != 0 {
		t.Fatalf("prefix retained: %d turns, %d items, %d responses", len(v.Turns), len(v.Items), len(v.Responses))
	}
	for _, id := range []string{"requestt62", "requestt64", "recallt64", "devicet1", "devicet64", "loadt1", "skillt64", "summary", "later"} {
		if _, ok := v.ItemOf(id); !ok {
			t.Errorf("missing %s", id)
		}
	}
	render := func(v c.View) prompt.Request {
		t.Helper()
		req, err := prompt.NewWindow("m", llm.Limits{Context: 32000, Output: 4000}).Build(prompt.Context{Items: prompt.Transcript(v), Responses: v.Responses})
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	if !reflect.DeepEqual(render(full), render(v)) {
		t.Fatal("projection changed checkpoint replay")
	}
}

// Measure the projection alone, with the same replay tail at every size.
func BenchmarkPromptView(b *testing.B) {
	for _, n := range []int{10, 100, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			s := open(b, b.TempDir())
			start(b, s, "u", "th")
			if err := s.Update(b.Context(), func(tx store.Tx) error {
				for i := 1; i <= n; i++ {
					turn, next := fmt.Sprint("t", i), fmt.Sprint("t", i+1)
					if err := tx.Advance("th",
						c.Entry{Turn: turn, Body: c.ModelResponded{Response: turn}},
						c.Entry{Turn: turn, Item: "answer" + turn, Body: c.AgentMessage{Text: "OK", Response: turn}},
						c.Entry{Turn: turn, Body: c.TurnEnded{Status: c.Completed}},
						c.Entry{Turn: next, Body: c.TurnQueued{}},
						c.Entry{Turn: next, Item: "user" + next, Body: c.UserMessage{Text: "next question"}},
					); err != nil {
						return err
					}
				}
				last, _, err := tx.LookupItem("th", fmt.Sprint("answert", n))
				if err != nil {
					return err
				}
				return tx.Advance("th", c.Entry{Turn: fmt.Sprint("t", n+1), Item: "summary", Body: c.Compacted{Summary: "recap", ThroughSeq: last.Seq}})
			}); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			if err := s.Read(b.Context(), func(rd store.Reader) error {
				v, err := rd.WorkingView("th")
				if err != nil {
					return err
				}
				active, _ := v.Active()
				for b.Loop() {
					if _, err := rd.PromptView("th", active); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				b.Fatal(err)
			}
		})
	}
}
