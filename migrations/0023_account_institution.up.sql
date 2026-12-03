-- Record which institution an account belongs to (KCB, Equity, M-Pesa...).
-- The same number can then be used at two institutions (a KCB account that
-- uses your phone number, and that phone's M-Pesa line) while the same
-- account still cannot be added twice.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS institution TEXT;

UPDATE accounts SET institution = CASE
    WHEN provider IN ('mpesa', 'airtel_money') THEN provider
    WHEN system_key = 'mshwari' THEN 'mshwari'
    WHEN type = 'loan' AND lender IS NOT NULL THEN lender
    WHEN type = 'cash' THEN 'cash'
    WHEN name ~* 'equity' THEN 'equity'
    WHEN name ~* '\mkcb\M|kenya commercial' THEN 'kcb'
    WHEN name ~* 'co-?op' THEN 'coop'
    WHEN name ~* '\mabsa\M' THEN 'absa'
    WHEN name ~* 'stanbic' THEN 'stanbic'
    WHEN name ~* '\mncba\M' THEN 'ncba'
    WHEN name ~* '\mdtb\M|diamond trust' THEN 'dtb'
    WHEN name ~* 'family bank' THEN 'family'
    WHEN name ~* 'i ?& ?m' THEN 'im'
    ELSE NULL
END
WHERE institution IS NULL;

ALTER TABLE accounts DROP CONSTRAINT IF EXISTS accounts_user_account_number_unique;
CREATE UNIQUE INDEX IF NOT EXISTS accounts_user_institution_number_unique
    ON accounts (user_id, COALESCE(institution, ''), account_number)
    WHERE account_number IS NOT NULL;
