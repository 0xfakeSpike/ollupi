package memory

import "testing"

func TestFusionRewardsAgreementAndIgnoresInvisibleNotes(t *testing.T) {
	notes := []Memory{
		kept("a", Local("w"), "delivery", Fact, "delivery method"),
		kept("b", Local("w"), "release", Fact, "delivery"),
		kept("c", Local("w"), "shipping", Fact, "shipping"),
		kept("gone", Local("w"), "old", Fact, "delivery"),
	}
	notes[3].Status = Forgotten
	scores := Semantic{"c": .98, "b": .83, "gone": 1, "outside": 1}
	got := scores.Search(notes, "delivery method", 5)
	if len(got) != 3 || got[0].ID != "b" || got[1].ID != "a" || got[2].ID != "c" {
		t.Fatalf("fusion: %+v", got)
	}
	if got := scores.Recall(notes, 800, "delivery method"); len(got.Memories) != 3 || got.Memories[0].ID != "b" {
		t.Fatalf("automatic recall: %+v", got)
	}
}
