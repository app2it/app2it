-- A branch preview's own database. The row goes when the database is dropped.
CREATE TABLE preview_databases (
    project_id     TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    branch         TEXT NOT NULL,
    id             TEXT NOT NULL,
    engine         TEXT NOT NULL,
    host           TEXT NOT NULL,
    port           INTEGER NOT NULL,
    db_name        TEXT NOT NULL,
    db_user        TEXT NOT NULL,
    connection_url TEXT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (project_id, branch)
);

-- Which database the preview's release uses: '' (none), 'own' or 'production'.
ALTER TABLE previews ADD COLUMN database TEXT NOT NULL DEFAULT '';
