CREATE TABLE radar_items (
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  post_id TEXT NOT NULL,
  data TEXT NOT NULL CHECK(json_valid(data)),
  PRIMARY KEY(user_id, post_id)
);
CREATE INDEX radar_recent ON radar_items(user_id, json_extract(data,'$.seenAt') DESC);
