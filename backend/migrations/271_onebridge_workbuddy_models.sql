-- Public launch defaults only. Account IDs, credentials and provider costs
-- are local to each installation and must never be inferred from GPT routes.
CREATE OR REPLACE VIEW ob_workbuddy_chat_models AS
SELECT model_id, model_id AS upstream_model, display_name, family, sort_order,
       'chat/completions'::text AS protocol, ARRAY['workbuddy']::text[] AS tools,
       input_price::numeric(14,2) AS input_price_cny,
       cache_read_price::numeric(14,2) AS cache_read_price_cny,
       output_price::numeric(14,2) AS output_price_cny
FROM (VALUES
    ('gemini-4-neon',       'Gemini 4 Neon',       'Gemini',   710, 3.20, 0.32, 16.00),
    ('gemini-4-hydrogen',   'Gemini 4 Hydrogen',   'Gemini',   720, 1.60, 0.16,  8.00),
    ('deepseek-v4-pro',     'DeepSeek V4 Pro',     'DeepSeek', 810, 4.80, 0.48, 14.40),
    ('deepseek-v4.1-flash', 'DeepSeek V4.1 Flash', 'DeepSeek', 820, 1.20, 0.12,  4.80)
) AS defaults(model_id, display_name, family, sort_order, input_price, cache_read_price, output_price);

-- Stage only on an existing storefront. No implicit publication, no revival
-- of withdrawn identities, and no changes to a live or edited price on replay.
INSERT INTO public_pricing_catalog
    (model_id, display_name, family, sort_order, protocol, tools, input_price_cny,
     cache_read_price_cny, output_price_cny, is_public, pricing_version)
SELECT model_id, display_name, family, sort_order, protocol, tools, input_price_cny,
       cache_read_price_cny, output_price_cny, false, 0
FROM ob_workbuddy_chat_models
WHERE EXISTS (SELECT FROM public_pricing_catalog WHERE status='published')
ON CONFLICT (model_id) DO NOTHING;
