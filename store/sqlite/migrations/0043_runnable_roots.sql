CREATE INDEX IF NOT EXISTS threads_runnable_roots
    ON threads(parent_id IS NOT NULL, runnable_since, id)
    WHERE runnable_since IS NOT NULL;
