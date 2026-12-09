-- One run of an engine against a task card. The RSI prepares the worktree and
-- records the result; the engine owns the model and the sandbox.
CREATE TABLE replay_runs (
  id          text PRIMARY KEY,
  task_id     text NOT NULL,
  engine      text NOT NULL,
  exit_code   integer NOT NULL,
  stdout      text NOT NULL,
  stderr      text NOT NULL,
  diffstat    text NOT NULL,
  started_at  datetime NOT NULL,
  finished_at datetime NOT NULL
);

CREATE INDEX replay_runs_task ON replay_runs(task_id, finished_at);
