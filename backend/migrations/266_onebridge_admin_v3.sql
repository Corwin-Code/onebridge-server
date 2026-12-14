-- Store only a route from a short public allowlist. Never persist query strings.
ALTER TABLE support_sessions ADD COLUMN source_path text NOT NULL DEFAULT ''
    CHECK (source_path IN ('', '/', '/pricing', '/downloads', '/guide', '/privacy', '/terms', 'console'));

-- Import the last reviewed snapshot, never all draft rows. Keep the immutable
-- historical journal for audit. No route, tariff or billing binding is created.
WITH latest AS (
    SELECT items FROM ob_reference_price_publications ORDER BY version DESC LIMIT 1
), prices AS (
    SELECT p.* FROM latest, jsonb_to_recordset(latest.items) AS p(
        model_id text, input_price_cny numeric, cache_read_price_cny numeric, output_price_cny numeric)
), revived AS (
    INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,
        output_price_cny,is_public,pricing_version)
    SELECT model_id,'','{}',input_price_cny,cache_read_price_cny,output_price_cny,true,
        (SELECT version+1 FROM ob_catalog_revision) FROM prices
    ON CONFLICT(model_id) DO UPDATE SET
        input_price_cny=EXCLUDED.input_price_cny, cache_read_price_cny=EXCLUDED.cache_read_price_cny,
        output_price_cny=EXCLUDED.output_price_cny, is_public=true,
        pricing_version=EXCLUDED.pricing_version, updated_at=now()
    WHERE NOT public_pricing_catalog.is_public
    RETURNING model_id,is_public,input_price_cny::text,cache_read_price_cny::text,output_price_cny::text
), bumped AS (
    UPDATE ob_catalog_revision SET version=version+1 WHERE EXISTS (SELECT FROM revived) RETURNING version
)
INSERT INTO ob_catalog_publications(version,published_by,entries)
SELECT version,NULL,(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.model_id) FROM revived r) FROM bumped;
