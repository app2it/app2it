-- Projects connected to a GitHub repository (DECISIONS.md D59).
ALTER TABLE projects
    ADD COLUMN github_repo            TEXT NOT NULL DEFAULT '',
    ADD COLUMN github_installation_id BIGINT NOT NULL DEFAULT 0;
