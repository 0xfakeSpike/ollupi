CREATE TABLE IF NOT EXISTS workspace_repositories (
  workspace_id text PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
  github_url text NOT NULL CHECK (github_url <> '')
);
