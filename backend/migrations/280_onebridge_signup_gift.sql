-- A campaign reached only the accounts listed in ob_trial_eligibility, and
-- nothing but SQL wrote that list. A sign-up campaign has no list: an account
-- created at or after the campaign's starts_at is eligible, and the gateway
-- credits it on the account's first signed-in request. There is at most one.
ALTER TABLE ob_trial_campaigns ADD COLUMN signup BOOLEAN NOT NULL DEFAULT false;
CREATE UNIQUE INDEX ob_trial_signup_campaign ON ob_trial_campaigns(signup) WHERE signup;

-- A campaign without a daily budget grants without a daily limit.
ALTER TABLE ob_trial_campaigns ALTER COLUMN daily_budget_units DROP NOT NULL;
