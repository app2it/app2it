-- SCIM provisioning tokens with expiry, rotation overlap and last use
-- (DECISIONS.md D82). Only a SHA-256 hash of each token is stored.
CREATE TABLE scim_tokens (
    id           TEXT PRIMARY KEY,
    hash         TEXT NOT NULL UNIQUE,
    prefix       TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    created_by   TEXT NOT NULL DEFAULT '',
    expires_at   TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ
);

-- Keep a token created before this release working, without an expiry.
INSERT INTO scim_tokens (id, hash, prefix, created_at, created_by)
SELECT 'scimtok_legacy', value, 'appit_scim_', now(), 'before D82'
FROM settings WHERE key = 'scim_token_hash' AND value <> '';
DELETE FROM settings WHERE key = 'scim_token_hash';
