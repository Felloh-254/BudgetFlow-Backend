-- Restoring the narrower check fails while loan/investment/fundraiser
-- accounts exist; remove or retype them first.
ALTER TABLE accounts DROP CONSTRAINT IF EXISTS accounts_type_check;
ALTER TABLE accounts
    ADD CONSTRAINT accounts_type_check
    CHECK (type IN ('cash', 'bank', 'mobile_money', 'credit'));
