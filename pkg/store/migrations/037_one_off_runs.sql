-- The tasks that a release's app2it.toml declares, so they can be run by hand.
ALTER TABLE deployments ADD COLUMN tasks JSONB NOT NULL DEFAULT '[]';
-- Who started a run by hand, and on which branch preview ('' is the live app).
ALTER TABLE task_runs ADD COLUMN started_by TEXT NOT NULL DEFAULT '';
ALTER TABLE task_runs ADD COLUMN branch TEXT NOT NULL DEFAULT '';
-- How much of the start of the answer is no longer in output.
ALTER TABLE task_runs ADD COLUMN output_dropped BIGINT NOT NULL DEFAULT 0;
