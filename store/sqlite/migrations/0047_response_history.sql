-- A committed model response owns its timestamp and turn. Before retiring
-- the log, require a one-to-one match in both directions. A missing timestamp
-- must never move historical usage to the day of the upgrade.
CREATE TABLE responses_new (
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    at DATETIME NOT NULL,
    body TEXT NOT NULL CHECK (json_valid(body)),
    PRIMARY KEY (thread_id, id)
);
INSERT INTO responses_new(thread_id, id, turn_id, seq, at, body)
SELECT r.thread_id, r.id, e.turn_id, r.seq, e.at, r.body
FROM responses r LEFT JOIN entries e
    ON e.thread_id = r.thread_id AND e.seq = r.seq AND e.kind = 'modelResponded'
    AND e.turn_id = json_extract(r.body, '$.Turn')
    AND json_extract(e.body, '$.Response') = r.id;

CREATE TEMP TABLE check_responses (missing INTEGER CHECK (missing = 0));
INSERT INTO check_responses
SELECT (SELECT count(*) FROM entries WHERE kind = 'modelResponded') - (SELECT count(*) FROM responses_new);
DROP TABLE check_responses;

DROP TABLE responses;
ALTER TABLE responses_new RENAME TO responses;
CREATE UNIQUE INDEX responses_thread_seq ON responses(thread_id, seq);
CREATE INDEX responses_turn_seq ON responses(thread_id, turn_id, seq);
CREATE INDEX responses_calibration ON responses(thread_id,
    coalesce(json_extract(body,'$.Stats.connection'),''), coalesce(json_extract(body,'$.Stats.model'),''),
    json_extract(body,'$.Compaction'), seq)
WHERE json_extract(body,'$.Usage.inputTokens') > 0 AND json_extract(body,'$.Stats.estimatedTokens') > 0;

-- Keep the aggregate Usage. Per-response details are assembled on read.
UPDATE turns SET body = json_remove(body, '$.Responses')
WHERE json_type(body, '$.Responses') IS NOT NULL;

-- Preserve pre-upgrade events for the compatibility period. Thread deletion
-- still cascades to this history. No live reader or writer needs it.
DROP INDEX entries_model_responded;
DROP INDEX entries_turn;
ALTER TABLE entries RENAME TO legacy_entries;
