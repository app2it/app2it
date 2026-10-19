-- SCIM 2.0 provisioning (DECISIONS.md D33): the identity provider's view of
-- each user, its groups (no permissions yet), and installation settings
-- such as the hash of the SCIM bearer token.

CREATE TABLE scim_profiles (
    user_id     TEXT PRIMARY KEY REFERENCES users (id),
    user_name   TEXT NOT NULL,
    external_id TEXT NOT NULL DEFAULT '',
    given_name  TEXT NOT NULL DEFAULT '',
    family_name TEXT NOT NULL DEFAULT ''
);

-- SCIM userName is case-insensitive (RFC 7643 caseExact: false).
CREATE UNIQUE INDEX scim_profiles_user_name_idx ON scim_profiles (lower(user_name));

CREATE TABLE scim_groups (
    id           TEXT PRIMARY KEY,
    display_name TEXT NOT NULL UNIQUE,
    external_id  TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL
);

CREATE TABLE scim_group_members (
    group_id TEXT NOT NULL REFERENCES scim_groups (id) ON DELETE CASCADE,
    user_id  TEXT NOT NULL REFERENCES users (id),
    PRIMARY KEY (group_id, user_id)
);

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- Provisioning deletes users too, so deleted_by records an actor ID that is
-- not always a user ("scim").
ALTER TABLE users DROP CONSTRAINT users_deleted_by_fkey;
