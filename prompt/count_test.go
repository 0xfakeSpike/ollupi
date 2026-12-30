package prompt

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
)

func TestCountThresholdUsesCalibratedInputBudget(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 20000, Output: 1000, MaxInput: 10000})
	in := Context{Parts: []string{"rules"}, Items: []conversation.Item{{Kind: conversation.ItemUserMessage, Text: "hello"}}}
	original, err := w.Next(in)
	if err != nil {
		t.Fatal(err)
	}
	raw := original.Stats.EstimatedTokens
	for _, tc := range []struct{ cal, measured, want, calls int }{
		{5999, 4000, 5999, 0}, {6000, 4000, 4000, 1}, {8100, 0, 8100, 1}, {8100, 7800, 7800, 1},
	} {
		calls := 0
		in.Responses = []conversation.Response{{Stats: conversation.ContextStats{Model: "m", EstimatedTokens: raw}, Usage: conversation.Usage{InputTokens: int64(tc.cal)}}}
		in.CountTokens = func(r Request) int {
			calls++
			if r.System != "rules" || len(r.Messages) != 1 || r.Stats.CalibratedTokens != tc.cal {
				t.Fatal(r)
			}
			return tc.measured
		}
		got, err := w.Next(in)
		if err != nil || got.Stats.EstimatedTokens != raw || got.Stats.CalibratedTokens != tc.want || calls != tc.calls {
			t.Fatal(tc, got.Stats, calls, err)
		}
	}
	in.CountTokens = func(Request) int { return 10001 }
	if _, err := w.Next(in); err == nil {
		t.Fatal("sent a measured overrun with no removable history")
	}
}

func TestMeasuredOverrunTriesOldResultsBeforeSummary(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 65536, Output: 16384})
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "m", conversation.UserMessage{Text: "compare"})
	for i := range 6 {
		output, _ := json.Marshal(strings.Repeat("log ", 5600))
		id, resp := fmt.Sprint("call", i), fmt.Sprint("r", i)
		l.add("t", "", conversation.ModelResponded{Response: resp})
		l.add("t", id, conversation.ToolCall{Call: id, Tool: "read_file", Response: resp})
		l.add("t", id, conversation.ToolResult{Output: output})
	}
	in := Context{Items: Transcript(l.v)}
	for _, tc := range []struct {
		short   int
		summary bool
	}{{18000, false}, {42000, true}, {0, true}} {
		calls := 0
		var latest string
		in.CountTokens = func(r Request) int {
			calls++
			switch calls {
			case 1:
				latest = r.Messages[len(r.Messages)-1].Content
				return 60000
			case 2:
				if r.NeedsCompaction || r.Stats.CalibratedTokens >= w.inputTokens*60/100 || r.Messages[len(r.Messages)-1].Content != latest {
					t.Fatalf("bad clipped request: %+v", r.Stats)
				}
				return tc.short
			case 3:
				if !r.NeedsCompaction || r.System != summarizerSystem {
					t.Fatal("expected summary")
				}
				return 3500
			}
			t.Fatal("extra count")
			return 0
		}
		r, err := w.Next(in)
		if err != nil || r.NeedsCompaction != tc.summary || tc.summary && (calls != 3 || r.Stats.CalibratedTokens != 3500) || !tc.summary && (calls != 2 || r.Stats.CalibratedTokens != tc.short) {
			t.Fatal(tc, calls, err, r.Stats)
		}
	}
}

func TestSummaryCountRepacksWithoutSkippingExchanges(t *testing.T) {
	var in Context
	for i := 1; i <= 12; i++ {
		in.Items = append(in.Items, conversation.Item{Seq: int64(i), Turn: fmt.Sprint(i), Kind: conversation.ItemUserMessage, Text: strings.Repeat("甲", 2900)})
	}
	var first int64
	calls := 0
	in.CountTokens = func(r Request) int {
		calls++
		if !r.NeedsCompaction || r.ThroughSeq != int64(len(r.Messages)-1) {
			t.Fatal("incorrect summary boundary")
		}
		if calls == 1 {
			first = r.ThroughSeq
			return 34000
		}
		return 15000
	}
	r, err := localWindow.Compaction(in)
	if err != nil || calls != 2 || r.ThroughSeq >= first || r.ThroughSeq < 1 || r.Stats.CalibratedTokens != 15000 {
		t.Fatal(err, calls, first, r.ThroughSeq, r.Stats)
	}
}
