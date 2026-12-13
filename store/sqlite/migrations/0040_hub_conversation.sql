-- Only top-level hub conversations participate. Keep legacy conversations
-- searchable, without changing their archive status, jobs or pending turns.
ALTER TABLE threads ADD COLUMN hub_current INTEGER CHECK(hub_current IN (0,1));
UPDATE threads SET hub_current = 0
WHERE parent_id IS NULL AND workspace_id IN (SELECT id FROM workspaces WHERE kind = 'hub');
UPDATE threads SET hub_current = 1 WHERE id IN (
  SELECT id FROM (
    SELECT id, row_number() OVER (
      PARTITION BY workspace_id ORDER BY updated_at DESC, created_at DESC, id DESC
    ) AS position
    FROM threads WHERE hub_current = 0 AND archived_at IS NULL
  ) WHERE position = 1
);
CREATE UNIQUE INDEX threads_current_hub ON threads(workspace_id) WHERE hub_current = 1;

-- A first-message retry still belongs to the same conversation after an archive.
CREATE TABLE hub_starts (
  user_id TEXT NOT NULL,
  request_id TEXT NOT NULL,
  thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  PRIMARY KEY(user_id, request_id)
);
CREATE INDEX hub_starts_thread ON hub_starts(thread_id);
