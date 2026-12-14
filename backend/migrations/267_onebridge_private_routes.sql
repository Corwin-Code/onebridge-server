-- Route metadata is immutable. The operator switch stays on ob_routes.
-- A dedicated account is never a candidate for the ordinary scheduler.
CREATE TABLE ob_pilot_routes (
    base_version text PRIMARY KEY REFERENCES ob_routes(tariff_version),
    tariff_version text NOT NULL UNIQUE REFERENCES ob_catalog_tariffs(tariff_version),
    user_id bigint NOT NULL,
    binding_id uuid NOT NULL,
    account_id bigint NOT NULL REFERENCES accounts(id),
    key_digest bytea NOT NULL CHECK (octet_length(key_digest)=32),
    FOREIGN KEY(user_id,binding_id) REFERENCES ob_device_bindings(user_id,id)
);
CREATE TRIGGER ob_pilot_routes_immutable BEFORE UPDATE OR DELETE OR TRUNCATE
    ON ob_pilot_routes FOR EACH STATEMENT EXECUTE FUNCTION ob_reject_mutation();

-- Migration 236 repairs a renamed or missing allowlist in place. Keep this
-- lookup late-bound so the repair can recreate the column. If absent, the
-- lookup fails rather than treating a missing policy as unrestricted.
CREATE FUNCTION ob_route_allowlist(gid bigint) RETURNS jsonb
LANGUAGE SQL STABLE STRICT AS $$
    SELECT model_allowlist FROM groups WHERE id=gid
$$;

-- Only an exact, non-remapped native account with an explicit HTTPS origin.
CREATE VIEW ob_route_accounts AS
    SELECT g.id AS group_id,a.id AS account_id,a.credentials->>'base_url' AS origin,
        a.schedulable,coalesce(a.extra @> '{"onebridge_private_only":true}',false) AS private_only,
        g.is_exclusive,ob_route_allowlist(g.id) AS model_allowlist,g.platform,a.concurrency
    FROM groups g JOIN account_groups ag ON ag.group_id=g.id JOIN accounts a ON a.id=ag.account_id
    WHERE g.status='active' AND g.deleted_at IS NULL AND g.subscription_type='standard'
      AND g.fallback_group_id IS NULL AND g.fallback_group_id_on_invalid_request IS NULL
      AND NOT g.model_routing_enabled AND a.platform=g.platform AND a.type='apikey'
      AND a.status='active' AND a.deleted_at IS NULL AND a.concurrency>0
      AND a.proxy_id IS NULL AND a.proxy_fallback_origin_id IS NULL
      AND (a.expires_at IS NULL OR a.expires_at>now())
      AND (a.rate_limit_reset_at IS NULL OR a.rate_limit_reset_at<=now())
      AND (a.overload_until IS NULL OR a.overload_until<=now())
      AND (a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until<=now())
      AND jsonb_typeof(a.credentials->'api_key')='string'
      AND btrim(a.credentials->>'api_key')<>''
      AND coalesce(a.credentials->'model_mapping','{}'::jsonb)='{}'::jsonb
      AND a.credentials->>'base_url' ~ '^https://[a-z0-9.-]+[.][a-z]+$';

CREATE VIEW ob_pilot_candidates AS
    SELECT a.group_id,a.account_id,a.origin,u.id AS user_id,b.id AS binding_id,b.tool,
           a.model_allowlist,sha256(convert_to(k.credentials->>'api_key','UTF8')) AS key_digest
    FROM ob_route_accounts a JOIN accounts k ON k.id=a.account_id
    JOIN user_allowed_groups l ON l.group_id=a.group_id JOIN users u ON u.id=l.user_id
    JOIN ob_device_bindings b ON b.user_id=u.id
    WHERE a.is_exclusive AND a.platform='openai' AND a.concurrency=1
      AND a.private_only AND NOT a.schedulable AND u.role='user' AND u.status='active' AND u.deleted_at IS NULL
      AND b.tool IN ('codex_cli','workbuddy') AND b.state='active' AND (b.expires_at IS NULL OR b.expires_at>now())
      AND NOT EXISTS (SELECT FROM api_keys x WHERE x.group_id=a.group_id AND x.deleted_at IS NULL)
      AND NOT EXISTS (SELECT FROM user_allowed_groups x WHERE x.group_id=a.group_id AND x.user_id<>u.id)
      AND NOT EXISTS (SELECT FROM account_groups x WHERE x.group_id=a.group_id AND x.account_id<>a.account_id)
      AND NOT EXISTS (SELECT FROM account_groups x WHERE x.account_id=a.account_id AND x.group_id<>a.group_id);

-- Multi-band tariffs require an explicit per-band review. A flat publication
-- must never rewrite them, a paused route or a private snapshot.
CREATE OR REPLACE VIEW ob_public_catalog_routes AS
    SELECT r.tariff_version,t.model,t.tool,t.protocol,t.group_id
    FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
    JOIN ob_route_accounts a ON a.group_id=t.group_id
      AND a.account_id::text=t.rules->>'verified_account_id' AND a.origin=t.rules->>'verified_origin'
    WHERE r.enabled AND NOT a.is_exclusive AND a.schedulable AND NOT a.private_only
      AND NOT (t.rules ? 'pilot_binding') AND jsonb_array_length(t.retail_bands)=1
      AND ((t.protocol='responses' AND a.platform='openai') OR (t.protocol='messages' AND a.platform='anthropic'))
      AND (NOT coalesce((a.model_allowlist->>'enabled')::boolean,false) OR (a.model_allowlist->'models') ? t.model)
      AND t.effective_at<=now() AND t.purchase_unit IN ('CNY','USD');

-- A pilot needs a second, independently authorized spending window. This
-- migration cannot open one, even if the route flag is toggled manually.
CREATE VIEW ob_pilot_windows AS SELECT base_version FROM ob_pilot_routes WHERE false;

CREATE OR REPLACE VIEW ob_effective_routes AS
    SELECT r.tariff_version AS base_version, COALESCE(p.tariff_version,r.tariff_version) AS tariff_version,
           r.trial_available,r.active_test_allowed,r.enabled
    FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
    JOIN groups g ON g.id=t.group_id
    LEFT JOIN public_pricing_catalog c ON c.model_id=t.model
    LEFT JOIN ob_catalog_tariffs p ON p.base_version=r.tariff_version AND p.pricing_version=c.pricing_version
    WHERE CASE WHEN t.rules ? 'pilot_binding' THEN
        c.is_public AND NOT r.active_test_allowed AND EXISTS (
          SELECT FROM ob_pilot_routes v JOIN ob_pilot_windows w USING(base_version)
          JOIN ob_pilot_candidates a USING(account_id,user_id,binding_id,key_digest)
          WHERE v.base_version=r.tariff_version AND v.tariff_version=p.tariff_version
            AND a.group_id=t.group_id AND a.tool=t.tool AND a.origin=t.rules->>'verified_origin'
            AND a.model_allowlist=jsonb_build_object('enabled',true,'models',jsonb_build_array(t.model)))
      ELSE c.model_id IS NULL OR (c.is_public AND p.tariff_version IS NOT NULL AND
            EXISTS(SELECT FROM ob_public_catalog_routes o WHERE o.tariff_version=r.tariff_version))
           OR (NOT c.is_public AND g.is_exclusive) END;
