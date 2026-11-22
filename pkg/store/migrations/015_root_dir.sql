-- Monorepos: the subdirectory a project builds from.
ALTER TABLE projects ADD COLUMN root_dir TEXT NOT NULL DEFAULT '';
