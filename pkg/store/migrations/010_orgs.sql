-- Organizations, teams and project roles (DECISIONS.md D36). Everything
-- that exists starts in the "default" organization, so access is unchanged:
-- projects keep their owners, and everyone may still create projects.

CREATE TABLE organizations (
    id         TEXT PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL
);
INSERT INTO organizations (id, slug, name, created_at) VALUES ('org_default', 'default', 'Default', now());

CREATE TABLE org_members (
    org_id  TEXT NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users (id),
    role    TEXT NOT NULL CHECK (role IN ('owner', 'member')),
    PRIMARY KEY (org_id, user_id)
);
INSERT INTO org_members (org_id, user_id, role)
    SELECT 'org_default', id, 'member' FROM users WHERE deleted_at IS NULL;

ALTER TABLE projects ADD COLUMN org_id TEXT NOT NULL DEFAULT 'org_default' REFERENCES organizations (id);

CREATE TABLE teams (
    id            TEXT PRIMARY KEY,
    org_id        TEXT NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    slug          TEXT NOT NULL,
    name          TEXT NOT NULL,
    scim_group_id TEXT UNIQUE REFERENCES scim_groups (id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL,
    UNIQUE (org_id, slug)
);

CREATE TABLE team_members (
    team_id TEXT NOT NULL REFERENCES teams (id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users (id),
    PRIMARY KEY (team_id, user_id)
);

CREATE TABLE project_grants (
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    team_id    TEXT NOT NULL REFERENCES teams (id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('viewer', 'developer', 'maintainer')),
    PRIMARY KEY (project_id, team_id)
);
CREATE INDEX project_grants_team_idx ON project_grants (team_id);
