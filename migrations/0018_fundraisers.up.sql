-- ============================================================
-- Fundraisers (harambee) accountability.
-- The app never holds money: contributions go to the organizer's own
-- M-Pesa / Paybill / Till / bank. These tables only record and explain it.
-- Every contribution and expense is a ledger transaction against the
-- fundraiser's own account (accounts.type = 'fundraiser').
-- ============================================================

CREATE TABLE IF NOT EXISTS fundraisers (
    id                   SERIAL PRIMARY KEY,
    owner_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account_id           INTEGER NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
    title                TEXT NOT NULL,
    description          TEXT NOT NULL DEFAULT '',
    target_amount        NUMERIC(14, 2) NOT NULL CHECK (target_amount > 0),
    deadline             DATE,
    status               TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'closed')),
    -- Short code people type as the Paybill "account number"; pledges get CODE-N.
    code                 TEXT NOT NULL UNIQUE,
    -- Unguessable slug for the public transparency page (phase 5).
    public_slug          TEXT NOT NULL UNIQUE,
    public_enabled       BOOLEAN NOT NULL DEFAULT false,
    show_contributor_names BOOLEAN NOT NULL DEFAULT true,
    -- Where contributors send money (shown to contributors, not secret).
    collection_method    TEXT NOT NULL DEFAULT 'personal'
                         CHECK (collection_method IN ('paybill', 'till', 'pochi', 'personal', 'bank', 'cash')),
    collection_number    TEXT NOT NULL DEFAULT '',
    collection_account   TEXT NOT NULL DEFAULT '',
    -- When contributions land in the organizer's own M-Pesa, that account
    -- physically holds the fundraiser's money (counted in balance checks).
    held_in_account_id   INTEGER REFERENCES accounts(id) ON DELETE SET NULL,
    -- SMS fallback: which incoming M-Pesa payments on held_in_account_id are
    -- contributions: none, only from pledgers' phones, or all incoming.
    sms_capture          TEXT NOT NULL DEFAULT 'pledgers' CHECK (sms_capture IN ('off', 'pledgers', 'all')),
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_fundraisers_owner ON fundraisers (owner_id);
CREATE INDEX IF NOT EXISTS idx_fundraisers_held_in ON fundraisers (held_in_account_id) WHERE held_in_account_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS fundraiser_members (
    fundraiser_id INTEGER NOT NULL REFERENCES fundraisers(id) ON DELETE CASCADE,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role          TEXT NOT NULL CHECK (role IN ('organizer', 'treasurer')),
    added_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (fundraiser_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_fundraiser_members_user ON fundraiser_members (user_id);

CREATE TABLE IF NOT EXISTS fundraiser_pledges (
    id            SERIAL PRIMARY KEY,
    fundraiser_id INTEGER NOT NULL REFERENCES fundraisers(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    phone         TEXT NOT NULL DEFAULT '',   -- normalised 2547XXXXXXXX
    amount        NUMERIC(14, 2) NOT NULL CHECK (amount > 0),
    ref           TEXT NOT NULL,              -- e.g. HRB7K-12, usable as Paybill account number
    note          TEXT NOT NULL DEFAULT '',
    created_by    INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (fundraiser_id, ref)
);
CREATE INDEX IF NOT EXISTS idx_fundraiser_pledges_phone ON fundraiser_pledges (fundraiser_id, phone);

-- Tag ledger transactions that belong to a fundraiser so personal summaries,
-- budgets and lists leave them out.
ALTER TABLE transactions_v2
    ADD COLUMN IF NOT EXISTS fundraiser_id INTEGER REFERENCES fundraisers(id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS idx_transactions_v2_fundraiser ON transactions_v2 (fundraiser_id) WHERE fundraiser_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS fundraiser_contributions (
    id               SERIAL PRIMARY KEY,
    fundraiser_id    INTEGER NOT NULL REFERENCES fundraisers(id) ON DELETE CASCADE,
    transaction_id   INTEGER NOT NULL UNIQUE REFERENCES transactions_v2(id) ON DELETE CASCADE,
    pledge_id        INTEGER REFERENCES fundraiser_pledges(id) ON DELETE SET NULL,
    match_type       TEXT CHECK (match_type IN ('phone', 'ref', 'manual')),
    amount           NUMERIC(14, 2) NOT NULL CHECK (amount > 0),
    contributor_name TEXT NOT NULL DEFAULT '',
    phone            TEXT NOT NULL DEFAULT '',  -- as received (may be masked)
    method           TEXT NOT NULL CHECK (method IN ('mpesa', 'cash', 'bank', 'other')),
    mpesa_code       TEXT,
    account_ref      TEXT NOT NULL DEFAULT '',
    source           TEXT NOT NULL CHECK (source IN ('manual', 'sms', 'daraja')),
    contributed_at   TIMESTAMPTZ NOT NULL,
    recorded_by      INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (fundraiser_id, mpesa_code)
);
CREATE INDEX IF NOT EXISTS idx_fundraiser_contributions_fund ON fundraiser_contributions (fundraiser_id, contributed_at);

CREATE TABLE IF NOT EXISTS fundraiser_expenses (
    id             SERIAL PRIMARY KEY,
    fundraiser_id  INTEGER NOT NULL REFERENCES fundraisers(id) ON DELETE CASCADE,
    transaction_id INTEGER NOT NULL UNIQUE REFERENCES transactions_v2(id) ON DELETE CASCADE,
    amount         NUMERIC(14, 2) NOT NULL CHECK (amount > 0),
    fee            NUMERIC(14, 2) NOT NULL DEFAULT 0 CHECK (fee >= 0),
    description    TEXT NOT NULL,
    paid_to        TEXT NOT NULL DEFAULT '',
    spent_on       DATE NOT NULL,
    receipt_url    TEXT NOT NULL DEFAULT '',
    notes          TEXT NOT NULL DEFAULT '',
    mpesa_code     TEXT,
    recorded_by    INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_fundraiser_expenses_fund ON fundraiser_expenses (fundraiser_id, spent_on);
