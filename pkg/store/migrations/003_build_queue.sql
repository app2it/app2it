-- Build queue support: when a worker claimed a deployment, and fast lookup
-- of deployments that are waiting or in progress.

ALTER TABLE deployments ADD COLUMN started_at TIMESTAMPTZ;

CREATE INDEX deployments_active_idx ON deployments (project_id, created_at, id)
    WHERE status IN ('QUEUED', 'BUILDING');
