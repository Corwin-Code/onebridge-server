-- No seed, no enabled switch and no account provisioning. Amount ceilings
-- are in 10^-8 CNY. Each physical send consumes its FULL approved slot.
ALTER TABLE ob_reservations ADD COLUMN input_bound bigint CHECK(input_bound>0);

CREATE TABLE ob_pilot_campaigns (
    id uuid PRIMARY KEY,
    approval_sha256 text NOT NULL UNIQUE CHECK(approval_sha256 ~ '^[a-f0-9]{64}$'),
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL,
    post_limit integer NOT NULL CHECK(post_limit BETWEEN 1 AND 10000),
    total_units bigint NOT NULL CHECK(total_units>0),
    account_units bigint NOT NULL CHECK(account_units BETWEEN 1 AND total_units),
    five_hour_units bigint NOT NULL CHECK(five_hour_units>0),
    seven_day_units bigint NOT NULL CHECK(seven_day_units>=five_hour_units),
    CHECK(ends_at>starts_at AND ends_at<=starts_at+interval '24 hours')
);

CREATE TABLE ob_pilot_lanes (
    base_version text PRIMARY KEY REFERENCES ob_pilot_routes(base_version),
    campaign_id uuid NOT NULL REFERENCES ob_pilot_campaigns(id),
    post_limit integer NOT NULL CHECK(post_limit BETWEEN 1 AND 10000),
    per_post_units bigint NOT NULL CHECK(per_post_units>0),
    receipt_scale integer NOT NULL CHECK(receipt_scale BETWEEN 0 AND 12)
);

CREATE TABLE ob_pilot_attempts (
    attempt_id uuid PRIMARY KEY REFERENCES ob_reservations(attempt_id),
    reservation_id uuid NOT NULL UNIQUE REFERENCES ob_reservations(id),
    request_id text NOT NULL UNIQUE,
    base_version text NOT NULL REFERENCES ob_pilot_lanes(base_version),
    account_id bigint NOT NULL REFERENCES accounts(id),
    dispatched_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    input_bound bigint NOT NULL CHECK(input_bound>0),
    output_cap bigint NOT NULL CHECK(output_cap>0),
    fingerprint bytea NOT NULL CHECK(octet_length(fingerprint)=32),
    held_units bigint NOT NULL CHECK(held_units>0),
    slot_units bigint NOT NULL CHECK(slot_units>0)
);
CREATE INDEX ob_attempts_account_time ON ob_pilot_attempts(account_id,dispatched_at);
CREATE INDEX ob_attempts_lane ON ob_pilot_attempts(base_version);

CREATE TABLE ob_pilot_transport (
    attempt_id uuid PRIMARY KEY REFERENCES ob_pilot_attempts(attempt_id),
    http_status integer NOT NULL CHECK(http_status=0 OR http_status BETWEEN 100 AND 599),
    request_ref text CHECK(length(request_ref) BETWEEN 1 AND 192),
    received_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE ob_pilot_matches (
    attempt_id uuid PRIMARY KEY REFERENCES ob_pilot_attempts(attempt_id),
    account_id bigint NOT NULL REFERENCES accounts(id),
    statement_id text NOT NULL,
    response_id text NOT NULL,
    statement_digest bytea NOT NULL CHECK(octet_length(statement_digest)=32),
    native_amount numeric NOT NULL CHECK(native_amount>=0),
    cost_units bigint NOT NULL CHECK(cost_units>=0),
    retail_units bigint NOT NULL CHECK(retail_units>=0),
    matched_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(account_id,statement_id),
    UNIQUE(account_id,response_id)
);

CREATE TRIGGER ob_campaign_locked BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_pilot_campaigns
 FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();
CREATE TRIGGER ob_lanes_locked BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_pilot_lanes
 FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();
CREATE TRIGGER ob_attempts_locked BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_pilot_attempts
 FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();
CREATE TRIGGER ob_transport_locked BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_pilot_transport
 FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();
CREATE TRIGGER ob_matches_locked BEFORE UPDATE OR DELETE OR TRUNCATE ON ob_pilot_matches
 FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();

CREATE OR REPLACE VIEW ob_pilot_windows AS
 SELECT l.base_version FROM ob_pilot_lanes l JOIN ob_pilot_campaigns c ON c.id=l.campaign_id
 JOIN ob_pilot_routes v ON v.base_version=l.base_version
 JOIN ob_tariff_versions t ON t.version=v.tariff_version
 JOIN public_pricing_catalog price ON price.model_id=t.model
 WHERE c.starts_at<=now() AND c.ends_at>now()
 AND (t.retail_bands->0->>'input_units_per_million')::numeric=price.input_price_cny*100000000
 AND (t.retail_bands->0->>'cache_read_units_per_million')::numeric=price.cache_read_price_cny*100000000
 AND (t.retail_bands->0->>'output_units_per_million')::numeric=price.output_price_cny*100000000;

-- A single rounding rule is supported: round the per-request sum once in
-- the invoice currency. At admission reserve a ceiling in BOTH currencies.
CREATE FUNCTION ob_pilot_cost(q jsonb, total_input bigint, cached bigint, output_count bigint,
    decimals integer, upper_bound boolean) RETURNS numeric
LANGUAGE SQL IMMUTABLE STRICT AS $$
 WITH price AS (
   SELECT (q->>'input_per_million')::numeric i,(q->>'cache_read_per_million')::numeric r,
          (q->>'output_per_million')::numeric o
 ), amount AS (
   SELECT (CASE WHEN upper_bound THEN total_input*greatest(i,r)
             ELSE (total_input-cached)*i+cached*r END+output_count*o)*0.000001 AS raw FROM price
 )
 SELECT CASE WHEN upper_bound THEN ceil(raw*power(10::numeric,decimals))*power(0.1::numeric,decimals)
             ELSE round(raw,decimals) END FROM amount
$$;
