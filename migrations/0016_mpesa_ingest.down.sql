DROP TABLE IF EXISTS mpesa_pending;
DROP TABLE IF EXISTS mpesa_rules;
ALTER TABLE users DROP COLUMN IF EXISTS mpesa_review_all;
ALTER TABLE account_balances DROP CONSTRAINT IF EXISTS account_balances_nonnegative_check;
ALTER TABLE account_balances
    ADD CONSTRAINT account_balances_nonnegative_check CHECK (balance >= 0) NOT VALID;
ALTER TABLE account_balances
    DROP COLUMN IF EXISTS reported_ref,
    DROP COLUMN IF EXISTS reported_at,
    DROP COLUMN IF EXISTS reported_balance,
    DROP COLUMN IF EXISTS allow_negative;
DROP INDEX IF EXISTS idx_accounts_user_system_key;
ALTER TABLE accounts DROP COLUMN IF EXISTS system_key, DROP COLUMN IF EXISTS lender;
DROP INDEX IF EXISTS idx_transactions_v2_user_external_ref;
ALTER TABLE transactions_v2 DROP COLUMN IF EXISTS external_ref, DROP COLUMN IF EXISTS source;
