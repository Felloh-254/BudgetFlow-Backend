UPDATE mpesa_rules SET action = 'review' WHERE action = 'account_movement';
ALTER TABLE mpesa_rules DROP CONSTRAINT IF EXISTS mpesa_rules_action_check;
ALTER TABLE mpesa_rules
    ADD CONSTRAINT mpesa_rules_action_check
    CHECK (action IN ('categorize', 'transfer', 'review', 'ignore'));
