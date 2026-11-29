-- ============================================================
-- M-Pesa SMS ingest, loan accounts and balance drift.
-- Storage-conscious: raw SMS text is never stored. Only parsed fields of
-- items awaiting review are kept, and they are deleted once handled.
-- ============================================================

-- Where a transaction came from, and the M-Pesa code it belongs to.
ALTER TABLE transactions_v2
    ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'manual'
        CHECK (source IN ('manual', 'sms', 'csv', 'daraja', 'recurring')),
    ADD COLUMN IF NOT EXISTS external_ref TEXT;

CREATE INDEX IF NOT EXISTS idx_transactions_v2_user_external_ref
    ON transactions_v2 (user_id, external_ref) WHERE external_ref IS NOT NULL;

-- Loan accounts (Fuliza, Tala, ...) carry a lender key; accounts the app
-- creates on the user's behalf (Fuliza, M-Shwari) carry a system_key so they
-- are found again instead of duplicated.
ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS lender TEXT,
    ADD COLUMN IF NOT EXISTS system_key TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS idx_accounts_user_system_key
    ON accounts (user_id, system_key) WHERE system_key IS NOT NULL;

-- Loan balances are negative (money owed). Everything else stays >= 0.
-- reported_* hold the latest balance the provider told us (SMS), used to
-- flag drift between the app and reality. Only the latest value is kept.
ALTER TABLE account_balances
    ADD COLUMN IF NOT EXISTS allow_negative BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS reported_balance NUMERIC(19, 2),
    ADD COLUMN IF NOT EXISTS reported_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS reported_ref TEXT;

ALTER TABLE account_balances DROP CONSTRAINT IF EXISTS account_balances_nonnegative_check;
ALTER TABLE account_balances
    ADD CONSTRAINT account_balances_nonnegative_check
    CHECK (balance >= 0 OR allow_negative) NOT VALID;

-- When true, every parsed SMS waits in the review inbox unless a saved rule
-- covers it. When false (default) parsed messages post automatically.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS mpesa_review_all BOOLEAN NOT NULL DEFAULT false;

-- "Remember this": how to treat a counterparty in future.
CREATE TABLE IF NOT EXISTS mpesa_rules (
    id                SERIAL PRIMARY KEY,
    user_id           INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    match_kind        TEXT NOT NULL CHECK (match_kind IN ('counterparty', 'paybill_account')),
    match_value       TEXT NOT NULL,          -- upper-cased name, or NAME|ACCOUNT
    action            TEXT NOT NULL DEFAULT 'categorize'
                      CHECK (action IN ('categorize', 'transfer', 'review', 'ignore')),
    category          TEXT,
    title             TEXT,
    target_account_id INTEGER REFERENCES accounts(id) ON DELETE CASCADE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, match_kind, match_value)
);

-- Parsed messages waiting for the user (review) or for an earlier message
-- to arrive first (waiting). Deleted as soon as they are posted or dismissed.
CREATE TABLE IF NOT EXISTS mpesa_pending (
    id          SERIAL PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account_id  INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    code        TEXT NOT NULL,
    kind        TEXT NOT NULL,
    reason      TEXT NOT NULL CHECK (reason IN ('review', 'waiting')),
    detail      TEXT NOT NULL DEFAULT '',
    message     JSONB NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, code, kind)
);

CREATE INDEX IF NOT EXISTS idx_mpesa_pending_user ON mpesa_pending (user_id, occurred_at);
