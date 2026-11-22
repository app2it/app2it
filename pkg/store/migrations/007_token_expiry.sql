-- Tokens issued by single sign-on expire; personal
-- tokens keep a NULL expiry.
ALTER TABLE api_tokens ADD COLUMN expires_at TIMESTAMPTZ;
