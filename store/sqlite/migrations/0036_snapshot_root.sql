-- The folder a turn actually ran in. A repository workspace keeps its own
-- root empty and the runtime resolves a managed checkout per environment;
-- recording the resolved root lets a replay use the same checkout.
--
-- A side table rather than a column on turn_snapshots: adding a column is not
-- repeatable, and the upgrade tests replay migrations from an older version
-- on a store that already has the current schema.
CREATE TABLE IF NOT EXISTS turn_snapshot_roots (
  thread_id text NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  turn_id   text NOT NULL,
  phase     text NOT NULL CHECK (phase IN ('start', 'end')),
  root      text NOT NULL DEFAULT '',
  PRIMARY KEY (thread_id, turn_id, phase)
);
