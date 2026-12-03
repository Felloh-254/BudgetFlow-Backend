-- ============================================================
-- Background M-Pesa statement imports.
-- The PDF and its PIN are never stored. Only the parsed rows are kept, and
-- only until the job finishes; afterwards just the counters remain.
-- ============================================================

CREATE TABLE IF NOT EXISTS mpesa_import_jobs (
    id            SERIAL PRIMARY KEY,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account_id    INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    status        TEXT NOT NULL DEFAULT 'queued'
                  CHECK (status IN ('queued', 'running', 'done', 'failed')),
    -- Parsed rows in processing order; NULL once the job has finished.
    messages      JSONB,
    total         INTEGER NOT NULL CHECK (total >= 0),
    processed     INTEGER NOT NULL DEFAULT 0 CHECK (processed >= 0),
    skipped_rows  INTEGER NOT NULL DEFAULT 0,
    posted        INTEGER NOT NULL DEFAULT 0,
    duplicate     INTEGER NOT NULL DEFAULT 0,
    review        INTEGER NOT NULL DEFAULT 0,
    waiting       INTEGER NOT NULL DEFAULT 0,
    ignored       INTEGER NOT NULL DEFAULT 0,
    failed        INTEGER NOT NULL DEFAULT 0,
    retried       INTEGER NOT NULL DEFAULT 0,
    drift         NUMERIC(19, 2),
    error         TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Heartbeat: a running job not touched for a while is picked up again.
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at   TIMESTAMPTZ
);

-- At most one unfinished import per user.
CREATE UNIQUE INDEX IF NOT EXISTS idx_mpesa_import_jobs_one_active
    ON mpesa_import_jobs (user_id) WHERE status IN ('queued', 'running');

CREATE INDEX IF NOT EXISTS idx_mpesa_import_jobs_pickup
    ON mpesa_import_jobs (id) WHERE status IN ('queued', 'running');

CREATE INDEX IF NOT EXISTS idx_mpesa_import_jobs_user
    ON mpesa_import_jobs (user_id, id DESC);
