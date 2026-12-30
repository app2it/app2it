-- Who started a deployment: a user ID, or "github:<login>" for a push to
-- GitHub. Empty for earlier deployments, whose audit events say.
ALTER TABLE deployments ADD COLUMN triggered_by TEXT NOT NULL DEFAULT '';
