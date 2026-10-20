-- Existing sessions remain NULL and must sign in again for idle expiration.
ALTER TABLE sessions ADD COLUMN last_activity_at timestamptz;
