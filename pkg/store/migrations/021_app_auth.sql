-- Appit-managed authentication (DECISIONS.md D84, D86). Off for every
-- project until an explicit, audited change turns it on.
CREATE TABLE app_protection (
    project_id   TEXT PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
    protected_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE app_grants (
    project_id   TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    subject_type TEXT NOT NULL CHECK (subject_type IN ('team', 'user')),
    subject_id   TEXT NOT NULL,
    role         TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (project_id, subject_type, subject_id, role)
);

-- Sign-in transactions; only hashes of the state value and code are kept.
CREATE TABLE app_auth_requests (
    id                 TEXT PRIMARY KEY,
    project_id         TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    host               TEXT NOT NULL,
    next               TEXT NOT NULL,
    state_hash         TEXT NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL,
    expires_at         TIMESTAMPTZ NOT NULL,
    user_id            TEXT REFERENCES users (id) ON DELETE CASCADE,
    session_id         TEXT,
    session_expires_at TIMESTAMPTZ,
    code_hash          TEXT UNIQUE,
    code_expires_at    TIMESTAMPTZ
);
CREATE INDEX app_auth_requests_expiry_idx ON app_auth_requests (expires_at);

-- First sign-in of a browser session to a host (audited once).
CREATE TABLE app_signins (
    session_id TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    host       TEXT NOT NULL,
    PRIMARY KEY (session_id, host)
);

-- ES256 signing keys; private_key is encrypted when secrets encryption is on.
CREATE TABLE app_auth_keys (
    id          TEXT PRIMARY KEY,
    private_key TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    active_from TIMESTAMPTZ NOT NULL
);
