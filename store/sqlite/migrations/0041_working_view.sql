-- Scheduling and execution only need open turns and the last model choice.
CREATE INDEX IF NOT EXISTS turns_order ON turns(thread_id, ord);
CREATE INDEX IF NOT EXISTS turns_last_ended ON turns(thread_id, ord) WHERE ended_seq IS NOT NULL;
CREATE INDEX IF NOT EXISTS items_turn_seq ON items(thread_id, turn_id, seq);
CREATE INDEX IF NOT EXISTS responses_turn_seq ON responses(thread_id, json_extract(body, '$.Turn'), seq);
CREATE INDEX IF NOT EXISTS messages_with_files ON items(thread_id)
    WHERE kind = 'userMessage' AND json_array_length(body, '$.Attachments') > 0;
