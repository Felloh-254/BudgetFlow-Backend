-- Fuliza belongs to an M-Pesa line. Keep its loan ledger as an internal
-- child account so its debt can be tracked without presenting it as a
-- separate user-owned account.
ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS parent_account_id INTEGER REFERENCES accounts(id) ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS idx_accounts_parent_account_id
    ON accounts(parent_account_id) WHERE parent_account_id IS NOT NULL;

-- A legacy Fuliza balance can be assigned safely when the user has exactly
-- one M-Pesa account. With multiple lines, retain the old unlinked account
-- rather than guessing which wallet incurred the debt.
WITH single_mpesa AS (
    SELECT user_id, MIN(id) AS account_id
    FROM accounts
    WHERE type = 'mobile_money' AND provider = 'mpesa'
    GROUP BY user_id
    HAVING COUNT(*) = 1
)
UPDATE accounts loan
SET parent_account_id = single_mpesa.account_id,
    system_key = 'loan:fuliza:' || single_mpesa.account_id::text
FROM single_mpesa
WHERE loan.user_id = single_mpesa.user_id
  AND loan.type = 'loan'
  AND loan.lender = 'fuliza';
