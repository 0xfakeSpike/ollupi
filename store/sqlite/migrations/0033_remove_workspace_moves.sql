-- Only the previous engine and its sandbox can tell which side of an
-- interrupted rename contains the files. Keep both paths until it settles.
CREATE TEMP TABLE pending_workspace_upgrade (
  pending integer CONSTRAINT "restart the previous Ollupi engine to finish the interrupted workspace move before upgrading" CHECK (pending = 0)
);
INSERT INTO pending_workspace_upgrade SELECT 1 FROM workspaces WHERE moving_to <> '' LIMIT 1;
DROP TABLE pending_workspace_upgrade;

DROP INDEX workspaces_moving;
ALTER TABLE workspaces DROP COLUMN moving_to;
