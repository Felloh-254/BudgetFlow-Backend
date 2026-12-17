-- 0004 made idempotency_key unique across ALL users twice: with a named index
-- and with an inline UNIQUE on the column. 0008 dropped only the index, so an
-- M-Pesa code could still be recorded by one user only. Both sides of a
-- payment share its code, so the second person's message could never be saved.
-- The per-user index from 0008 (user_id, idempotency_key) stays.
ALTER TABLE transactions_v2 DROP CONSTRAINT IF EXISTS transactions_v2_idempotency_key_key;
