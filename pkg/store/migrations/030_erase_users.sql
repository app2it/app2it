-- When a deleted user's name, email address and sign-in were erased.
ALTER TABLE users ADD COLUMN erased_at TIMESTAMPTZ;
