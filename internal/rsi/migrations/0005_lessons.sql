-- A lesson cut from a corrected turn, and the variant columns of the replay
-- that validated it.
CREATE TABLE lessons (
  id           text PRIMARY KEY,
  task_id      text NOT NULL,
  source_turn  text NOT NULL,
  thread_id    text NOT NULL,
  user_id      text NOT NULL,
  workspace_id text NOT NULL DEFAULT '',
  kind         text NOT NULL CHECK (kind IN ('preference', 'decision', 'procedure', 'skill')),
  scope        text NOT NULL CHECK (scope IN ('global', 'workspace')),
  text         text NOT NULL,
  trigger      text NOT NULL DEFAULT '',
  evidence     text NOT NULL CHECK (json_valid(evidence)),
  status       text NOT NULL CHECK (status IN ('candidate', 'active', 'retired')),
  confidence   real NOT NULL DEFAULT 0,
  created_at   datetime NOT NULL,
  applied_at   datetime,
  retired_at   datetime
);

CREATE INDEX lessons_user ON lessons(user_id, created_at);

ALTER TABLE replay_runs ADD COLUMN lesson_id text NOT NULL DEFAULT '';
ALTER TABLE replay_runs ADD COLUMN variant text NOT NULL DEFAULT '';
