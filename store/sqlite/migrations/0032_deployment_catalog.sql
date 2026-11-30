-- The catalog copy is committed to deployment.sqlite before this step.
-- Overwrite freed catalog pages, which held model API keys.
PRAGMA main.secure_delete = ON;
DROP TABLE IF EXISTS main.provider_models;
DROP TABLE IF EXISTS main.providers;

-- This is the main database's snapshot witness. The catalog and its own
-- revision both live in deployment.sqlite.
CREATE TABLE IF NOT EXISTS main.catalog_revision (
  id integer PRIMARY KEY CHECK (id = 1),
  seq integer NOT NULL
);
