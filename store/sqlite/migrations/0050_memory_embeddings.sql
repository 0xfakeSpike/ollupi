-- A disposable index. The current model replaces its predecessor on backfill.
CREATE TABLE memory_embeddings (
    memory_id TEXT PRIMARY KEY REFERENCES memories(id) ON DELETE CASCADE,
    model TEXT NOT NULL,
    vector BLOB NOT NULL CHECK (length(vector) > 0 AND length(vector) % 4 = 0)
) WITHOUT ROWID;

CREATE TRIGGER invalidate_memory_embedding
AFTER UPDATE OF topic, text, applies_to, scope, workspace_id, status, updated_at ON memories
BEGIN
    DELETE FROM memory_embeddings WHERE memory_id = NEW.id;
END;
