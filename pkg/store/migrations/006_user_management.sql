-- User management (DECISIONS.md D31): users are disabled or soft-deleted,
-- never removed, and every admin action lands in an append-only audit log.

ALTER TABLE users
    ADD COLUMN disabled_at   TIMESTAMPTZ,
    ADD COLUMN deleted_at    TIMESTAMPTZ,
    ADD COLUMN deleted_by    TEXT REFERENCES users (id),
    ADD COLUMN delete_reason TEXT NOT NULL DEFAULT '';

-- seq is assigned under an advisory lock, so it has no gaps; each row's hash
-- covers prev_hash (models.AuditEvent.ComputeHash).
CREATE TABLE audit_events (
    seq         BIGINT PRIMARY KEY,
    id          TEXT NOT NULL UNIQUE,
    at          TIMESTAMPTZ NOT NULL,
    actor_id    TEXT NOT NULL,
    actor_email TEXT NOT NULL,
    source      TEXT NOT NULL,
    action      TEXT NOT NULL,
    target_type TEXT NOT NULL,
    target_id   TEXT NOT NULL,
    detail      JSONB NOT NULL DEFAULT '{}',
    prev_hash   TEXT NOT NULL,
    hash        TEXT NOT NULL
);

CREATE INDEX audit_events_target_idx ON audit_events (target_type, target_id, seq);

-- Append-only: the database refuses to change or remove audit events. The
-- hash chain detects tampering by anyone able to bypass this (the owner can
-- drop the triggers); exporting the log (V2 E3) protects against that.
CREATE FUNCTION audit_events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_events is append-only';
END
$$;

CREATE TRIGGER audit_events_no_change BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION audit_events_append_only();
CREATE TRIGGER audit_events_no_truncate BEFORE TRUNCATE ON audit_events
    FOR EACH STATEMENT EXECUTE FUNCTION audit_events_append_only();
