package sqlite

import "github.com/0xfakeSpike/ollupi/conversation"

// A read-only client (e.g. RSI) may inspect the previous deployment
// without running migrations. Mirror migration 47 only for those reads.
func (r reader) responseRows() string {
	if r.schema != 0 && r.schema < 47 {
		return `(SELECT m.rowid AS rowid, m.*, e.turn_id, e.at FROM responses m
   JOIN entries e ON e.thread_id=m.thread_id AND e.seq=m.seq)`
	}
	return "responses"
}

// Full views and working views already read these responses in sequence
// order. Reuse them for the gateway's turn summaries, including live changes.
func attachResponses(turns []conversation.Turn, responses []conversation.Response) {
	if len(responses) == 0 {
		return
	}
	byID := make(map[string]*conversation.Turn, len(turns))
	for i := range turns {
		byID[turns[i].ID] = &turns[i]
	}
	for _, resp := range responses {
		if t := byID[resp.Turn]; t != nil {
			t.Responses = append(t.Responses, conversation.ResponseUsage{Response: resp.ID, Usage: resp.Usage, Stats: resp.Stats})
		}
	}
}

// Pages and request retries need the whole turn's usage, even if only one
// item is visible. Fetch all selected turns together, without native messages.
func (r reader) loadResponseUsage(thread string, turns []conversation.Turn) error {
	if len(turns) == 0 {
		return nil
	}
	ids := make([]string, len(turns))
	for i := range turns {
		ids[i] = turns[i].ID
	}
	responses, err := decodeRows[conversation.Response](r.g, `SELECT json_object(
		'ID', id, 'Turn', turn_id, 'Usage', json_extract(body,'$.Usage'), 'Stats', json_extract(body,'$.Stats')
	) AS body FROM `+r.responseRows()+` WHERE thread_id=? AND turn_id IN ? ORDER BY turn_id, seq`, thread, ids)
	if err != nil {
		return err
	}
	attachResponses(turns, responses)
	return nil
}
