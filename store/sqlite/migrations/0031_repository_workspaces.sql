-- A project can be checked out in any of its owner's environments. Saved
-- project folders become the original checkout; new projects need no path.
CREATE TABLE workspaces_next (
  id text PRIMARY KEY,
  user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  environment_id text REFERENCES environments(id) ON DELETE RESTRICT,
  name text NOT NULL,
  root text NOT NULL,
  settings text NOT NULL DEFAULT '{}' CHECK (json_valid(settings)),
  created_at datetime NOT NULL,
  updated_at datetime NOT NULL,
  archived_at datetime,
  instructions text NOT NULL DEFAULT '',
  providers text NOT NULL DEFAULT '{}' CHECK (json_valid(providers)),
  kind text NOT NULL DEFAULT 'project',
  moving_to text NOT NULL DEFAULT ''
);
INSERT INTO workspaces_next(id, user_id, environment_id, name, root, settings,
  created_at, updated_at, archived_at, instructions, providers, kind, moving_to)
  SELECT id, user_id, environment_id, name, root, settings, created_at, updated_at,
    archived_at, instructions, providers, kind, moving_to FROM workspaces;
DROP TABLE workspaces;
ALTER TABLE workspaces_next RENAME TO workspaces;
CREATE UNIQUE INDEX workspaces_root ON workspaces(user_id, environment_id, root)
  WHERE root <> '' OR kind = 'scratch';
CREATE INDEX workspaces_moving ON workspaces(id) WHERE moving_to <> '';

ALTER TABLE threads ADD COLUMN environment_id text REFERENCES environments(id) ON DELETE RESTRICT;
UPDATE threads SET environment_id = (SELECT w.environment_id FROM workspaces w WHERE w.id = threads.workspace_id);
CREATE INDEX threads_environment ON threads(user_id, environment_id);
