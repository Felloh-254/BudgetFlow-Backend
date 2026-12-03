DROP INDEX IF EXISTS accounts_user_institution_number_unique;
-- Fails if a user now has the same number at two institutions; remove one
-- of those accounts' numbers before rolling back.
ALTER TABLE accounts
    ADD CONSTRAINT accounts_user_account_number_unique UNIQUE (user_id, account_number);
ALTER TABLE accounts DROP COLUMN IF EXISTS institution;
