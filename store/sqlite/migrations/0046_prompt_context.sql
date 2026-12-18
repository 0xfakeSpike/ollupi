-- Replace the broad checkpoint prefix with lookups for the individual
-- kinds of context that can survive compaction. No change to the log.
DROP INDEX IF EXISTS items_prompt_context;
CREATE INDEX IF NOT EXISTS prompt_users ON items(thread_id, turn_id, seq) WHERE kind='userMessage';
CREATE INDEX IF NOT EXISTS prompt_memories ON items(thread_id, seq) WHERE kind='memoryContext';
CREATE INDEX IF NOT EXISTS prompt_devices ON items(thread_id, json_extract(body,'$.Call.Server'), seq)
    WHERE kind='toolCall' AND json_extract(body,'$.Client.Device') IS NOT NULL;
CREATE INDEX IF NOT EXISTS prompt_grants ON items(thread_id)
    WHERE kind='toolCall' AND json_extract(body,'$.Approval.Decision')='acceptForSession';
CREATE INDEX IF NOT EXISTS prompt_artifacts ON items(thread_id, seq)
    WHERE kind='toolCall' AND status='completed' AND json_array_length(body,'$.Result.Artifacts')>0;
CREATE INDEX IF NOT EXISTS prompt_loads ON items(thread_id, seq)
    WHERE kind='toolCall' AND status='completed' AND json_extract(body,'$.Call.Tool')='load_tools';
