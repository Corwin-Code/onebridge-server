package clientbridge

import (
	"context"
	_ "embed"
	"encoding/json"
)

// Reading the user and administrator reports through separate queries keeps the
// authenticated user predicate mandatory on every personal ledger aggregation.
func (s *Store) ConsoleActivity(ctx context.Context, user int64) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `WITH clock AS (SELECT (now() AT TIME ZONE 'Asia/Shanghai')::date AS today),
    days AS (SELECT generate_series(today-6,today,'1 day')::date AS day FROM clock),
    usage AS (SELECT (settled_at AT TIME ZONE 'Asia/Shanghai')::date AS day,captured_units,cache_difference_units,input_tokens,cache_read_tokens
      FROM ob_reservations,clock WHERE user_id=$1 AND state='settled' AND settled_at >= (least(date_trunc('month',today)::date,today-6)::timestamp AT TIME ZONE 'Asia/Shanghai')
      UNION ALL SELECT (occurred_at AT TIME ZONE 'Asia/Shanghai')::date,charged_units,cache_difference_units,input_tokens,cache_read_tokens
      FROM ob_native_usage,clock WHERE user_id=$1 AND occurred_at >= (least(date_trunc('month',today)::date,today-6)::timestamp AT TIME ZONE 'Asia/Shanghai')),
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

//go:embed operations.sql
var operationsSQL string

func (s *Store) ConsoleOperations(ctx context.Context) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, operationsSQL).Scan(&raw)
	return raw, err
}
