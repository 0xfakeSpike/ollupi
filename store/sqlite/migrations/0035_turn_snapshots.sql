-- The commit a turn started and ended on, and whether its tree was clean, so
-- a real task can be replayed. hash names the state and is the commit; dir is
-- kept for the old shape but is empty: the repository keeps the content.
CREATE TABLE IF NOT EXISTS turn_snapshots (
  thread_id text NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  turn_id text NOT NULL,
  phase text NOT NULL CHECK (phase IN ('start', 'end')),
  hash text NOT NULL,                    -- the commit (its name)
  head text NOT NULL DEFAULT '',         -- the commit, empty when not a repository
  branch text NOT NULL DEFAULT '',
  dir text NOT NULL,                     -- kept but empty; the repository has the content
  replayable integer NOT NULL DEFAULT 0 CHECK (replayable IN (0, 1)),
  at datetime NOT NULL,
  PRIMARY KEY (thread_id, turn_id, phase)
);

CREATE INDEX IF NOT EXISTS turn_snapshots_turn ON turn_snapshots(thread_id, turn_id);
