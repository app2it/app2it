-- Branch previews and verify-before-switch (DECISIONS.md D59).
ALTER TABLE projects ADD COLUMN verify_first BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE deployments
    ADD COLUMN target           TEXT NOT NULL DEFAULT 'live',
    ADD COLUMN revision_id      TEXT NOT NULL DEFAULT '',
    ADD COLUMN cold_response_ms BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN warm_response_ms BIGINT NOT NULL DEFAULT 0;
CREATE TABLE previews (
    project_id       TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    branch           TEXT NOT NULL,
    label            TEXT NOT NULL UNIQUE,
    endpoint         TEXT NOT NULL,
    deployment_id    TEXT NOT NULL DEFAULT '',
    commit_sha       TEXT NOT NULL DEFAULT '',
    url              TEXT NOT NULL DEFAULT '',
    last_push_at     TIMESTAMPTZ NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL,
    remove_requested BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (project_id, branch)
);
