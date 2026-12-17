-- Point into the item projection rather than duplicating metadata or file data.
-- Keep the newest item and first slot semantics if an attachment ID was reused.
CREATE TABLE IF NOT EXISTS attachment_refs (
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    item_id TEXT NOT NULL,
    slot INTEGER NOT NULL,
    PRIMARY KEY(thread_id, id, seq)
) WITHOUT ROWID;

INSERT INTO attachment_refs(thread_id, id, seq, item_id, slot)
SELECT i.thread_id, json_extract(a.value, '$.id'), i.seq, i.id, min(a.key)
FROM items AS i, json_each(i.body, '$.Attachments') AS a
WHERE a.type = 'object' AND json_extract(a.value, '$.id') IS NOT NULL
GROUP BY i.thread_id, i.id, json_extract(a.value, '$.id')
ON CONFLICT(thread_id, id, seq) DO NOTHING;
