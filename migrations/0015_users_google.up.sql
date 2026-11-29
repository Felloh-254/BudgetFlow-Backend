-- Google sign-in: link a user to their stable Google account id ("sub").
-- Google-only users get an empty password_hash, which never matches bcrypt,
-- so password login stays impossible for them until they set one.
ALTER TABLE users ADD COLUMN IF NOT EXISTS google_sub TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_google_sub
    ON users (google_sub) WHERE google_sub IS NOT NULL;
