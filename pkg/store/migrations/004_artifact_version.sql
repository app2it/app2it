-- Web Functions load code from a specific S3 object version.
ALTER TABLE deployments ADD COLUMN artifact_version TEXT NOT NULL DEFAULT '';
