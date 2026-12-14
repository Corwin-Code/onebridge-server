package clientbridge

import (
	"context"
	"encoding/json"
)

// Reading the user and administrator reports through separate queries keeps the
// authenticated user predicate mandatory on every personal ledger aggregation.
func (s *Store) ConsoleActivity(ctx context.Context, user int64) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `WITH clock AS (SELECT (now() AT TIME ZONE 'Asia/Shanghai')::date AS today),
    days AS (SELECT generate_series(today-6,today,'1 day')::date AS day FROM clock),
    usage AS (SELECT (settled_at AT TIME ZONE 'Asia/Shanghai')::date AS day,captured_units,cache_difference_units,input_tokens,cache_read_tokens
      FROM ob_reservations,clock WHERE user_id=$1 AND state='settled' AND settled_at >= (least(date_trunc('month',today)::date,today-6)::timestamp AT TIME ZONE 'Asia/Shanghai')),
    month AS (SELECT * FROM usage,clock WHERE day>=date_trunc('month',today)::date),
    series AS (SELECT d.day,coalesce(sum(u.captured_units),0)::text spend,
      CASE WHEN count(u.day)=count(u.cache_difference_units) THEN coalesce(sum(u.cache_difference_units),0)::text END savings
      FROM days d LEFT JOIN usage u ON u.day=d.day GROUP BY d.day)
    SELECT jsonb_build_object('request_count',(SELECT count(*) FROM month),'spent_units',(SELECT coalesce(sum(captured_units),0)::text FROM month),
       'savings_units',(SELECT CASE WHEN count(*)=count(cache_difference_units) THEN coalesce(sum(cache_difference_units),0)::text END FROM month),
       'cache_hit_percent',(SELECT CASE WHEN count(*)=count(input_tokens) AND count(*)=count(cache_read_tokens) THEN round(100.0*sum(cache_read_tokens)/nullif(sum(input_tokens),0),1)::text END FROM month),
       'daily',(SELECT jsonb_agg(jsonb_build_object('day',day,'spent_units',spend,'savings_units',savings) ORDER BY day) FROM series))`, user).Scan(&raw)
	return raw, err
}

func (s *Store) ConsoleOperations(ctx context.Context) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `WITH clock AS (SELECT (now() AT TIME ZONE 'Asia/Shanghai')::date AS today),
      days AS (SELECT generate_series(today-6,today,'1 day')::date AS day FROM clock),
      paid AS (SELECT user_id,(occurred_at AT TIME ZONE 'Asia/Shanghai')::date AS day,-(held_paid_delta::numeric+available_paid_delta) units
       FROM ob_wallet_entries,clock WHERE kind='settle' AND occurred_at >= (least(date_trunc('month',today)::date,today-6)::timestamp AT TIME ZONE 'Asia/Shanghai')),
      series AS (SELECT d.day,coalesce(sum(p.units),0)::text units FROM days d LEFT JOIN paid p ON d.day=p.day GROUP BY d.day),
      wallets AS (SELECT w.user_id,u.email,(available_grant+held_grant>0 OR available_paid+held_paid<=500000000) low_balance,(available_paid::numeric+available_grant)::text available,
        (held_paid::numeric+held_grant)::text held,(SELECT sum(grant_units)::text FROM ob_trial_grants g WHERE g.user_id=w.user_id) trial
        FROM ob_wallets w JOIN users u ON u.id=w.user_id ORDER BY w.user_id DESC LIMIT 100),
      channels AS (SELECT r.tariff_version,t.tool,t.protocol,t.group_id,t.model,r.enabled,t.effective_at FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version ORDER BY t.effective_at DESC LIMIT 100)
      SELECT jsonb_build_object('revenue_units',(SELECT coalesce(sum(units),0)::text FROM paid,clock WHERE day>=date_trunc('month',today)::date),
      'active_users',(SELECT count(DISTINCT user_id) FROM ob_reservations,clock WHERE state='settled' AND settled_at >= ((today-6)::timestamp AT TIME ZONE 'Asia/Shanghai')),
      'default_grant_units',(SELECT column_default FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='ob_trial_campaigns' AND column_name='grant_units'),
      'daily',(SELECT jsonb_agg(jsonb_build_object('day',day,'spent_units',units) ORDER BY day) FROM series),
      'wallets',coalesce((SELECT jsonb_agg(to_jsonb(w)) FROM wallets w),'[]'),
      'channels',coalesce((SELECT jsonb_agg(to_jsonb(c)) FROM channels c),'[]'))`).Scan(&raw)
	return raw, err
}
