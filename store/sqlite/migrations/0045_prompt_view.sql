-- Sparse lookups for PromptView. Keep the partial predicates in sync with prompt_view.go.
CREATE INDEX IF NOT EXISTS items_checkpoints ON items(thread_id, seq) WHERE kind='contextCompaction';
CREATE INDEX IF NOT EXISTS items_prompt_context ON items(thread_id, turn_id, seq)
WHERE kind IN ('userMessage','memoryContext') OR (kind='toolCall' AND (
    json_extract(body,'$.Approval') IS NOT NULL OR json_extract(body,'$.Client') IS NOT NULL
    OR json_extract(body,'$.Task') <> '' OR json_extract(body,'$.Child') <> ''
    OR json_array_length(body,'$.Result.Artifacts') > 0 OR json_extract(body,'$.Call.Tool')='load_tools'));
CREATE INDEX IF NOT EXISTS responses_calibration ON responses(thread_id,
    coalesce(json_extract(body,'$.Stats.connection'),''), coalesce(json_extract(body,'$.Stats.model'),''),
    json_extract(body,'$.Compaction'), seq)
WHERE json_extract(body,'$.Usage.inputTokens') > 0 AND json_extract(body,'$.Stats.estimatedTokens') > 0;
