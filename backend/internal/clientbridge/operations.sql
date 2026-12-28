-- Revenue is the paid portion of a settled request, excluding credits and
-- deposits. A prepaid request is costed with the immutable quote used at
-- admission. A request billed by the native gateway is costed with the supplier
-- cost recorded with it; the part of its charge that left the account in debt
-- counts as revenue when it is charged, and the debt is listed per account.
WITH clock AS (
    SELECT (now() AT TIME ZONE 'Asia/Shanghai')::date AS today
), bounds AS (
    SELECT today, date_trunc('month',today)::date AS first_day FROM clock
), days AS (
    SELECT generate_series(today-6,today,'1 day')::date AS day FROM bounds
), usage AS (
    SELECT (r.settled_at AT TIME ZONE 'Asia/Shanghai')::date AS day, r.user_id,t.model,
        -(w.held_paid_delta::numeric+w.available_paid_delta) AS paid,
        r.input_tokens::numeric-r.cache_read_tokens-coalesce(r.cache_creation_tokens,0) AS fresh,
        r.cache_read_tokens AS reads,
        coalesce(r.cache_creation_tokens,0) AS writes,
        r.output_tokens AS outputs,
        CASE t.purchase_unit WHEN 'USD' THEN t.exchange_rate WHEN 'CNY' THEN 1 END AS fx,
        t.source_quote AS q,t.rules ? 'pilot_binding' AS pilot,m.cost_units AS matched_cost
    FROM ob_reservations r
    JOIN ob_wallet_entries w ON w.reservation_id=r.id AND w.kind='settle'
    LEFT JOIN ob_route_attempts a ON a.reservation_id=r.id AND a.outcome='completed'
    JOIN ob_tariff_versions t ON t.version=coalesce(a.tariff_version,r.tariff_version)
    LEFT JOIN ob_pilot_matches m ON m.attempt_id=r.attempt_id
    CROSS JOIN bounds
    WHERE r.state='settled' AND r.settled_at >= ((first_day-interval '1 month') AT TIME ZONE 'Asia/Shanghai')
), priced AS (
    -- Missing usage or an unpriced nonzero component must not inflate profit.
    -- 10^8 units per yuan / 10^6 tokens per quote = 100.
    SELECT day,user_id,model,paid,CASE WHEN pilot THEN matched_cost ELSE round(100*fx*(
        CASE WHEN fresh=0 THEN 0 WHEN fresh>0 AND q->>'input_per_million' ~ '^[0-9]{1,12}([.][0-9]{1,12})?$'
             THEN fresh*(q->>'input_per_million')::numeric END +
        CASE WHEN reads=0 THEN 0 WHEN q->>'cache_read_per_million' ~ '^[0-9]{1,12}([.][0-9]{1,12})?$'
             THEN reads*(q->>'cache_read_per_million')::numeric END +
        CASE WHEN writes=0 THEN 0 WHEN q->>'cache_write_per_million' ~ '^[0-9]{1,12}([.][0-9]{1,12})?$'
             THEN writes*(q->>'cache_write_per_million')::numeric END +
        CASE WHEN outputs=0 THEN 0 WHEN q->>'output_per_million' ~ '^[0-9]{1,12}([.][0-9]{1,12})?$'
             THEN outputs*(q->>'output_per_million')::numeric END
    )) END AS cost
    FROM usage
    UNION ALL
    SELECT (n.occurred_at AT TIME ZONE 'Asia/Shanghai')::date,n.user_id,coalesce(n.model,'unknown'),n.paid_units,n.cost_units
    FROM ob_native_usage n CROSS JOIN bounds
    WHERE n.occurred_at >= ((first_day-interval '1 month') AT TIME ZONE 'Asia/Shanghai')
), recent AS (
    SELECT p.* FROM priced p, bounds WHERE day BETWEEN today-6 AND today
), series AS (
    SELECT d.day,coalesce(sum(p.paid),0)::text AS spent_units,
        CASE WHEN count(p.day)=count(p.cost) THEN coalesce(sum(p.cost),0)::text END AS cost_units
    FROM days d LEFT JOIN recent p USING(day) GROUP BY d.day
), models AS (
    SELECT model,count(*) AS calls,sum(paid) AS revenue,
        CASE WHEN count(*)=count(cost) THEN sum(cost) END AS cost
    FROM recent GROUP BY model
), totals AS (
    SELECT coalesce(sum(paid),0) AS revenue,
        CASE WHEN count(*)=count(cost) THEN coalesce(sum(cost),0) END AS cost
    FROM priced,bounds WHERE day BETWEEN first_day AND today
), active AS (
    SELECT count(DISTINCT user_id) AS users, count(DISTINCT user_id) FILTER(WHERE paid>0) AS paying FROM recent
), native_days AS (
    -- What the native gateway charged and what it recorded as the supplier's
    -- cost, by the day of the charge. The cost of a day is unknown while one
    -- of its charges has no usage_logs row.
    SELECT (n.occurred_at AT TIME ZONE 'Asia/Shanghai')::date AS day,count(*) AS requests,
        sum(n.charged_units) AS charged,
        CASE WHEN count(*)=count(n.cost_units) THEN sum(n.cost_units) END AS cost
    FROM ob_native_usage n CROSS JOIN bounds
    WHERE n.occurred_at >= ((today-30)::timestamp AT TIME ZONE 'Asia/Shanghai')
    GROUP BY 1
), extra_days AS (
    -- What those requests used that the recorded cost leaves out.
    SELECT (x.created_at AT TIME ZONE 'Asia/Shanghai')::date AS day,count(*) AS requests,
        sum(x.searches) AS searches,sum(x.code_runs) AS code_runs,sum(x.other_tools) AS other_tools,
        sum(x.side_input_tokens) AS side_input,sum(x.side_output_tokens) AS side_output,
        count(x.inference_geo) AS regional
    FROM ob_native_extras x CROSS JOIN bounds
    WHERE x.created_at >= ((today-30)::timestamp AT TIME ZONE 'Asia/Shanghai')
    GROUP BY 1
)
SELECT jsonb_build_object(
    'revenue_units',revenue::text,'cost_units',cost::text,'gross_profit_units',(revenue-cost)::text,
    'previous_units',(SELECT coalesce(sum(paid),0)::text FROM priced,bounds WHERE day<first_day),
    'active_users',users,'paying_users',paying,
    'daily',(SELECT jsonb_agg(to_jsonb(d) ORDER BY day) FROM series d),
    'models',coalesce((SELECT jsonb_agg(jsonb_build_object('model',model,'calls',calls,
        'revenue_units',revenue::text,'cost_units',cost::text) ORDER BY revenue DESC,model) FROM models),'[]'),
    'reconciliation',coalesce((SELECT jsonb_agg(jsonb_build_object('day',day,
        'requests',coalesce(n.requests,0),'charged_units',coalesce(n.charged,0)::text,
        'cost_units',CASE WHEN n.day IS NULL THEN '0' ELSE n.cost::text END,
        'extra_requests',coalesce(x.requests,0),'searches',coalesce(x.searches,0),
        'code_runs',coalesce(x.code_runs,0),'other_tools',coalesce(x.other_tools,0),
        'side_input_tokens',coalesce(x.side_input,0),'side_output_tokens',coalesce(x.side_output,0),
        'regional_requests',coalesce(x.regional,0)) ORDER BY day DESC)
        FROM native_days n FULL JOIN extra_days x USING(day)),'[]'),
    'arrears_units',(SELECT coalesce(sum(-(available_paid::numeric+available_grant)),0)::text FROM ob_wallets WHERE available_paid::numeric+available_grant<0),
    'arrears',coalesce((SELECT jsonb_agg(to_jsonb(a)) FROM (
        SELECT w.user_id,u.email,(-(available_paid::numeric+available_grant))::text arrears_units,
            (SELECT max(e.occurred_at) FROM ob_wallet_entries e WHERE e.user_id=w.user_id AND e.kind='usage') last_charged_at
        FROM ob_wallets w JOIN users u ON u.id=w.user_id WHERE available_paid::numeric+available_grant<0
        ORDER BY available_paid::numeric+available_grant,w.user_id LIMIT 100) a),'[]'),
    'default_grant_units',(SELECT column_default FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='ob_trial_campaigns' AND column_name='grant_units'),
    'wallets',coalesce((SELECT jsonb_agg(to_jsonb(a)) FROM (
        SELECT w.user_id,u.email,(available_grant+held_grant>0 OR available_paid+held_paid<=500000000) low_balance,
            (available_paid::numeric+available_grant)::text available,(held_paid::numeric+held_grant)::text held,
            (SELECT sum(grant_units)::text FROM ob_trial_grants g WHERE g.user_id=w.user_id) trial
        FROM ob_wallets w JOIN users u ON u.id=w.user_id ORDER BY w.user_id DESC LIMIT 100) a),'[]'),
    'channels',coalesce((SELECT jsonb_agg(to_jsonb(c)) FROM (
        SELECT r.tariff_version,t.tool,t.protocol,t.group_id,t.model,r.enabled,t.effective_at
        FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version ORDER BY t.effective_at DESC LIMIT 100) c),'[]'))
FROM totals,active
