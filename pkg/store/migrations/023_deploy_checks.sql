-- Deploy checks (D95). A deployment keeps its own results; the exemption from
-- the sign-in check belongs to the project.
ALTER TABLE deployments
    ADD COLUMN checks JSONB NOT NULL DEFAULT '[]',
    ADD COLUMN checks_override TEXT NOT NULL DEFAULT '';
ALTER TABLE projects
    ADD COLUMN public_allowed BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN public_reason TEXT NOT NULL DEFAULT '';
