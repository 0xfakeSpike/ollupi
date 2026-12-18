package sqlite

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/store"
	"gorm.io/gorm"
)

type reader struct {
	g *gorm.DB
	// base is the user's home: workspace roots are kept relative to it.
	base   string
	schema int
}

type threadRow struct {
	WorkspaceCurrent *bool
	ID               string
	UserID           string
	Title            string
	Settings         string
	WorkspaceID      string
	EnvironmentID    string
	ParentID         *string
	ParentItem       string
	Role             string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	ArchivedAt       *time.Time
	RepliedAt        *time.Time
	ReadAt           *time.Time
	Head             int64
	Status           string
	RunnableSince    *time.Time

	NextConnection string
}

func (r threadRow) thread() (store.Thread, error) {
	var settings policy.Settings
	if err := json.Unmarshal([]byte(r.Settings), &settings); err != nil {
		return store.Thread{}, fmt.Errorf("store: the settings of thread %s: %w", r.ID, err)
	}
	t := store.Thread{
		Thread: account.Thread{ID: r.ID, NextConnection: r.NextConnection, Title: r.Title, Settings: settings, Workspace: r.WorkspaceID, Environment: r.EnvironmentID,
			Parent: deref(r.ParentID), ParentItem: r.ParentItem, Role: r.Role, Created: r.CreatedAt, Updated: r.UpdatedAt, Archived: r.ArchivedAt, Replied: r.RepliedAt, Read: r.ReadAt},
		WorkspaceCurrent: r.WorkspaceCurrent, User: r.UserID, Head: r.Head, Status: conversation.ThreadStatus(r.Status), Runnable: r.RunnableSince != nil,
	}
	return t, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// A child never participates in its workspace's choice of a root thread.
func (r reader) threadHeaders() string {
	if r.schema != 0 && r.schema < 48 {
		return "SELECT threads.*, hub_current AS workspace_current FROM threads"
	}
	return `SELECT threads.*,
 CASE WHEN parent_id IS NULL AND sel.workspace_id IS NOT NULL
 THEN sel.thread_id IS threads.id END AS workspace_current
 FROM threads LEFT JOIN workspace_thread_selection sel USING(workspace_id)`
}

func (r reader) Thread(id string) (store.Thread, error) {
	var row threadRow
	if err := notFound(r.g.Raw(r.threadHeaders()+" WHERE id = ?", id).Take(&row).Error); err != nil {
		return store.Thread{}, fmt.Errorf("store: thread %s: %w", id, err)
	}
	return row.thread()
}

type bodyRow struct {
	Body string
}

func (r reader) View(thread string) (conversation.View, error) {
	var v conversation.View
	if err := notFound(r.g.Raw("SELECT head FROM threads WHERE id = ?", thread).Take(&v.Head).Error); err != nil {
		return conversation.View{}, fmt.Errorf("store: thread %s: %w", thread, err)
	}
	var err error
	if v.Turns, err = decodeRows[conversation.Turn](r.g, "SELECT body FROM turns WHERE thread_id = ? ORDER BY ord", thread); err != nil {
		return conversation.View{}, err
	}
	if v.Items, err = decodeRows[conversation.Item](r.g, "SELECT body FROM items WHERE thread_id = ? ORDER BY seq", thread); err != nil {
		return conversation.View{}, err
	}
	if v.Responses, err = decodeRows[conversation.Response](r.g, "SELECT body FROM responses WHERE thread_id = ? ORDER BY seq", thread); err != nil {
		return conversation.View{}, err
	}
	attachResponses(v.Turns, v.Responses)
	return v, nil
}

func decodeRows[T any](g *gorm.DB, query string, args ...any) ([]T, error) {
	var rows []bodyRow
	if err := g.Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]T, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal([]byte(row.Body), &out[i]); err != nil {
			return nil, fmt.Errorf("store: decode a %T: %w", out[i], err)
		}
	}
	return out, nil
}

func (r reader) Page(thread string, before int64, limit int) (store.Page, bool, error) {
	query := "SELECT body FROM items WHERE thread_id = ?"
	args := []any{thread}
	if before > 0 {
		query += " AND seq < ?"
		args = append(args, before)
	}
	rows, err := r.g.Raw(query+" ORDER BY seq DESC LIMIT ?", append(args, limit+1)...).Rows()
	if err != nil {
		return store.Page{}, false, err
	}
	defer rows.Close()
	var items []conversation.Item
	size := 0
	more := false
	for rows.Next() {
		if len(items) == limit || size >= 4<<20 {
			more = true
			break
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return store.Page{}, false, err
		}
		if len(items) > 0 && size+len(raw) > 4<<20 {
			more = true
			break
		}
		var it conversation.Item
		if err := json.Unmarshal(raw, &it); err != nil {
			return store.Page{}, false, err
		}
		items = append(items, it)
		size += len(raw)
	}

	if err := rows.Err(); err != nil {
		return store.Page{}, false, err
	}
	if err := rows.Close(); err != nil {
		return store.Page{}, false, err
	}
	slices.Reverse(items)
	var turns []string
	seen := make(map[string]bool)
	for _, it := range items {
		if !seen[it.Turn] {
			seen[it.Turn] = true
			turns = append(turns, it.Turn)
		}
	}
	page := store.Page{Items: items}
	if page.Turns, err = decodeRows[conversation.Turn](r.g, "SELECT body FROM turns WHERE thread_id = ? AND (id IN ? OR ended_seq IS NULL) ORDER BY ord", thread, turns); err != nil {
		return store.Page{}, false, err
	}
	return page, more, r.loadResponseUsage(thread, page.Turns)
}

func (r reader) Runnable(limit int, except []string) ([]store.Runnable, error) {
	return r.RunnableBy(limit, except, store.RootsFirst)
}

func (r reader) RunnableBy(limit int, except []string, order store.ThreadOrder) ([]store.Runnable, error) {
	sortBy := "runnable_since, id"
	if order == store.RootsFirst {
		sortBy = "parent_id IS NOT NULL, " + sortBy
	}
	// The turn is the one a worker will run: the oldest turn that has not
	// ended. Carrying it lets a failure end that turn even if an interrupt
	// lets the next queued turn become active first.
	return r.queue(`SELECT id, user_id AS user, id AS thread, parent_id IS NOT NULL AS child,
		coalesce((SELECT t.id FROM turns t WHERE t.thread_id = threads.id AND t.ended_seq IS NULL ORDER BY t.ord LIMIT 1), '') AS turn
		FROM threads`, []string{"runnable_since IS NOT NULL"},
		sortBy, limit, except)
}

func (r reader) Tasks(limit int, except []string) ([]store.Runnable, error) {
	return r.queue(`SELECT i.task_id AS id, t.user_id AS user, i.thread_id AS thread
		FROM items AS i JOIN threads AS t ON t.id = i.thread_id`,
		[]string{"i.task_id IS NOT NULL"}, "i.task_queued_at, i.task_id", limit, except)
}

func (r reader) queue(query string, where []string, order string, limit int, except []string) ([]store.Runnable, error) {
	args := []any{}
	if len(except) > 0 {
		where = append(where, "user_id NOT IN ?")
		args = append(args, except)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	var out []store.Runnable
	err := r.g.Raw(query+" ORDER BY "+order+" LIMIT ?", append(args, limit)...).Scan(&out).Error
	return out, err
}

type taskRow struct {
	ID        string
	UserID    string
	ThreadID  string
	TurnID    string
	ItemID    string
	Call      string
	Caller    string
	CreatedAt time.Time
	StartedAt *time.Time
}

func (r reader) Task(id string) (store.Task, error) {
	var row taskRow
	if err := notFound(r.g.Raw(`SELECT i.task_id AS id, t.user_id, i.thread_id, i.turn_id, i.id AS item_id,
		i.task_caller AS caller, json_extract(i.body,'$.Call') AS call,
		i.task_queued_at AS created_at, i.task_started_at AS started_at
		FROM items AS i JOIN threads AS t ON t.id = i.thread_id WHERE i.task_id = ?`, id).Take(&row).Error); err != nil {
		return store.Task{}, fmt.Errorf("store: task %s: %w", id, err)
	}
	var call conversation.ToolCall
	if err := json.Unmarshal([]byte(row.Call), &call); err != nil {
		return store.Task{}, fmt.Errorf("store: call of task %s: %w", id, err)
	}
	return store.Task{ID: row.ID, User: row.UserID, Thread: row.ThreadID, Turn: row.TurnID, Item: row.ItemID,
		Call: call, Caller: json.RawMessage(row.Caller), Created: row.CreatedAt, Started: row.StartedAt}, nil
}

func (r reader) Seq() (int64, error) {
	var seq int64
	err := r.g.Raw("SELECT seq FROM feed WHERE id = 1").Scan(&seq).Error
	return seq, err
}

type tx struct {
	reader
	views   map[string]conversation.View
	working map[string]conversation.View
	threads map[string]*pending
	order   []string
	owned   []store.Event
	seq     int64
}

func (t *tx) commitSeq() (int64, error) {
	if t.seq == 0 {
		if err := t.g.Raw("UPDATE feed SET seq = seq + 1 WHERE id = 1 RETURNING seq").Scan(&t.seq).Error; err != nil {
			return 0, fmt.Errorf("store: number the commit: %w", err)
		}
	}
	return t.seq, nil
}

type pending struct {
	user   string
	change store.Change
	items  []string
	turns  []string
}

func (t *tx) pendingFor(thread, owner string) *pending {
	p := t.threads[thread]
	if p == nil {
		p = &pending{user: owner}
		t.threads[thread] = p
		t.order = append(t.order, thread)
	}
	return p
}

func (t *tx) CreateThread(th store.Thread) error {
	settings, _ := json.Marshal(th.Settings)
	err := t.g.Exec(`INSERT INTO threads(id, user_id, title, settings, workspace_id, environment_id, parent_id, parent_item, role, created_at, updated_at, next_connection)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, th.ID, th.User, th.Title, string(settings), th.Workspace, orNull(th.Environment), orNull(th.Parent),
		th.ParentItem, th.Role, th.Created, th.Updated, th.NextConnection).Error
	if err != nil {
		return fmt.Errorf("store: create thread %s: %w", th.ID, err)
	}
	t.pendingFor(th.ID, th.User)
	return t.selectThread(th)
}

func (t *tx) UpdateThread(th store.Thread) error {
	settings, _ := json.Marshal(th.Settings)
	res := t.g.Exec(`UPDATE threads SET title = ?, settings = ?, workspace_id = ?, updated_at = ?, archived_at = ?, read_at = ?, next_connection = ? WHERE id = ?`,
		th.Title, string(settings), orNull(th.Workspace), th.Updated, th.Archived, th.Read, th.NextConnection, th.ID)
	if res.Error != nil {
		return fmt.Errorf("store: update thread %s: %w", th.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("store: thread %s: %w", th.ID, store.ErrNotFound)
	}
	t.pendingFor(th.ID, th.User)
	return t.selectThread(th)
}

func (t *tx) StartTask(id string, at time.Time) error {
	res := t.g.Exec("UPDATE items SET task_started_at = ? WHERE task_id = ? AND task_started_at IS NULL", at, id)
	if res.Error != nil {
		return fmt.Errorf("store: start task %s: %w", id, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("store: task %s: %w", id, store.ErrNotFound)
	}
	return nil
}

func (t *tx) View(thread string) (conversation.View, error) {
	if v, ok := t.views[thread]; ok {
		return v, nil
	}
	v, err := t.reader.View(thread)
	if err != nil {
		return conversation.View{}, err
	}
	t.views[thread] = v
	return v, nil
}

func (t *tx) Append(thread string, entries ...conversation.Entry) (conversation.View, error) {
	return t.appendEntries(thread, false, entries)
}

func (t *tx) Advance(thread string, entries ...conversation.Entry) error {
	// If an earlier append in this transaction closed a turn, its changed
	// items must remain available while building the combined notification.
	working := true
	if p := t.threads[thread]; p != nil {
		for _, entry := range p.change.Entries {
			if _, ended := entry.Body.(conversation.TurnEnded); ended {
				working = false
				break
			}
		}
	}
	_, err := t.appendEntries(thread, working, entries)
	return err
}

func (t *tx) appendEntries(thread string, working bool, entries []conversation.Entry) (conversation.View, error) {
	th, err := t.Thread(thread)
	if err != nil {
		return conversation.View{}, err
	}
	load := t.View
	if working {
		load = t.WorkingView
	}
	v, err := load(thread)
	if err != nil {
		return conversation.View{}, err
	}
	pend := t.pendingFor(thread, th.User)
	first := len(pend.change.Entries)
	before, _ := v.Active()
	// Ordinals belong to the entire thread. A short view cannot derive
	// the ordinal of a new turn from its slice position.
	offset := 0
	if working && slices.ContainsFunc(entries, func(e conversation.Entry) bool { _, ok := e.Body.(conversation.TurnQueued); return ok }) {
		var next int
		if err := t.g.Raw("SELECT coalesce(max(ord)+1,0) FROM turns WHERE thread_id=?", thread).Scan(&next).Error; err != nil {
			return conversation.View{}, err
		}
		offset = next - len(v.Turns)
	}
	now := time.Now().UTC()
	wrote := written{turns: map[string]bool{}, items: map[string]bool{}}
	for _, e := range entries {
		e.Seq = v.Head + 1
		if e.At.IsZero() {
			e.At = now
		}
		if working {
			if _, queued := e.Body.(conversation.TurnQueued); queued {
				if _, exists, err := t.LookupTurn(thread, e.Turn); err != nil {
					return conversation.View{}, err
				} else if exists {
					return conversation.View{}, fmt.Errorf("%w: duplicate turn %q", conversation.ErrRefused, e.Turn)
				}
			}
			if _, known := v.ItemOf(e.Item); e.Item != "" && !known {
				if prior, err := t.ItemTurn(thread, e.Item); err != nil {
					return conversation.View{}, err
				} else if prior != "" {
					return conversation.View{}, fmt.Errorf("%w: duplicate item %q", conversation.ErrRefused, e.Item)
				}
			}
		}
		if err := conversation.Check(v, e); err != nil {
			return conversation.View{}, fmt.Errorf("store: thread %s: %w", thread, err)
		}
		v.Apply(e)
		// Every event advances Head and reaches the feed. Only these events
		// change the persisted turn header or its aggregate usage.
		switch e.Body.(type) {
		case conversation.TurnQueued, conversation.TurnEnded:
			wrote.turns[e.Turn] = true
		case conversation.ModelResponded:
			response := v.Responses[len(v.Responses)-1]
			if response.Usage != (conversation.Usage{}) {
				wrote.turns[e.Turn] = true
			}
			body, err := json.Marshal(response)
			if err != nil {
				return conversation.View{}, err
			}
			if err := t.g.Exec(`INSERT INTO responses(thread_id, id, turn_id, seq, at, body) VALUES (?, ?, ?, ?, ?, ?)`,
				thread, response.ID, e.Turn, e.Seq, e.At, string(body)).Error; err != nil {
				return conversation.View{}, err
			}
		}
		pend.change.Entries = append(pend.change.Entries, e)
		for _, id := range touched(e) {
			wrote.items[id] = true
			if !slices.Contains(pend.items, id) {
				pend.items = append(pend.items, id)
			}
		}
		if !slices.Contains(pend.turns, e.Turn) {
			pend.turns = append(pend.turns, e.Turn)
		}
		_, ended := e.Body.(conversation.TurnEnded)
		answersUser := th.Parent == ""
		if ended && answersUser {
			th.Replied = &e.At
		}
	}
	if after, _ := v.Active(); after.ID != before.ID && after.ID != "" && !slices.Contains(pend.turns, after.ID) {
		pend.turns = append(pend.turns, after.ID)
	}
	delete(t.working, thread)
	delete(t.views, thread)
	if !working {
		t.views[thread] = v
	} else if !slices.ContainsFunc(entries, func(e conversation.Entry) bool { _, ended := e.Body.(conversation.TurnEnded); return ended }) {
		t.working[thread] = v
	}
	if err := t.persist(thread, th, v, pend, wrote, now, offset); err != nil {
		return conversation.View{}, err
	}
	// Project only this append, after all its items exist. Other updates
	// to the same item must never reset a claimed invocation.
	if err := t.projectTasks(thread, pend.change.Entries[first:]); err != nil {
		return conversation.View{}, err
	}
	return v, nil
}

func (t *tx) projectTasks(thread string, entries []conversation.Entry) error {
	for i, e := range entries {
		var res *gorm.DB
		switch b := e.Body.(type) {
		case conversation.TaskLaunched:
			if !json.Valid(b.Caller) || !strings.HasPrefix(strings.TrimSpace(string(b.Caller)), "{") {
				return fmt.Errorf("store: invalid caller for task %s", b.Task)
			}
			res = t.g.Exec(`UPDATE items SET task_id=?, task_queued_at=?, task_caller=?
				WHERE thread_id=? AND id=? AND task_id IS NULL`, b.Task, e.At, string(b.Caller), thread, e.Item)
			// Only the pending item retains the private caller. Never
			// publish it to feed subscribers.
			entries[i].Body = conversation.TaskLaunched{Task: b.Task}
		case conversation.TaskReported:
			res = t.g.Exec(`UPDATE items SET task_id=NULL, task_queued_at=NULL, task_started_at=NULL, task_caller=NULL
				WHERE thread_id=? AND id=? AND task_id=?`, thread, b.Launch, b.Task)
		default:
			continue
		}
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("store: missing or inconsistent background call in thread %s at entry %d", thread, e.Seq)
		}
	}
	return nil
}

func touched(e conversation.Entry) []string {
	var ids []string
	if e.Item != "" {
		ids = append(ids, e.Item)
	}
	switch r := e.Body.(type) {
	case conversation.ChildReported:
		ids = append(ids, r.Launch)
	case conversation.TaskReported:
		ids = append(ids, r.Launch)
	}
	return ids
}

type written struct {
	turns map[string]bool
	items map[string]bool
}

func (t *tx) persist(thread string, th store.Thread, v conversation.View, p *pending, w written, now time.Time, offset int) error {
	for ord, turn := range v.Turns {
		if !w.turns[turn.ID] {
			continue
		}
		body, err := json.Marshal(turn)
		if err != nil {
			return err
		}
		var ended *int64
		if turn.Ended != nil {
			seq, err := t.commitSeq()
			if err != nil {
				return err
			}
			ended = &seq
		}
		if err := t.g.Exec(`INSERT INTO turns(thread_id, id, ord, ended_seq, cron_job, body) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(thread_id, id) DO UPDATE SET ended_seq = COALESCE(turns.ended_seq, excluded.ended_seq), body = excluded.body`,
			thread, turn.ID, ord+offset, ended, turn.CronJob, string(body)).Error; err != nil {
			return err
		}
	}
	for _, it := range v.Items {
		if !w.items[it.ID] {
			continue
		}
		body, err := json.Marshal(it)
		if err != nil {
			return err
		}
		text := ""
		if it.Kind == conversation.ItemUserMessage || it.Kind == conversation.ItemAgentMessage {
			text = it.Text
		}
		if err := t.g.Exec(`INSERT INTO items(thread_id, id, turn_id, seq, updated, kind, status, at, text, body) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(thread_id, id) DO UPDATE SET updated = excluded.updated, status = excluded.status, body = excluded.body`,
			thread, it.ID, it.Turn, it.Seq, it.Updated, string(it.Kind), string(it.Status), it.StartedAt, text, string(body)).Error; err != nil {
			return err
		}
		// Attachments are fixed when the message or tool result is recorded.
		for slot, att := range it.Attachments {
			if err := t.g.Exec(`INSERT INTO attachment_refs(thread_id,id,seq,item_id,slot)
 VALUES (?,?,?,?,?) ON CONFLICT(thread_id,id,seq) DO NOTHING`, thread, att.ID, it.Seq, it.ID, slot).Error; err != nil {
				return err
			}
		}
	}
	runnable := v.Runnable()
	err := t.g.Exec(`UPDATE threads SET head = ?, own_status = ?, updated_at = ?, replied_at = ?,
		runnable_since = CASE WHEN ? THEN COALESCE(runnable_since, ?) ELSE NULL END WHERE id = ?`,
		v.Head, string(v.Status()), now, th.Replied, runnable, now, thread).Error
	if err != nil {
		return err
	}
	if err := t.rollUp(thread); err != nil {
		return err
	}
	active, _ := v.Active()
	p.change.Active = active.ID
	p.change.Items, p.change.Turns = nil, nil
	for _, id := range p.items {
		it, _ := v.ItemOf(id)
		p.change.Items = append(p.change.Items, it)
	}
	for _, id := range p.turns {
		turn, _ := v.TurnOf(id)
		p.change.Turns = append(p.change.Turns, turn)
	}
	return nil
}

var waitsOnUser = []string{string(conversation.ThreadWaitingOnApproval), string(conversation.ThreadWaitingOnUserInput)}

func (t *tx) rollUp(id string) error {
	for id != "" {
		var row struct {
			UserID    string
			ParentID  *string
			Status    string
			OwnStatus string
		}
		if err := t.g.Raw("SELECT user_id, parent_id, status, own_status FROM threads WHERE id = ?", id).Take(&row).Error; err != nil {
			return err
		}
		var subagents []conversation.ThreadStatus
		err := t.g.Raw("SELECT status FROM threads WHERE parent_id = ? AND status IN ?", id, waitsOnUser).
			Scan(&subagents).Error
		if err != nil {
			return err
		}
		status := conversation.RollUp(conversation.ThreadStatus(row.OwnStatus), subagents)
		if string(status) == row.Status {
			return nil
		}
		if err := t.g.Exec("UPDATE threads SET status = ? WHERE id = ?", string(status), id).Error; err != nil {
			return err
		}
		t.pendingFor(id, row.UserID)
		id = deref(row.ParentID)
	}
	return nil
}

func (t *tx) events() ([]store.Event, error) {
	var out []store.Event
	for _, thread := range t.order {
		p := t.threads[thread]
		change := p.change
		if !change.Deleted {
			th, err := t.Thread(thread)
			if err != nil {
				return nil, err
			}
			change.Header = &th
		}
		out = append(out, store.Event{User: p.user, Thread: thread, Change: &change})
	}
	return append(out, t.owned...), nil
}

// Only a workspace that opts in can have a current thread. Archiving a
// historical thread cannot clear a newer choice, nor may restoring it take
// that choice away.
func (t *tx) selectThread(th store.Thread) error {
	if th.WorkspaceCurrent == nil {
		return nil
	}
	if !*th.WorkspaceCurrent {
		return t.g.Exec(`UPDATE workspace_thread_selection SET thread_id=NULL
			WHERE workspace_id=? AND thread_id=?`, th.Workspace, th.ID).Error
	}
	result := t.g.Exec(`INSERT INTO workspace_thread_selection(workspace_id,thread_id) VALUES (?,?)
		ON CONFLICT(workspace_id) DO UPDATE SET thread_id=excluded.thread_id
		WHERE thread_id IS NULL OR thread_id=excluded.thread_id`, th.Workspace, th.ID)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("store: workspace %s already has a current thread", th.Workspace)
	}
	return nil
}
