-- Catalog rows are identities. Re-creating a retired name reuses only the
-- identity, never an old price, route binding or financial record.
ALTER TABLE public_pricing_catalog
    ADD COLUMN display_name text NOT NULL DEFAULT '',
    ADD COLUMN family text NOT NULL DEFAULT '',
    ADD COLUMN sort_order integer NOT NULL DEFAULT 0,
    ADD COLUMN cache_write_price_cny numeric(14,2) NOT NULL DEFAULT 0 CHECK (cache_write_price_cny >= 0),
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN draft jsonb CHECK (jsonb_typeof(draft)='object'),
    ADD COLUMN status text GENERATED ALWAYS AS
        (CASE WHEN is_public AND deleted_at IS NULL THEN 'published' ELSE 'draft' END) STORED;

-- Retire display-only imports. The original publication journal is immutable.
UPDATE public_pricing_catalog p SET is_public=false,deleted_at=now(),updated_at=now()
WHERE p.is_public AND NOT EXISTS (
    SELECT FROM ob_catalog_tariffs b JOIN ob_tariff_versions t ON t.version=b.tariff_version
    WHERE b.pricing_version=p.pricing_version AND t.model=p.model_id
);

CREATE TABLE ob_model_routes (
    model_id text NOT NULL REFERENCES public_pricing_catalog(model_id),
    pricing_version bigint NOT NULL REFERENCES ob_catalog_publications(version),
    group_id bigint NOT NULL REFERENCES groups(id),
    upstream_model text NOT NULL CHECK (upstream_model <> ''),
    priority integer NOT NULL CHECK (priority > 0),
    enabled boolean NOT NULL,
    source_quote jsonb NOT NULL CHECK (jsonb_typeof(source_quote)='object'),
    PRIMARY KEY (model_id, pricing_version, group_id),
    UNIQUE (model_id, pricing_version, priority)
);
CREATE TRIGGER ob_model_routes_immutable BEFORE UPDATE OR DELETE OR TRUNCATE
    ON ob_model_routes FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();

-- One frozen customer price, multiple transport attempts. No request body,
-- session key, credentials or provider error text is persisted here.
CREATE TABLE ob_route_attempts (
    reservation_id uuid NOT NULL REFERENCES ob_reservations(id),
    ordinal integer NOT NULL CHECK (ordinal > 0),
    request_id uuid NOT NULL UNIQUE,
    tariff_version text NOT NULL REFERENCES ob_tariff_versions(version),
    account_id bigint NOT NULL REFERENCES accounts(id),
    body_hash bytea NOT NULL CHECK (octet_length(body_hash)=32),
    started_at timestamptz NOT NULL DEFAULT now(),
    outcome text NOT NULL DEFAULT 'sending' CHECK (outcome IN ('sending','retryable','completed','uncertain','failed')),
    http_status integer,
    UNIQUE (reservation_id,account_id),
    PRIMARY KEY (reservation_id,ordinal)
);
CREATE UNIQUE INDEX ob_route_one_active_send ON ob_route_attempts(reservation_id)
    WHERE outcome <> 'retryable';

-- Active account eligibility is always live, independently of price versions.
CREATE VIEW ob_model_accounts AS
    SELECT m.model_id,m.pricing_version,m.group_id,m.upstream_model,m.priority,
           a.account_id,a.origin,a.concurrency,a.platform
    FROM ob_model_routes m JOIN ob_route_accounts a USING(group_id)
    WHERE m.enabled AND NOT a.is_exclusive AND NOT a.private_only AND a.schedulable
      AND (NOT coalesce((a.model_allowlist->>'enabled')::boolean,false)
           OR (a.model_allowlist->'models') ? m.upstream_model);

CREATE OR REPLACE VIEW ob_public_catalog_routes AS
    SELECT r.tariff_version,t.model,t.tool,t.protocol,t.group_id
    FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
    WHERE r.enabled AND NOT (t.rules ? 'pilot_binding') AND jsonb_array_length(t.retail_bands)=1
      AND t.effective_at<=now() AND t.purchase_unit IN ('CNY','USD')
      AND CASE WHEN t.rules ? 'catalog_version' THEN EXISTS (
          SELECT FROM ob_model_accounts a
          WHERE a.group_id=t.group_id AND a.model_id=t.model
            AND a.pricing_version::text=t.rules->>'catalog_version'
            AND ((t.protocol='responses' AND a.platform='openai') OR (t.protocol='messages' AND a.platform='anthropic'))
      ) ELSE EXISTS (
          SELECT FROM ob_route_accounts a WHERE a.group_id=t.group_id AND NOT a.is_exclusive
            AND a.schedulable AND NOT a.private_only AND a.account_id::text=t.rules->>'verified_account_id'
            AND a.origin=t.rules->>'verified_origin'
            AND ((t.protocol='responses' AND a.platform='openai') OR (t.protocol='messages' AND a.platform='anthropic'))
            AND (NOT coalesce((a.model_allowlist->>'enabled')::boolean,false) OR (a.model_allowlist->'models') ? t.model)
      ) END;

-- Missing, retired or unpublished rows can never fall back to a base tariff.
CREATE OR REPLACE VIEW ob_effective_routes AS
    SELECT r.tariff_version AS base_version,p.tariff_version,
           r.trial_available,r.active_test_allowed,r.enabled
    FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
    JOIN public_pricing_catalog c ON c.model_id=t.model AND c.status='published'
    JOIN ob_catalog_tariffs p ON p.base_version=r.tariff_version AND p.pricing_version=c.pricing_version
    WHERE CASE WHEN t.rules ? 'pilot_binding' THEN
        NOT r.active_test_allowed AND EXISTS (
          SELECT FROM ob_pilot_routes v JOIN ob_pilot_windows w USING(base_version)
          JOIN ob_pilot_candidates a USING(account_id,user_id,binding_id,key_digest)
          WHERE v.base_version=r.tariff_version AND v.tariff_version=p.tariff_version
            AND a.group_id=t.group_id AND a.tool=t.tool AND a.origin=t.rules->>'verified_origin'
            AND a.model_allowlist=jsonb_build_object('enabled',true,'models',jsonb_build_array(t.model)))
      ELSE EXISTS(SELECT FROM ob_public_catalog_routes o WHERE o.tariff_version=r.tariff_version) END;

-- Actual usage can exceed a client hint. Extra settlement consumes only
-- unreserved spendable funds, under the same wallet lock as the release.
ALTER TABLE ob_reservations ADD COLUMN additional_units bigint NOT NULL DEFAULT 0 CHECK (additional_units>=0);
DO $$
DECLARE cap_constraint text;
BEGIN
    SELECT conname INTO STRICT cap_constraint FROM pg_constraint
    WHERE conrelid='ob_reservations'::regclass AND contype='c'
      AND pg_get_constraintdef(oid) LIKE '%captured_units%held_paid%held_grant%';
    EXECUTE format('ALTER TABLE ob_reservations DROP CONSTRAINT %I',cap_constraint);
END $$;
ALTER TABLE ob_reservations ADD CONSTRAINT ob_charge_with_available_balance
    CHECK (captured_units>=0 AND captured_units::numeric<=held_paid::numeric+held_grant+additional_units
           AND (additional_units=0 OR captured_units::numeric=held_paid::numeric+held_grant+additional_units));
