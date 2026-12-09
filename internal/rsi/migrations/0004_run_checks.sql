-- The checks a replay ran, and what they said. Existing rows are unchecked.
ALTER TABLE replay_runs ADD COLUMN checks text NOT NULL DEFAULT '[]';
ALTER TABLE replay_runs ADD COLUMN checked integer NOT NULL DEFAULT 0;
ALTER TABLE replay_runs ADD COLUMN passed integer NOT NULL DEFAULT 0;
ALTER TABLE replay_runs ADD COLUMN score real NOT NULL DEFAULT 0;
