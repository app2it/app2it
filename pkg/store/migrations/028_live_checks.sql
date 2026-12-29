-- The newest daily dependency check of each project's live app. tried_* is the
-- last attempt, so that one that failed isn't repeated until the next day.
CREATE TABLE live_checks (
    project_id          TEXT PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
    created_at          TIMESTAMPTZ NOT NULL,
    tried_at            TIMESTAMPTZ NOT NULL,
    tried_deployment_id TEXT NOT NULL,
    problem             TEXT NOT NULL DEFAULT '',
    checked_at          TIMESTAMPTZ,
    deployment_id       TEXT NOT NULL DEFAULT '',
    commit_sha          TEXT NOT NULL DEFAULT '',
    result              TEXT NOT NULL DEFAULT '',
    message             TEXT NOT NULL DEFAULT '',
    findings            JSONB NOT NULL DEFAULT '[]'
);
