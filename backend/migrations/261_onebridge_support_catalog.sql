-- Retain the final state of previously expired keys before removing automatic expiry.
ALTER TABLE ob_device_bindings ALTER COLUMN expires_at DROP NOT NULL;
UPDATE ob_device_bindings SET state = 'expired' WHERE state = 'active' AND expires_at <= now();
UPDATE ob_device_bindings SET expires_at = NULL WHERE state = 'active';

CREATE TABLE ob_console_operator (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    user_id bigint NOT NULL UNIQUE REFERENCES users(id)
);

CREATE TABLE support_sessions (
    session_id uuid PRIMARY KEY,
    user_id bigint UNIQUE REFERENCES users(id),
    visitor_digest bytea UNIQUE,
    visitor_label text NOT NULL,
    email text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','closed')),
    unread_admin_count integer NOT NULL DEFAULT 0 CHECK (unread_admin_count >= 0),
    admin_read_through bigint NOT NULL DEFAULT 0,
    last_message_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((user_id IS NULL) <> (visitor_digest IS NULL))
);
CREATE INDEX support_sessions_recent ON support_sessions(last_message_at DESC, session_id);
CREATE TABLE support_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES support_sessions(session_id),
    sender_role text NOT NULL CHECK (sender_role IN ('user','admin','system')),
    operation_id uuid NOT NULL,
    content text NOT NULL CHECK (char_length(content) BETWEEN 1 AND 2000),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (session_id, sender_role, operation_id)
);
CREATE INDEX support_messages_cursor ON support_messages(session_id, id);

CREATE TABLE ob_catalog_revision (
    singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
    version bigint NOT NULL DEFAULT 0
);
INSERT INTO ob_catalog_revision DEFAULT VALUES;
CREATE TABLE public_pricing_catalog (
    model_id text PRIMARY KEY,
    protocol text NOT NULL,
    tools text[] NOT NULL,
    input_price_cny numeric(14,2) NOT NULL CHECK(input_price_cny >= 0),
    cache_read_price_cny numeric(14,2) NOT NULL CHECK(cache_read_price_cny >= 0),
    output_price_cny numeric(14,2) NOT NULL CHECK(output_price_cny >= 0),
    is_public boolean NOT NULL DEFAULT false,
    pricing_version bigint NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE ob_catalog_publications (
    version bigint PRIMARY KEY,
    published_by bigint NOT NULL REFERENCES users(id),
    published_at timestamptz NOT NULL DEFAULT now(),
    entries jsonb NOT NULL
);
CREATE TRIGGER ob_catalog_publications_immutable BEFORE UPDATE OR DELETE OR TRUNCATE
    ON ob_catalog_publications FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();

-- The route switch remains on the physical route. Each publication freezes a new
-- price snapshot without altering the tariff referenced by an in-flight request.
CREATE TABLE ob_catalog_tariffs (
    base_version text NOT NULL REFERENCES ob_routes(tariff_version),
    pricing_version bigint NOT NULL REFERENCES ob_catalog_publications(version),
    tariff_version text UNIQUE NOT NULL REFERENCES ob_tariff_versions(version),
    PRIMARY KEY(base_version,pricing_version)
);
CREATE VIEW ob_effective_routes AS
    SELECT r.tariff_version AS base_version, COALESCE(p.tariff_version,r.tariff_version) AS tariff_version,
           r.trial_available,r.active_test_allowed,r.enabled
    FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
    JOIN groups g ON g.id=t.group_id
    LEFT JOIN public_pricing_catalog c ON c.model_id=t.model
    LEFT JOIN ob_catalog_tariffs p ON p.base_version=r.tariff_version AND p.pricing_version=c.pricing_version
    WHERE c.model_id IS NULL OR (c.is_public AND p.tariff_version IS NOT NULL) OR (NOT c.is_public AND g.is_exclusive);

CREATE VIEW ob_catalog_candidates AS
    SELECT t.model AS model_id FROM ob_tariff_versions t
    UNION SELECT model_id FROM public_pricing_catalog
    UNION SELECT m FROM groups g CROSS JOIN LATERAL jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(g.model_allowlist->'models')='array' THEN g.model_allowlist->'models' ELSE '[]'::jsonb END) m
        WHERE g.deleted_at IS NULL AND m ~ '^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$';

CREATE VIEW ob_catalog_route_costs AS
    SELECT DISTINCT ON(t.model,t.group_id) t.model,t.group_id,
      CASE WHEN (t.source_quote->>'input_per_million') ~ '^[0-9]{1,12}([.][0-9]{1,12})?$'
        THEN (t.source_quote->>'input_per_million')::numeric * CASE WHEN t.purchase_unit='CNY' THEN 1 ELSE t.exchange_rate END END AS input_cost,
      CASE WHEN (t.source_quote->>'cache_read_per_million') ~ '^[0-9]{1,12}([.][0-9]{1,12})?$'
        THEN (t.source_quote->>'cache_read_per_million')::numeric * CASE WHEN t.purchase_unit='CNY' THEN 1 ELSE t.exchange_rate END END AS cache_cost,
      CASE WHEN (t.source_quote->>'output_per_million') ~ '^[0-9]{1,12}([.][0-9]{1,12})?$'
        THEN (t.source_quote->>'output_per_million')::numeric * CASE WHEN t.purchase_unit='CNY' THEN 1 ELSE t.exchange_rate END END AS output_cost
    FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version JOIN groups g ON g.id=t.group_id
    WHERE r.enabled AND g.status='active' AND g.deleted_at IS NULL AND t.effective_at<=now() AND t.purchase_unit IN('USD','CNY')
    ORDER BY t.model,t.group_id,t.effective_at DESC,t.version;
