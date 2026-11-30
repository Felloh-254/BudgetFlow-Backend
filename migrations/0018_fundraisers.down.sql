DROP TABLE IF EXISTS fundraiser_expenses;
DROP TABLE IF EXISTS fundraiser_contributions;
DROP INDEX IF EXISTS idx_transactions_v2_fundraiser;
ALTER TABLE transactions_v2 DROP COLUMN IF EXISTS fundraiser_id;
DROP TABLE IF EXISTS fundraiser_pledges;
DROP TABLE IF EXISTS fundraiser_members;
DROP TABLE IF EXISTS fundraisers;
-- Fundraiser ledger accounts are left in place (they hold ledger history).
