-- Rollback reuses an earlier bundle (DECISIONS.md D58).
ALTER TABLE deployments
    ADD COLUMN entry                TEXT NOT NULL DEFAULT '',
    ADD COLUMN source_deployment_id TEXT NOT NULL DEFAULT '';
