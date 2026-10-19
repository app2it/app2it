-- Monorepos: the subdirectory a project builds from (DECISIONS.md D59).
ALTER TABLE projects ADD COLUMN root_dir TEXT NOT NULL DEFAULT '';
