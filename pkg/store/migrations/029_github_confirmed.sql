-- Whether the connected repository named the project in its app2it.toml.
-- Connections from before that was required keep working, unconfirmed.
ALTER TABLE projects ADD COLUMN github_confirmed BOOLEAN NOT NULL DEFAULT FALSE;
