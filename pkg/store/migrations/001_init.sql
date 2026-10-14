-- Control plane schema: projects and the resources that belong to them.
-- Child rows cascade when a project is deleted.

CREATE TABLE projects (
    id               TEXT PRIMARY KEY,
    slug             TEXT NOT NULL UNIQUE,
    name             TEXT NOT NULL,
    git_repo_path    TEXT NOT NULL,
    default_branch   TEXT NOT NULL,
    database_enabled BOOLEAN NOT NULL,
    manual_deploy    BOOLEAN NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL,
    updated_at       TIMESTAMPTZ NOT NULL
);

CREATE TABLE deployments (
    id              TEXT PRIMARY KEY,
    project_id      TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    commit_sha      TEXT NOT NULL,
    branch          TEXT NOT NULL,
    trigger         TEXT NOT NULL,
    status          TEXT NOT NULL,
    build_log       TEXT NOT NULL,
    s3_artifact_key TEXT NOT NULL,
    function_arn    TEXT NOT NULL,
    deployed_url    TEXT NOT NULL,
    error_message   TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    completed_at    TIMESTAMPTZ
);

CREATE INDEX deployments_project_created_idx ON deployments (project_id, created_at DESC, id DESC);

CREATE TABLE env_vars (
    id         TEXT NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,
    is_secret  BOOLEAN NOT NULL,
    PRIMARY KEY (project_id, key)
);

CREATE TABLE database_resources (
    project_id     TEXT PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
    id             TEXT NOT NULL,
    engine         TEXT NOT NULL,
    host           TEXT NOT NULL,
    port           INTEGER NOT NULL,
    db_name        TEXT NOT NULL,
    db_user        TEXT NOT NULL,
    connection_url TEXT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL
);

CREATE TABLE domain_mappings (
    id                  TEXT PRIMARY KEY,
    project_id          TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    hostname            TEXT NOT NULL UNIQUE,
    status              TEXT NOT NULL,
    acm_certificate_arn TEXT NOT NULL
);

CREATE INDEX domain_mappings_project_idx ON domain_mappings (project_id);
