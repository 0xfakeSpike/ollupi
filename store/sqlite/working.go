package sqlite

import (
	"github.com/0xfakeSpike/ollupi/conversation"
)

// WorkingView keeps every unfinished turn intact, including early approvals,
// calls and recovery counters. One previous turn header preserves the last
// model choice and distinguishes a first turn from a continuation.
func (r reader) WorkingView(thread string) (v conversation.View, err error) {
	if err = notFound(r.g.Raw("SELECT head FROM threads WHERE id = ?", thread).Take(&v.Head).Error); err != nil {
		return v, err
	}
	v.Turns, err = decodeRows[conversation.Turn](r.g, `SELECT body FROM (
 SELECT body,ord FROM turns WHERE thread_id=? AND ended_seq IS NULL
 UNION ALL
 SELECT * FROM (SELECT body,ord FROM turns WHERE thread_id=? AND ended_seq IS NOT NULL ORDER BY ord DESC LIMIT 1)
 ) ORDER BY ord`, thread, thread)
	if err != nil {
		return v, err
	}
	var ids []string
	for _, turn := range v.Turns {
		if turn.Ended == nil {
			ids = append(ids, turn.ID)
		}
	}
	if len(ids) == 0 {
		return v, nil
	}
	v.Items, err = decodeRows[conversation.Item](r.g, "SELECT body FROM items WHERE thread_id=? AND turn_id IN ? ORDER BY seq", thread, ids)
	if err != nil {
		return v, err
	}
	v.Responses, err = decodeRows[conversation.Response](r.g, "SELECT body FROM "+r.responseRows()+" WHERE thread_id=? AND turn_id IN ? ORDER BY seq", thread, ids)
	attachResponses(v.Turns, v.Responses)
	return v, err
}

// LookupTurn and ItemTurn are independent of the execution window. Retries
// must still work after the turn has disappeared from that window.
func (r reader) LookupTurn(thread, id string) (conversation.Turn, bool, error) {
	rows, err := decodeRows[conversation.Turn](r.g, "SELECT body FROM turns WHERE thread_id=? AND id=?", thread, id)
	if err != nil || len(rows) == 0 {
		return conversation.Turn{}, false, err
	}
	if err := r.loadResponseUsage(thread, rows); err != nil {
		return conversation.Turn{}, false, err
	}
	return rows[0], true, nil
}

func (r reader) ItemTurn(thread, item string) (string, error) {
	var id string
	err := r.g.Raw("SELECT turn_id FROM items WHERE thread_id=? AND id=?", thread, item).Scan(&id).Error
	return id, err
}

func (r reader) HasUserImages(thread string) (bool, error) {
	var has bool
	err := r.g.Raw(`SELECT EXISTS(SELECT 1 FROM items i, json_each(i.body,'$.Attachments') a
 WHERE i.thread_id=? AND i.kind='userMessage' AND json_array_length(i.body,'$.Attachments')>0
 AND json_extract(a.value,'$.kind')='image')`, thread).Scan(&has).Error
	return has, err
}

func (t *tx) WorkingView(thread string) (conversation.View, error) {
	if v, ok := t.working[thread]; ok {
		return v, nil
	}
	v, err := t.reader.WorkingView(thread)
	if err != nil {
		return v, err
	}
	if t.working == nil {
		t.working = make(map[string]conversation.View)
	}
	t.working[thread] = v
	return v, nil
}
