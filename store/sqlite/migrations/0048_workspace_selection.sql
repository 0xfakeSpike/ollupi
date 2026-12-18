-- Only workspaces that designate one conversation have a row. NULL means
-- all previous conversations are historical, including after deleting the
-- current conversation. Ordinary workspaces keep listing every root.
CREATE TABLE workspace_thread_selection (
    workspace_id TEXT PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    thread_id TEXT UNIQUE REFERENCES threads(id) ON DELETE SET NULL
) WITHOUT ROWID;

INSERT INTO workspace_thread_selection(workspace_id, thread_id)
SELECT workspace_id, max(CASE WHEN hub_current = 1 THEN id END)
FROM threads WHERE hub_current IS NOT NULL GROUP BY workspace_id;

DROP INDEX threads_current_hub;
ALTER TABLE threads DROP COLUMN hub_current;
