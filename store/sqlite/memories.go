package sqlite

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/store"
	"gorm.io/gorm"
)

type memoryRow struct {
	ID                 string
	UserID             string
	Scope              string
	WorkspaceID        string
	OriginWorkspaceID  string
	Topic              string
	Kind               string
	Text               string
	Status             string
	AppliesTo          string
	Keywords           string
	EvidenceSeq        int64
	VerifiedPreference bool
	Profile            bool
	UsageCount         int
	LastUsedAt         *time.Time
	UserEdited         bool
	Sources            string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (row memoryRow) memory() (memory.Memory, error) {
	m := memory.Memory{ID: row.ID, User: row.UserID, Place: memory.Place{Scope: memory.Scope(row.Scope), Workspace: row.WorkspaceID}, Origin: row.OriginWorkspaceID,
		Topic: row.Topic, Kind: memory.Kind(row.Kind), Text: row.Text, Status: memory.Status(row.Status), UserEdited: row.UserEdited,
		AppliesTo: row.AppliesTo, EvidenceSeq: row.EvidenceSeq, VerifiedPreference: row.VerifiedPreference, Profile: row.Profile, UsageCount: row.UsageCount, LastUsedAt: row.LastUsedAt,
		Created: row.CreatedAt, Updated: row.UpdatedAt}
	if err := json.Unmarshal([]byte(row.Keywords), &m.Keywords); err != nil {
		return memory.Memory{}, fmt.Errorf("store: the keywords of memory %s: %w", row.ID, err)
	}
	if err := json.Unmarshal([]byte(row.Sources), &m.Sources); err != nil {
		return memory.Memory{}, fmt.Errorf("store: the sources of memory %s: %w", row.ID, err)
	}
	return m, nil
}

func (r reader) scopedMemories(owner string, places []memory.Place) *gorm.DB {
	q := r.g.Table("memories").Where("memories.user_id = ?", owner)
	if len(places) > 0 {
		at := r.g.Where("1 = 0")
		for _, p := range places {
			at = at.Or("scope = ? AND workspace_id = ?", string(p.Scope), p.Workspace)
		}
		q = q.Where(at)
	}
	return q
}

func (r reader) Memories(owner string, places ...memory.Place) ([]memory.Memory, error) {
	q := r.scopedMemories(owner, places)
	out, err := each(q.Order("updated_at DESC, id"), memoryRow.memory)
	if err != nil {
		return nil, fmt.Errorf("store: the memories of user %s: %w", owner, err)
	}
	return out, nil
}

func (r reader) Memory(owner, id string) (memory.Memory, error) {
	var row memoryRow
	if err := notFound(r.g.Raw("SELECT * FROM memories WHERE id = ? AND user_id = ?", id, owner).Take(&row).Error); err != nil {
		return memory.Memory{}, fmt.Errorf("store: memory %s: %w", id, err)
	}
	return row.memory()
}

func (r reader) MemoryState(owner string) (memory.State, error) {
	var rows []struct {
		CursorSeq    int64
		CursorThread string
		CursorTurn   string
		State        string
	}
	if err := r.g.Raw("SELECT cursor_seq, cursor_thread, cursor_turn, state FROM memory_state WHERE user_id = ?", owner).Scan(&rows).Error; err != nil {
		return memory.State{}, fmt.Errorf("store: the memory state of user %s: %w", owner, err)
	}
	var s memory.State
	if len(rows) == 0 {
		return s, nil
	}
	if err := json.Unmarshal([]byte(rows[0].State), &s); err != nil {
		return memory.State{}, fmt.Errorf("store: the memory state of user %s: %w", owner, err)
	}
	s.Cursor = memory.Cursor{Seq: rows[0].CursorSeq, Thread: rows[0].CursorThread, Turn: rows[0].CursorTurn}
	return s, nil
}

func (r reader) EndedTurns(owner string, after memory.Cursor, limit int) ([]memory.Cursor, error) {
	var rows []struct {
		EndedSeq int64
		ThreadID string
		ID       string
	}
	err := r.g.Raw(`SELECT t.ended_seq, t.thread_id, t.id FROM turns t JOIN threads th ON th.id = t.thread_id
		WHERE t.ended_seq IS NOT NULL AND (t.ended_seq, t.thread_id, t.id) > (?, ?, ?) AND th.user_id = ?
		ORDER BY t.ended_seq, t.thread_id, t.id LIMIT ?`, after.Seq, after.Thread, after.Turn, owner, limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("store: the ended turns of user %s: %w", owner, err)
	}
	out := make([]memory.Cursor, len(rows))
	for i, row := range rows {
		out[i] = memory.Cursor{Seq: row.EndedSeq, Thread: row.ThreadID, Turn: row.ID}
	}
	return out, nil
}

func (r reader) PendingTurns(owner string, after memory.Cursor) (int64, error) {
	var n int64
	err := r.g.Raw(`SELECT count(*) FROM turns t JOIN threads th ON th.id = t.thread_id
		WHERE t.ended_seq IS NOT NULL AND (t.ended_seq, t.thread_id, t.id) > (?, ?, ?) AND th.user_id = ?`,
		after.Seq, after.Thread, after.Turn, owner).Scan(&n).Error
	if err != nil {
		return 0, fmt.Errorf("store: the pending turns of user %s: %w", owner, err)
	}
	return n, nil
}

func (t *tx) PutMemory(m memory.Memory) error {
	keywords, _ := json.Marshal(nonNil(m.Keywords))
	sources, _ := json.Marshal(nonNil(m.Sources))
	err := t.g.Exec(`INSERT INTO memories(id, user_id, scope, workspace_id, origin_workspace_id, topic, kind, text, status, user_edited, sources, created_at, updated_at, applies_to, keywords, evidence_seq, verified_preference, profile, usage_count, last_used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET scope = excluded.scope, workspace_id = excluded.workspace_id, origin_workspace_id = excluded.origin_workspace_id,
			topic = excluded.topic, kind = excluded.kind, text = excluded.text, status = excluded.status, user_edited = excluded.user_edited,
			sources = excluded.sources, updated_at = excluded.updated_at,
			applies_to = excluded.applies_to, keywords = excluded.keywords, evidence_seq = excluded.evidence_seq, verified_preference = excluded.verified_preference, profile = excluded.profile`,
		m.ID, m.User, string(m.Scope), m.Workspace, m.Origin, m.Topic, string(m.Kind), m.Text, string(m.Status), m.UserEdited, string(sources),
		m.Created.UTC(), m.Updated.UTC(), m.AppliesTo, string(keywords), m.EvidenceSeq, m.VerifiedPreference, m.Profile, m.UsageCount, m.LastUsedAt).Error
	if err != nil {
		return fmt.Errorf("store: memory %s: %w", m.ID, err)
	}
	t.owned = append(t.owned, store.Event{User: m.User, Owned: &store.Owned{Memory: &m}})
	return nil
}

func (t *tx) SetMemoryState(owner string, s memory.State) error {
	state, _ := json.Marshal(s)
	err := t.g.Exec(`INSERT INTO memory_state(user_id, cursor_seq, cursor_thread, cursor_turn, state) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET cursor_seq = excluded.cursor_seq, cursor_thread = excluded.cursor_thread,
			cursor_turn = excluded.cursor_turn, state = excluded.state`,
		owner, s.Cursor.Seq, s.Cursor.Thread, s.Cursor.Turn, string(state)).Error
	if err != nil {
		return fmt.Errorf("store: the memory state of user %s: %w", owner, err)
	}
	return nil
}

// Record retrieval in the tool-result transaction. Automatic prompt
// inclusion and management UI searches never count as an explicit lookup.
func (t *tx) UseMemories(user string, ids []string, at time.Time) error {
	return t.g.Exec(`UPDATE memories SET usage_count = usage_count + 1, last_used_at = ?
		WHERE user_id = ? AND id IN ? AND status = 'active'`, at.UTC(), user, ids).Error
}

// ReviewTurns limits the initial audit to existing citations. Replaying
// complete histories could reintroduce information the user did not keep.
func (r reader) ReviewTurns(owner string, through memory.Cursor) ([]memory.Cursor, error) {
	var out []memory.Cursor
	err := r.g.Raw(`SELECT DISTINCT t.ended_seq AS seq, t.thread_id AS thread, t.id AS turn
        FROM memories m JOIN json_each(m.sources) j
        JOIN items i ON i.thread_id=json_extract(j.value,'$.thread') AND i.id=json_extract(j.value,'$.item')
        JOIN threads th ON th.id=i.thread_id AND th.user_id=m.user_id
        JOIN turns t ON t.thread_id=i.thread_id AND t.id=i.turn_id
        WHERE m.user_id=? AND m.status='active' AND m.user_edited=0
        AND (t.ended_seq,t.thread_id,t.id) <= (?,?,?)
        ORDER BY seq,thread,turn`, owner, through.Seq, through.Thread, through.Turn).Scan(&out).Error
	return out, err
}

// Only read the outstanding part of one turn, without the rest of the
// transcript, model responses or any hidden reasoning.
func (r reader) LearningView(thread, turn string, after int64) (v conversation.View, err error) {
	if v.Turns, err = decodeRows[conversation.Turn](r.g, "SELECT body FROM turns WHERE thread_id=? AND id=? AND ended_seq IS NOT NULL", thread, turn); err != nil {
		return v, err
	}
	v.Items, err = decodeRows[conversation.Item](r.g, `SELECT body FROM items WHERE thread_id=? AND turn_id=? AND seq>?
        AND kind IN ? ORDER BY seq`, thread, turn, after, []conversation.ItemKind{conversation.ItemUserMessage, conversation.ItemAgentMessage, conversation.ItemToolCall, conversation.ItemError})
	return v, err
}

// MissingEmbeddings also recovers interrupted work on startup and model changes.
func (r reader) MissingEmbeddings(model, after string, limit int) ([]memory.Memory, error) {
	q := r.g.Raw(`SELECT m.* FROM memories m
		JOIN settings s ON s.user_id = m.user_id AND s.memory = 1
		LEFT JOIN memory_embeddings e ON e.memory_id = m.id AND e.model = ?
		WHERE m.status = 'active' AND m.id > ? AND e.memory_id IS NULL
		ORDER BY m.id LIMIT ?`, model, after, limit)
	return each(q, memoryRow.memory)
}

func (r reader) MemoryEmbeddings(user, model string, places ...memory.Place) ([]store.MemoryEmbedding, error) {
	var rows []store.MemoryEmbedding
	err := r.scopedMemories(user, places).
		Select("e.memory_id, e.vector").
		Joins("JOIN memory_embeddings e ON e.memory_id = memories.id AND e.model = ?", model).
		Joins("JOIN settings s ON s.user_id = memories.user_id AND s.memory = 1").
		Where("memories.status = 'active'").Scan(&rows).Error
	return rows, err
}

// Inference happens outside the transaction. Check the actual inputs as well
// as the version so even an edit with the same timestamp wins the race.
func (t *tx) PutMemoryEmbedding(m memory.Memory, model string, vector []byte) error {
	return t.g.Exec(`INSERT OR REPLACE INTO memory_embeddings(memory_id, model, vector)
		SELECT m.id, ?, ? FROM memories m JOIN settings s ON s.user_id = m.user_id AND s.memory = 1
		WHERE m.id = ? AND m.user_id = ? AND m.status = 'active' AND m.updated_at = ?
		AND m.topic = ? AND m.text = ? AND m.applies_to = ? AND m.scope = ? AND m.workspace_id = ?`,
		model, vector, m.ID, m.User, m.Updated.UTC(), m.Topic, m.Text, m.AppliesTo, m.Scope, m.Workspace).Error
}
