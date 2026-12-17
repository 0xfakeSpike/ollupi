package sqlite

import (
	"slices"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

// RecentMessages limits by turn before looking up messages. Queued and
// message-less turns count too. Neither model responses nor tool calls are
// needed for a conversation transcript.
func (r reader) RecentMessages(thread string, limit int) (store.Page, error) {
	if limit <= 0 {
		return store.Page{}, nil
	}
	turns, err := decodeRows[conversation.Turn](r.g,
		"SELECT body FROM turns WHERE thread_id=? ORDER BY ord DESC LIMIT ?", thread, limit)
	if err != nil || len(turns) == 0 {
		return store.Page{}, err
	}
	slices.Reverse(turns)
	ids := make([]string, len(turns))
	for i, t := range turns {
		ids[i] = t.ID
	}
	items, err := decodeRows[conversation.Item](r.g, `SELECT body FROM items INDEXED BY items_turn_seq
 WHERE thread_id=? AND turn_id IN ? AND kind IN (?,?,?) ORDER BY seq`,
		thread, ids, conversation.ItemUserMessage, conversation.ItemAgentMessage, conversation.ItemReport)
	return store.Page{Turns: turns, Items: items}, err
}

func (r reader) LookupItem(thread, id string) (conversation.Item, bool, error) {
	rows, err := decodeRows[conversation.Item](r.g, "SELECT body FROM items WHERE thread_id=? AND id=?", thread, id)
	if err != nil || len(rows) == 0 {
		return conversation.Item{}, false, err
	}
	return rows[0], true, nil
}

func (r reader) Attachment(thread, id string) (conversation.Attachment, error) {
	rows, err := decodeRows[conversation.Attachment](r.g, `SELECT json_extract(i.body,'$.Attachments[' || a.slot || ']') AS body
 FROM attachment_refs a JOIN items i ON i.thread_id=a.thread_id AND i.id=a.item_id
 WHERE a.thread_id=? AND a.id=? ORDER BY a.seq DESC LIMIT 1`, thread, id)
	if err != nil {
		return conversation.Attachment{}, err
	}
	if len(rows) == 0 || rows[0].ID != id {
		return conversation.Attachment{}, store.ErrNotFound
	}
	return rows[0], nil
}
