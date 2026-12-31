-- Where a variable goes: 'build', 'app' or 'both'. Existing ones keep going to both.
ALTER TABLE env_vars ADD COLUMN target TEXT NOT NULL DEFAULT 'both' CHECK (target IN ('build', 'app', 'both'));
