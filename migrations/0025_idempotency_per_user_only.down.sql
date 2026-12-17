-- Fails if two users have recorded the same key since.
ALTER TABLE transactions_v2 ADD CONSTRAINT transactions_v2_idempotency_key_key UNIQUE (idempotency_key);
