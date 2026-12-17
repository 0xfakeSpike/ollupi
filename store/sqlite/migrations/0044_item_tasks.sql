-- Only the launching item carries queue state. Its public Task and Reported
-- fields stay in body after the private execution context is retired.
ALTER TABLE items ADD COLUMN task_id TEXT;
ALTER TABLE items ADD COLUMN task_queued_at DATETIME;
ALTER TABLE items ADD COLUMN task_started_at DATETIME;
ALTER TABLE items ADD COLUMN task_caller TEXT;

UPDATE items AS i
SET task_id = t.id, task_queued_at = t.created_at, task_started_at = t.started_at,
    task_caller = json_remove(t.call, '$.Tool', '$.Arguments', '$.Prepared')
FROM tasks AS t
WHERE i.thread_id = t.thread_id AND i.id = t.item_id AND i.turn_id = t.turn_id
  AND i.kind = 'toolCall' AND json_extract(i.body, '$.Task') = t.id
  AND NOT json_extract(i.body, '$.Reported')
  AND EXISTS (SELECT 1 FROM threads WHERE id = t.thread_id AND user_id = t.user_id);

-- Fail the migration transaction rather than dropping an unmatched job.
CREATE TEMP TABLE check_item_tasks (missing INTEGER CHECK (missing = 0));
INSERT INTO check_item_tasks SELECT count(*) FROM tasks AS t
WHERE NOT EXISTS (SELECT 1 FROM items AS i WHERE i.thread_id = t.thread_id
    AND i.id = t.item_id AND i.task_id = t.id);
DROP TABLE check_item_tasks;

CREATE UNIQUE INDEX items_task_id ON items(task_id) WHERE task_id IS NOT NULL;
CREATE INDEX items_task_queue ON items(task_queued_at, task_id) WHERE task_id IS NOT NULL;
DROP TABLE tasks;
