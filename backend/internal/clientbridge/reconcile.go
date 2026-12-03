package clientbridge

import (
	"context"
	"database/sql"
	"errors"
)

type ChannelWork struct {
	Order    string
	Trade    string
	Refund   string
	Fen      int64
	Accepted bool
}

func (s *Store) NextOrderQuery(ctx context.Context) (w ChannelWork, err error) {
	err = s.db.QueryRowContext(ctx, `UPDATE ob_topup_orders SET last_provider_query_at=now() WHERE id=(
   SELECT id FROM ob_topup_orders WHERE state='waiting_confirmation' AND updated_at<now()-interval '30 seconds'
   AND expires_at>now()-interval '7 days' AND (last_provider_query_at IS NULL OR last_provider_query_at<now()-CASE WHEN expires_at>now() THEN interval '30 seconds' ELSE interval '1 hour' END)
   ORDER BY last_provider_query_at NULLS FIRST,updated_at LIMIT 1 FOR UPDATE SKIP LOCKED)
   RETURNING id,amount_fen`).Scan(&w.Order, &w.Fen)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}
func (s *Store) NextRefund(ctx context.Context) (w ChannelWork, err error) {
	err = s.db.QueryRowContext(ctx, `WITH work AS (SELECT id FROM ob_refunds WHERE state='reserved' AND next_attempt_at<=now() ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE ob_refunds r SET next_attempt_at=now()+interval '1 minute' FROM work,ob_topup_orders o WHERE r.id=work.id AND r.order_id=o.id RETURNING r.id,r.order_id,o.trade_id,r.amount_fen,r.request_accepted`).Scan(&w.Refund, &w.Order, &w.Trade, &w.Fen, &w.Accepted)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}
func (s *Store) RefundAccepted(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE ob_refunds SET request_accepted=true WHERE id=$1 AND state='reserved'", id)
	return err
}
