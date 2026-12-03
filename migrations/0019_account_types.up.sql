-- The accounts.type CHECK was created outside the migrations and only
-- allowed cash/bank/mobile_money/credit, so the app could not create the
-- Fuliza/lender loan accounts (0016) or fundraiser accounts (0018).
ALTER TABLE accounts DROP CONSTRAINT IF EXISTS accounts_type_check;
ALTER TABLE accounts
    ADD CONSTRAINT accounts_type_check
    CHECK (type IN ('cash', 'bank', 'mobile_money', 'credit', 'investment', 'loan', 'fundraiser'));
