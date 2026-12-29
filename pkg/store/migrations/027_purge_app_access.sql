-- Cleaning up a deleted project used to leave who could use its app behind.
-- Remove those rows for projects that were already cleaned up.
DELETE FROM app_protection    USING projects p WHERE p.id = project_id AND p.cleaned_at IS NOT NULL;
DELETE FROM app_grants        USING projects p WHERE p.id = project_id AND p.cleaned_at IS NOT NULL;
DELETE FROM app_auth_requests USING projects p WHERE p.id = project_id AND p.cleaned_at IS NOT NULL;
