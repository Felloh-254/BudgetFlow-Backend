-- M-Shwari (like Ziidi and other investments) lives inside an M-Pesa line:
-- it is shown on the M-Pesa card, not as an account of its own. Relink the
-- legacy standalone M-Shwari account when the user has exactly one M-Pesa
-- line; with several lines, keep it as it is rather than guess.
WITH single_mpesa AS (
    SELECT user_id, MIN(id) AS account_id
    FROM accounts
    WHERE type = 'mobile_money' AND provider = 'mpesa'
    GROUP BY user_id
    HAVING COUNT(*) = 1
)
UPDATE accounts inv
SET parent_account_id = single_mpesa.account_id,
    type = 'investment',
    system_key = 'invest:mshwari:' || single_mpesa.account_id::text
FROM single_mpesa
WHERE inv.user_id = single_mpesa.user_id
  AND inv.system_key = 'mshwari'
  AND inv.parent_account_id IS NULL;
