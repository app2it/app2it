-- The Web Functions runtime a bundle was built for, so a rollback releases it
-- on the same one. Empty means nodejs24.x, the only runtime before this.
ALTER TABLE deployments ADD COLUMN runtime TEXT NOT NULL DEFAULT '';
