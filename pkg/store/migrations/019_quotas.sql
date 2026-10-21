-- Quotas (DECISIONS.md D67-D72, D78, D80, D81). -1 means unlimited; NULL in
-- an override means "inherit".
CREATE TABLE quota_defaults (
    singleton      BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    org_projects   INTEGER NOT NULL CHECK (org_projects >= -1),
    user_projects  INTEGER NOT NULL CHECK (user_projects >= 0),
    org_builds     INTEGER NOT NULL CHECK (org_builds >= -1),
    project_builds INTEGER NOT NULL CHECK (project_builds >= 0),
    updated_at     TIMESTAMPTZ NOT NULL
);
INSERT INTO quota_defaults (org_projects, user_projects, org_builds, project_builds, updated_at)
VALUES (100, 10, 5, 2, now());

CREATE TABLE org_quotas (
    org_id                 TEXT PRIMARY KEY REFERENCES organizations (id) ON DELETE CASCADE,
    ceiling_org_projects   INTEGER CHECK (ceiling_org_projects >= -1),
    ceiling_user_projects  INTEGER CHECK (ceiling_user_projects >= 0),
    ceiling_org_builds     INTEGER CHECK (ceiling_org_builds >= -1),
    ceiling_project_builds INTEGER CHECK (ceiling_project_builds >= 0),
    limit_org_projects     INTEGER CHECK (limit_org_projects >= -1),
    limit_user_projects    INTEGER CHECK (limit_user_projects >= 0),
    limit_org_builds       INTEGER CHECK (limit_org_builds >= -1),
    limit_project_builds   INTEGER CHECK (limit_project_builds >= 0),
    updated_at             TIMESTAMPTZ NOT NULL
);

CREATE TABLE quota_members (
    org_id   TEXT NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id  TEXT NOT NULL REFERENCES users (id),
    projects INTEGER NOT NULL CHECK (projects >= 0),
    PRIMARY KEY (org_id, user_id)
);

-- The deployment allowed to release this project: one release at a time
-- (D81). It frees itself once that deployment is no longer DEPLOYING.
ALTER TABLE projects ADD COLUMN release_lock TEXT;
