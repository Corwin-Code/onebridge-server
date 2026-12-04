-- Previously recorded grants and campaign budgets retain their original face values.
ALTER TABLE ob_trial_campaigns ADD COLUMN grant_units BIGINT NOT NULL DEFAULT 300000000
    CHECK (grant_units IN (300000000, 500000000));
ALTER TABLE ob_trial_campaigns ALTER COLUMN grant_units SET DEFAULT 500000000;
ALTER TABLE ob_trial_grants DROP CONSTRAINT ob_trial_grants_grant_units_check;
ALTER TABLE ob_trial_grants ADD CONSTRAINT ob_trial_grants_grant_units_check
    CHECK (grant_units IN (300000000, 500000000));
