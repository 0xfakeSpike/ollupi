-- A lesson's write-back into the user's memory, and the cross-task evidence a
-- person checks before applying it.
ALTER TABLE lessons ADD COLUMN memory_id text NOT NULL DEFAULT '';
ALTER TABLE lessons ADD COLUMN similar_tasks integer NOT NULL DEFAULT 0;
ALTER TABLE lessons ADD COLUMN similar_improved integer NOT NULL DEFAULT 0;
