-- An app out of service: a holding page at its live address (maintenance), or
-- nothing served and nothing run (disabled). NULL is in service.
ALTER TABLE projects ADD COLUMN maintenance JSONB;
ALTER TABLE projects ADD COLUMN disabled JSONB;
