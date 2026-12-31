package memory

import "sort"

// Semantic holds qualified cosine matches for one query. Only notes from
// the original, scoped read can participate. Nil keeps the lexical ranking.
type Semantic map[string]float64

func (s Semantic) fuse(notes []Memory, lexical func(Memory) int) []scored {
	out := rank(notes, lexical)
	if len(s) == 0 {
		return out
	}
	var hits []string
	for _, r := range out {
		if r.memory.Status == Active && s[r.memory.ID] > 0 {
			hits = append(hits, r.memory.ID)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return s[hits[i]] > s[hits[j]] })
	// Reciprocal rank fusion avoids comparing term scores with cosine
	// values. Cap semantic expansion and break ties in lexical order.
	const k = 60
	weights := make(map[string]int)
	for i, id := range hits[:min(5, len(hits))] {
		weights[id] = 1_000_000 / (k + i + 1)
	}
	for i := range out {
		r := &out[i]
		if r.score > 0 {
			r.score = 1_000_000 / (k + i + 1)
		}
		r.score += weights[r.memory.ID]
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	return out
}
