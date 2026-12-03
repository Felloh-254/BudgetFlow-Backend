ALTER TABLE mpesa_rules DROP CONSTRAINT IF EXISTS mpesa_rules_action_check;
ALTER TABLE mpesa_rules
    ADD CONSTRAINT mpesa_rules_action_check
    CHECK (action IN ('categorize', 'transfer', 'account_movement', 'review', 'ignore'));
