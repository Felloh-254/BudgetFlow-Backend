-- Phones that sync M-Pesa SMS in the background. Each gets a long-lived,
-- revocable token that can ONLY submit M-Pesa messages (it cannot read data).
-- Only a SHA-256 hash of the token is stored.
CREATE TABLE IF NOT EXISTS devices (
    id           SERIAL PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    account_id   INTEGER REFERENCES accounts(id) ON DELETE SET NULL, -- M-Pesa account to post to
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_devices_user ON devices (user_id);
