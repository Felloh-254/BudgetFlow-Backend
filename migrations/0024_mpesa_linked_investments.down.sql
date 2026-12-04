UPDATE accounts
SET parent_account_id = NULL,
    type = 'bank',
    system_key = 'mshwari'
WHERE system_key LIKE 'invest:mshwari:%';
