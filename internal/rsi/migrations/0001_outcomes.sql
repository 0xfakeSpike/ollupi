-- The bench's own record of what happened to a turn. It lives in bench.sqlite,
-- not the runtime's store.
CREATE TABLE turn_outcomes (
  turn_id     text PRIMARY KEY,
  thread_id   text NOT NULL,
  user_id     text NOT NULL,
  label       text NOT NULL CHECK (label IN ('accepted', 'corrected', 'failed', 'unknown')),
  confidence  real NOT NULL,
  layer       text NOT NULL DEFAULT 'unknown',
  evidence    text NOT NULL CHECK (json_valid(evidence)),
  labeled_at  datetime NOT NULL
);

CREATE INDEX turn_outcomes_user ON turn_outcomes(user_id, labeled_at);
