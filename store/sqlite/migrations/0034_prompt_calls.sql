-- What each model call was sent, kept as the segments it was made of. A
-- segment's text is stored once per thread and a call names the segments in
-- order, so the steps of a turn that share a message cost only its id again.
CREATE TABLE IF NOT EXISTS prompt_segments (
  thread_id text NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  id integer PRIMARY KEY,
  hash text NOT NULL,
  body blob NOT NULL,
  UNIQUE (thread_id, hash)
);

CREATE TABLE IF NOT EXISTS prompt_calls (
  thread_id text NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  call_id text NOT NULL,
  turn_id text NOT NULL,
  at datetime NOT NULL,
  model text NOT NULL,
  tokens integer NOT NULL,
  -- The ids of the system's parts, and of the messages, four bytes each.
  system blob NOT NULL,
  messages blob NOT NULL,
  -- The id of the tool specs, 0 when the call was sent without tools.
  tools integer NOT NULL DEFAULT 0,
  PRIMARY KEY (thread_id, call_id)
);

CREATE INDEX IF NOT EXISTS prompt_calls_turn ON prompt_calls(thread_id, turn_id, at);
