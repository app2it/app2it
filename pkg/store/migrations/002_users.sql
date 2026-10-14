-- Developer accounts, personal API tokens, and project ownership.

CREATE TABLE users (
    id         TEXT PRIMARY KEY,
    email      TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    is_admin   BOOLEAN NOT NULL,
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE api_tokens (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    prefix       TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    created_at   TIMESTAMPTZ NOT NULL,
    last_used_at TIMESTAMPTZ
);

CREATE INDEX api_tokens_user_idx ON api_tokens (user_id, created_at, id);

-- NULL for projects created before authentication existed.
ALTER TABLE projects ADD COLUMN owner_id TEXT REFERENCES users (id);
CREATE INDEX projects_owner_idx ON projects (owner_id, created_at, id);
