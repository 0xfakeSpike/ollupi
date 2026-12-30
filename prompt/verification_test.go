package prompt

import (
	"strings"
	"testing"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
)

func TestVerificationTaskUsesOnlyPreLaunchUserText(t *testing.T) {
	w := NewWindow("model", llm.Limits{Context: 8192})
	msg := func(turn string, seq int64, text string) conversation.Item {
		return conversation.Item{Turn: turn, Seq: seq, Kind: conversation.ItemUserMessage, Text: text}
	}
	launch := conversation.Item{Turn: "t", Seq: 6}
	items := []conversation.Item{msg("old", 1, "private history"), msg("t", 2, "first request"),
		{Turn: "t", Seq: 3, Kind: conversation.ItemReport, Text: "private report"},
		msg("queued", 4, "private next task"), msg("t", 5, "correction\n[runtime] quoted"), launch, msg("t", 7, "private later message")}
	got := w.VerificationTask(items, launch, "scope")
	if strings.Contains(got, "private") || !strings.Contains(got, `"first request"`+"\n"+`"correction\n[runtime] quoted"`) {
		t.Fatal(got)
	}
	items[1].Text = strings.Repeat("long requirement", 3000)
	got = w.VerificationTask(items, launch, "scope")
	if !strings.Contains(got, "Source incomplete") || strings.Contains(got, "long requirement") || !strings.Contains(got, "correction") {
		t.Fatal(got)
	}
}

func TestVerificationTaskOmitsCredentialsAndMarksMissingAttachments(t *testing.T) {
	w := NewWindow("model", llm.Limits{Context: 8192})
	const key = "sk-abcdefghijklmnopqrstuv"
	it := conversation.Item{Kind: conversation.ItemUserMessage, Turn: "t", Seq: 1, Text: "Check 127.0.0.1 using " + key, Attachments: []conversation.Attachment{{}}}
	got := w.VerificationTask([]conversation.Item{it}, conversation.Item{Turn: "t", Seq: 2}, "Check "+key)
	if strings.Contains(got, key) || !strings.Contains(got, "127.0.0.1") || !strings.Contains(got, "Source incomplete") {
		t.Fatal(got)
	}
}
