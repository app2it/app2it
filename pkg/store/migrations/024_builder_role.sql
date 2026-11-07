-- The project role "developer" is now "builder" (D96). The old value stays
-- valid in the constraint, so a rollback to an earlier release can still write.
ALTER TABLE project_grants DROP CONSTRAINT IF EXISTS project_grants_role_check;
UPDATE project_grants SET role = 'builder' WHERE role = 'developer';
ALTER TABLE project_grants ADD CONSTRAINT project_grants_role_check
    CHECK (role IN ('viewer', 'builder', 'developer', 'maintainer'));
UPDATE api_tokens SET scope_role = 'builder' WHERE scope_role = 'developer';
