-- Scheduled jobs (DECISIONS.md D60).
ALTER TABLE deployments ADD COLUMN jobs JSONB NOT NULL DEFAULT '[]';
CREATE TABLE jobs (
    project_id      TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    schedule        TEXT NOT NULL,
    path            TEXT NOT NULL,
    timeout_seconds INTEGER NOT NULL,
    next_run        TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (project_id, name)
);
CREATE TABLE job_runs (
    id          TEXT PRIMARY KEY,
    project_id  TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    job         TEXT NOT NULL,
    trigger     TEXT NOT NULL,
    started_at  TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ,
    http_status INTEGER NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX job_runs_recent ON job_runs (project_id, started_at DESC);
