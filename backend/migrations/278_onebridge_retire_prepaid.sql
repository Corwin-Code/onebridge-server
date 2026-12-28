-- Every tool is billed after use by the native gateway. The path that held a
-- budget before a request and settled it from a receipt is gone, and with it
-- the private routes of the pilot. This removes what only the pilot used.
--
-- The requests that path settled stay where they are. ob_reservations and the
-- tariff versions they were held at are the record of those charges, and the
-- account page, the export and the reports still read them. The wallet keeps
-- its hold columns, which stay at zero from here on.
--
-- This release has nothing that could finish a hold, account for a pilot send
-- or keep a private account away from the scheduler. The migration therefore
-- refuses to run while any of those is outstanding, and leaves the database as
-- it was. The release before this one can finish them.
DO $$
BEGIN
    IF EXISTS (SELECT FROM ob_reservations WHERE state NOT IN ('settled','released'))
        OR EXISTS (SELECT FROM ob_wallets WHERE held_paid<>0 OR held_grant<>0) THEN
        RAISE EXCEPTION 'OneBridge: a prepaid request is still held. Let the previous release settle or release it first';
    END IF;
    IF EXISTS (SELECT FROM ob_pilot_routes) OR EXISTS (SELECT FROM ob_pilot_campaigns) THEN
        RAISE EXCEPTION 'OneBridge: pilot routes or campaigns are on record. Export them before they are dropped';
    END IF;
    IF EXISTS (SELECT FROM accounts WHERE deleted_at IS NULL AND extra @> '{"onebridge_private_only":true}') THEN
        RAISE EXCEPTION 'OneBridge: an account is still marked onebridge_private_only. Remove the account or the mark first: the scheduler no longer skips it';
    END IF;
END $$;

-- No code of this release reads this view or ob_public_catalog_routes. Both
-- stay because the release before this one reads them to admit a request and
-- to list the catalog. What that release did with the pilot tables no longer
-- works against this schema.
CREATE OR REPLACE VIEW ob_effective_routes AS
    SELECT r.tariff_version AS base_version,p.tariff_version,
           r.trial_available,r.active_test_allowed,r.enabled
    FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
    JOIN public_pricing_catalog c ON c.model_id=t.model AND c.status='published'
    JOIN ob_catalog_tariffs p ON p.base_version=r.tariff_version AND p.pricing_version=c.pricing_version
    WHERE EXISTS(SELECT FROM ob_public_catalog_routes o WHERE o.tariff_version=r.tariff_version);

DROP VIEW ob_pilot_windows;
DROP VIEW ob_pilot_candidates;
DROP FUNCTION ob_pilot_cost(jsonb,bigint,bigint,bigint,integer,boolean);
DROP TABLE ob_pilot_matches,ob_pilot_transport,ob_pilot_attempts,ob_pilot_lanes,ob_pilot_campaigns,ob_pilot_routes;
