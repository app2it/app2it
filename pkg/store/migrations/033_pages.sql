-- A page is a project whose content is one HTML file in S3, not an app.
ALTER TABLE projects ADD COLUMN kind TEXT NOT NULL DEFAULT 'app' CHECK (kind IN ('app', 'page'));

-- Pages each member may own, counted apart from projects.
ALTER TABLE quota_defaults ADD COLUMN user_pages INTEGER NOT NULL DEFAULT 100 CHECK (user_pages >= 0);
ALTER TABLE org_quotas ADD COLUMN ceiling_user_pages INTEGER CHECK (ceiling_user_pages >= 0);
ALTER TABLE org_quotas ADD COLUMN limit_user_pages INTEGER CHECK (limit_user_pages >= 0);
