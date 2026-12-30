-- The reason a project's owner gave when asking to make the app public, until
-- a platform admin answers. Empty: nothing is waiting.
ALTER TABLE projects ADD COLUMN public_request TEXT NOT NULL DEFAULT '';
