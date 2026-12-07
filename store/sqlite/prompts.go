package sqlite

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/0xfakeSpike/ollupi/store"
)

// promptRow is a call as it is stored: the ids of the segments it was made of.
type promptRow struct {
	CallID   string
	TurnID   string
	At       time.Time
	Model    string
	Tokens   int
	System   []byte
	Messages []byte
	Tools    int64
}

// digest is what a segment is addressed by: the hash of its text, so the same
// text in two calls, two turns or two threads of a user is kept once.
func digest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// ids decodes the ids of a blob, four bytes each.
func ids(blob []byte) []int64 {
	out := make([]int64, len(blob)/4)
	for i := range out {
		out[i] = int64(binary.LittleEndian.Uint32(blob[i*4:]))
	}
	return out
}

// blob encodes ids the way prompt_calls keeps them.
func blob(ids []int64) []byte {
	out := make([]byte, len(ids)*4)
	for i, id := range ids {
		binary.LittleEndian.PutUint32(out[i*4:], uint32(id))
	}
	return out
}

func (t *tx) PutPrompt(thread string, p store.Prompt) error {
	bodies := map[string][]byte{}
	var asked []string
	add := func(text string) {
		body := []byte(text)
		h := digest(body)
		if _, ok := bodies[h]; !ok {
			asked = append(asked, h)
		}
		bodies[h] = body
	}
	for _, part := range p.System {
		add(part)
	}
	for _, message := range p.Messages {
		add(message)
	}
	if p.Tools != "" {
		add(p.Tools)
	}
	known, err := t.segmentIDs(thread, asked)
	if err != nil {
		return err
	}
	var missing []string
	for _, h := range asked {
		if _, ok := known[h]; !ok {
			missing = append(missing, h)
		}
	}
	for _, h := range missing {
		err := t.g.Exec(`INSERT INTO prompt_segments(thread_id, hash, body) VALUES (?, ?, ?)
			ON CONFLICT(thread_id, hash) DO NOTHING`, thread, h, bodies[h]).Error
		if err != nil {
			return fmt.Errorf("store: prompt segment of %s: %w", thread, err)
		}
	}
	if len(missing) > 0 {
		found, err := t.segmentIDs(thread, missing)
		if err != nil {
			return err
		}
		for h, id := range found {
			known[h] = id
		}
	}
	refs := func(texts []string) []int64 {
		out := make([]int64, len(texts))
		for i, text := range texts {
			out[i] = known[digest([]byte(text))]
		}
		return out
	}
	var tools int64
	if p.Tools != "" {
		tools = known[digest([]byte(p.Tools))]
	}
	err = t.g.Exec(`INSERT INTO prompt_calls(thread_id, call_id, turn_id, at, model, tokens, system, messages, tools)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(thread_id, call_id) DO NOTHING`,
		thread, p.Call, p.Turn, p.At, p.Model, p.Tokens, blob(refs(p.System)), blob(refs(p.Messages)), tools).Error
	if err != nil {
		return fmt.Errorf("store: prompt %s of %s: %w", p.Call, thread, err)
	}
	return nil
}

// segmentIDs tells which of the texts' hashes the thread already keeps.
func (t *tx) segmentIDs(thread string, hashes []string) (map[string]int64, error) {
	out := map[string]int64{}
	for batch := range slices.Chunk(hashes, 400) {
		var rows []struct {
			Hash string
			ID   int64
		}
		err := t.g.Raw("SELECT hash, id FROM prompt_segments WHERE thread_id = ? AND hash IN ?", thread, batch).Scan(&rows).Error
		if err != nil {
			return nil, fmt.Errorf("store: prompt segments of %s: %w", thread, err)
		}
		for _, row := range rows {
			out[row.Hash] = row.ID
		}
	}
	return out, nil
}

func (r reader) Prompt(thread, call string) (store.Prompt, error) {
	var row promptRow
	err := r.g.Raw(`SELECT call_id, turn_id, at, model, tokens, system, messages, tools
		FROM prompt_calls WHERE thread_id = ? AND call_id = ?`, thread, call).Take(&row).Error
	if err != nil {
		return store.Prompt{}, fmt.Errorf("store: prompt %s of %s: %w", call, thread, notFound(err))
	}
	bodies, err := r.promptBodies(thread, []promptRow{row})
	if err != nil {
		return store.Prompt{}, err
	}
	return row.prompt(bodies)
}

func (r reader) Prompts(thread string) ([]store.Prompt, error) {
	var rows []promptRow
	err := r.g.Raw(`SELECT call_id, turn_id, at, model, tokens, system, messages, tools
		FROM prompt_calls WHERE thread_id = ? ORDER BY at, rowid`, thread).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("store: the prompts of %s: %w", thread, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	bodies, err := r.promptBodies(thread, rows)
	if err != nil {
		return nil, err
	}
	out := make([]store.Prompt, len(rows))
	for i, row := range rows {
		if out[i], err = row.prompt(bodies); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// promptBodies reads the text of every segment the calls name.
func (r reader) promptBodies(thread string, rows []promptRow) (map[int64][]byte, error) {
	seen := map[int64]bool{}
	var wanted []int64
	want := func(id int64) {
		if id != 0 && !seen[id] {
			seen[id] = true
			wanted = append(wanted, id)
		}
	}
	for _, row := range rows {
		for _, id := range ids(row.System) {
			want(id)
		}
		for _, id := range ids(row.Messages) {
			want(id)
		}
		want(row.Tools)
	}
	out := map[int64][]byte{}
	for batch := range slices.Chunk(wanted, 400) {
		var found []struct {
			ID   int64
			Body []byte
		}
		err := r.g.Raw("SELECT id, body FROM prompt_segments WHERE thread_id = ? AND id IN ?", thread, batch).Scan(&found).Error
		if err != nil {
			return nil, fmt.Errorf("store: the prompt segments of %s: %w", thread, err)
		}
		for _, row := range found {
			out[row.ID] = row.Body
		}
	}
	return out, nil
}

// prompt puts a row back together with the text of its segments.
func (row promptRow) prompt(bodies map[int64][]byte) (store.Prompt, error) {
	texts := func(name string, refs []int64) ([]string, error) {
		out := make([]string, len(refs))
		for i, id := range refs {
			body, ok := bodies[id]
			if !ok {
				return nil, fmt.Errorf("store: prompt %s names %s segment %d, which it does not keep", row.CallID, name, id)
			}
			out[i] = string(body)
		}
		return out, nil
	}
	system, err := texts("a system", ids(row.System))
	if err != nil {
		return store.Prompt{}, err
	}
	messages, err := texts("a message", ids(row.Messages))
	if err != nil {
		return store.Prompt{}, err
	}
	var tools string
	if row.Tools != 0 {
		body, ok := bodies[row.Tools]
		if !ok {
			return store.Prompt{}, fmt.Errorf("store: prompt %s names tools segment %d, which it does not keep", row.CallID, row.Tools)
		}
		tools = string(body)
	}
	return store.Prompt{Call: row.CallID, Turn: row.TurnID, Model: row.Model, At: row.At,
		Tokens: row.Tokens, System: system, Messages: messages, Tools: tools}, nil
}
