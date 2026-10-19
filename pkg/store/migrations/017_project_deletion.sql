-- Project deletion leaves a tombstone (DECISIONS.md D62).
ALTER TABLE projects
    ADD COLUMN deleted_at    TIMESTAMPTZ,
    ADD COLUMN deleted_by    TEXT NOT NULL DEFAULT '',
    ADD COLUMN delete_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN deleted_slug  TEXT NOT NULL DEFAULT '',
    ADD COLUMN cleaned_at    TIMESTAMPTZ;
