package sqlite

import (
	"encoding/json"

	"github.com/0xfakeSpike/ollupi/conversation"
)

// Keep the entire boundary turn. A message queued for a later turn can
// have a lower sequence number than the last answer in the covered turn.
// Missing or invalid coverage must never discard replayable history.
func (r reader) PromptView(thread string, active conversation.Turn) (v conversation.View, err error) {
	var boundary []int64
	err = r.g.Raw(`WITH marker AS (
 SELECT i.seq, json_extract(i.body,'$.ThroughSeq') AS through_seq, t.ord
 FROM items i JOIN turns t ON t.thread_id=i.thread_id AND t.id=i.turn_id
 WHERE i.thread_id=? AND i.kind='contextCompaction' AND (t.ended_seq IS NOT NULL OR t.id=?)
 ORDER BY i.seq DESC LIMIT 1
)
SELECT t.ord FROM marker m CROSS JOIN items b INDEXED BY items_thread_seq ON b.thread_id=? AND b.seq=coalesce(nullif(m.through_seq,0),m.seq)
 JOIN turns t ON t.thread_id=b.thread_id AND t.id=b.turn_id
 WHERE (t.ended_seq IS NOT NULL OR t.id=?) AND (t.ord < m.ord OR (t.ord=m.ord AND (b.seq<m.seq OR coalesce(m.through_seq,0)=0)))`,
		thread, active.ID, thread, active.ID).Scan(&boundary).Error
	if err != nil {
		return v, err
	}
	if len(boundary) != 1 {
		return r.View(thread)
	}
	if err = notFound(r.g.Raw("SELECT head FROM threads WHERE id=?", thread).Take(&v.Head).Error); err != nil {
		return v, err
	}
	cut := boundary[0]
	users, err := r.priorRequests(thread, cut)
	if err != nil {
		return v, err
	}
	// Only an active turn produces model responses and tool calls. Their
	// sequence order matches replay order, unlike queued user messages.
	// Keep the latest device per server and artifact per (kind,name), the
	// first load of each tool (offer order), and every session grant.
	v.Items, err = decodeRows[conversation.Item](r.g, `WITH tail AS (
 SELECT i.rowid AS rid, i.kind FROM turns t CROSS JOIN items i ON i.thread_id=t.thread_id AND i.turn_id=t.id
 WHERE t.thread_id=? AND t.ord>=?
)
SELECT body FROM items WHERE rowid IN (
 SELECT rid FROM tail
 UNION ALL SELECT rowid FROM items WHERE rowid IN ?
 UNION ALL SELECT * FROM (SELECT rowid FROM items WHERE thread_id=? AND kind='memoryContext' ORDER BY seq DESC LIMIT 1)
 UNION ALL SELECT rowid FROM items WHERE thread_id=? AND kind='toolCall' AND json_extract(body,'$.Approval.Decision')='acceptForSession'
 UNION ALL SELECT rowid FROM items WHERE thread_id=? AND seq IN (
    SELECT max(seq) FROM items WHERE thread_id=? AND kind='toolCall' AND json_extract(body,'$.Client.Device') IS NOT NULL
    GROUP BY json_extract(body,'$.Call.Server')
    UNION ALL
    SELECT max(i.seq) FROM items i CROSS JOIN json_each(i.body,'$.Result.Artifacts') a
    WHERE i.thread_id=? AND i.kind='toolCall' AND i.status='completed' AND json_array_length(i.body,'$.Result.Artifacts')>0
    GROUP BY json_extract(a.value,'$.kind'), json_extract(a.value,'$.name')
    UNION ALL
    SELECT min(i.seq) FROM items i CROSS JOIN json_each(i.body,'$.Result.Output.loaded') l
    WHERE i.thread_id=? AND i.kind='toolCall' AND i.status='completed' AND json_extract(i.body,'$.Call.Tool')='load_tools'
    GROUP BY l.value
 )
 UNION ALL SELECT rowid FROM items WHERE thread_id=? AND id IN (
    SELECT json_extract(i.body,'$.Launch') FROM tail JOIN items i ON i.rowid=tail.rid WHERE tail.kind='agentReport'
 )
) ORDER BY seq`, thread, cut, users, thread, thread, thread, thread, thread, thread, thread)
	if err != nil {
		return v, err
	}

	// Transcript needs the original order of every selected item. Include
	// the previous header even for an empty prefix so first-turn checks work.
	ids := make([]string, 0)
	seen := make(map[string]bool)
	for _, it := range v.Items {
		if !seen[it.Turn] {
			ids = append(ids, it.Turn)
			seen[it.Turn] = true
		}
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return v, err
	}
	v.Turns, err = decodeRows[conversation.Turn](r.g, `SELECT body FROM turns WHERE rowid IN (
 SELECT rowid FROM turns WHERE thread_id=? AND ord>=?
 UNION ALL SELECT rowid FROM turns WHERE thread_id=? AND id IN (SELECT value FROM json_each(?))
) ORDER BY ord`, thread, cut-1, thread, string(encoded))
	if err != nil {
		return v, err
	}

	// Calibration uses the latest comparable measurement for each of the
	// normal and summary requests, even when it predates the retained tail.
	const measurement = `SELECT rowid FROM responses WHERE thread_id=?
 AND coalesce(json_extract(body,'$.Stats.connection'),'')=? AND coalesce(json_extract(body,'$.Stats.model'),'')=?
 AND json_extract(body,'$.Compaction')=? AND json_extract(body,'$.Usage.inputTokens') > 0 AND json_extract(body,'$.Stats.estimatedTokens') > 0
 ORDER BY seq DESC LIMIT 1`
	// Unary + removes the TEXT affinity of t.id so SQLite can seek both
	// keys of the existing responses_turn_seq expression index.
	v.Responses, err = decodeRows[conversation.Response](r.g, `SELECT body FROM responses WHERE rowid IN (
 SELECT r.rowid FROM turns t CROSS JOIN responses r ON r.thread_id=t.thread_id AND json_extract(r.body,'$.Turn')=+t.id
 WHERE t.thread_id=? AND t.ord>=?
 UNION ALL SELECT * FROM (`+measurement+`)
 UNION ALL SELECT * FROM (`+measurement+`)
) ORDER BY seq`, thread, cut, thread, active.Model.Connection, active.Model.Name, false, thread, active.Model.Connection, active.Model.Name, true)
	return v, err
}

// Retain the last request for the checkpoint reminder and, after a series
// of "continue" messages, the request used for memory retrieval. Stop as
// soon as both are known, without decoding attachments or loading all turns.
func (r reader) priorRequests(thread string, cut int64) ([]int64, error) {
	rows, err := r.g.Raw(`SELECT i.rowid,i.text FROM turns t CROSS JOIN items i
 ON i.thread_id=t.thread_id AND i.turn_id=t.id
 WHERE t.thread_id=? AND t.ord<? AND i.kind='userMessage'
 ORDER BY t.ord DESC,i.seq DESC`, thread, cut).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, err
		}
		more := conversation.IsContinuation(text)
		if len(ids) == 0 || !more {
			ids = append(ids, id)
		}
		if !more {
			break
		}
	}
	return ids, rows.Err()
}
