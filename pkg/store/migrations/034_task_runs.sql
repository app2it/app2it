-- Tasks run on a release before visitors reach it.
CREATE TABLE task_runs (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    deployment_id TEXT NOT NULL,
    task          TEXT NOT NULL,
    trigger       TEXT NOT NULL,
    started_at    TIMESTAMPTZ NOT NULL,
    finished_at   TIMESTAMPTZ,
    http_status   INTEGER NOT NULL DEFAULT 0,
    error         TEXT NOT NULL DEFAULT '',
    output        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX task_runs_recent ON task_runs (project_id, started_at DESC);
