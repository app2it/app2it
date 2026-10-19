-- Scoped tokens and service accounts (DECISIONS.md D37).
ALTER TABLE api_tokens
    ADD COLUMN scope_projects TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN scope_role     TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN is_service BOOLEAN NOT NULL DEFAULT false;
