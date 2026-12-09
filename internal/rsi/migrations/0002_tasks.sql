-- A task card: the turn before the mistake, the workspace it started from,
-- the user's messages, and the reference state the user ended with.
CREATE TABLE task_cards (
  id             text PRIMARY KEY,
  source_turn    text NOT NULL,
  thread_id      text NOT NULL,
  user_id        text NOT NULL,
  kind           text NOT NULL CHECK (kind IN ('correction', 'regression', 'failure')),
  track          text NOT NULL CHECK (track IN ('execution', 'capability')),
  split          text NOT NULL CHECK (split IN ('train', 'test', 'holdout')),
  initial_turn   text NOT NULL,
  initial_phase  text NOT NULL CHECK (initial_phase IN ('start', 'end')),
  initial_hash   text NOT NULL,
  reference_turn text NOT NULL,
  reference_phase text NOT NULL CHECK (reference_phase IN ('start', 'end')),
  reference_hash text NOT NULL,
  messages       text NOT NULL CHECK (json_valid(messages)),
  checks         text NOT NULL CHECK (json_valid(checks)),
  status         text NOT NULL CHECK (status IN ('draft', 'approved', 'retired')),
  created_at     datetime NOT NULL
);

CREATE INDEX task_cards_user ON task_cards(user_id, created_at);
