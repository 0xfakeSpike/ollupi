ALTER TABLE memories ADD COLUMN applies_to TEXT NOT NULL DEFAULT '';
ALTER TABLE memories ADD COLUMN keywords TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(keywords));
ALTER TABLE memories ADD COLUMN evidence_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE memories ADD COLUMN verified_preference INTEGER NOT NULL DEFAULT 0;
ALTER TABLE memories ADD COLUMN profile INTEGER NOT NULL DEFAULT 0;
ALTER TABLE memories ADD COLUMN usage_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE memories ADD COLUMN last_used_at DATETIME;

-- A machine-written preference supported exclusively by tool actions is
-- not a statement by the user. Keep the row and its provenance for review.
UPDATE memories SET status = 'retired'
WHERE kind = 'preference' AND status = 'active' AND user_edited = 0
  AND json_array_length(sources) > 0
  AND NOT EXISTS (
    SELECT 1 FROM json_each(memories.sources) s
    LEFT JOIN items i ON i.thread_id = json_extract(s.value, '$.thread')
                     AND i.id = json_extract(s.value, '$.item')
    WHERE i.kind IS NULL OR i.kind <> 'toolCall'
  );
