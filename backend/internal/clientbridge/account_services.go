package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
)

// Net consideration excludes successful refunds. Pending refunds prevent an application
// until the channel has finalized them. The order lock is shared with refund reservation.
const invoiceMinimumFen = 20000
const invoiceNet = `o.amount_fen-coalesce((SELECT sum(r.amount_fen) FROM ob_refunds r WHERE r.order_id=o.id AND r.state='succeeded'),0)`
const invoiceUncontested = `o.state IN ('credited','partially_refunded') AND NOT EXISTS
 (SELECT 1 FROM ob_refunds r WHERE r.order_id=o.id AND r.state='reserved')`

func (s *Store) TopupDenominations(ctx context.Context) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(amount_fen::text ORDER BY amount_fen),'[]') FROM (SELECT DISTINCT amount_fen FROM ob_products p WHERE `+storefrontSQL+`) offers`).Scan(&raw)
	return raw, err
}

func (s *Store) BillingOrders(ctx context.Context, user int64) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(b) ORDER BY b.updated_at DESC,b.order_id),'[]') FROM (
    SELECT o.id order_id,o.method,o.updated_at,o.amount_fen::text amount_fen,o.state,`+invoiceNet+` net_fen,
    (`+invoiceUncontested+` AND `+invoiceNet+`>=$2) invoice_eligible,
    CASE WHEN d.order_id IS NOT NULL THEN 'issued' WHEN i.order_id IS NOT NULL THEN
      CASE WHEN `+invoiceUncontested+` AND `+invoiceNet+`=i.requested_net_fen THEN 'requested' ELSE 'review' END END invoice_state
    FROM ob_topup_orders o LEFT JOIN ob_invoice_requests i ON i.order_id=o.id
    LEFT JOIN ob_invoice_documents d ON d.order_id=o.id WHERE o.user_id=$1
    ORDER BY o.updated_at DESC,o.id LIMIT 100) b`, user, invoiceMinimumFen).Scan(&raw)
	return raw, err
}

func (s *Store) RequestInvoice(ctx context.Context, user int64, order string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM ob_topup_orders WHERE id=$1 AND user_id=$2 FOR UPDATE`, order, user).Scan(&id); err != nil {
			return queryError(err)
		}
		var net int64
		var allowed bool
		if err := tx.QueryRowContext(ctx, `SELECT `+invoiceNet+`,`+invoiceUncontested+` FROM ob_topup_orders o WHERE id=$1`, id).Scan(&net, &allowed); err != nil {
			return err
		}
		if !allowed || net < invoiceMinimumFen {
			return fault(409, "order_not_eligible_for_online_invoice")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO ob_invoice_requests(order_id,requested_net_fen) VALUES($1,$2) ON CONFLICT(order_id) DO NOTHING`, id, net)
		return err
	})
}

func (s *Store) InvoiceDocument(ctx context.Context, user int64, order string) ([]byte, error) {
	var pdf []byte
	err := s.db.QueryRowContext(ctx, `SELECT d.document_pdf FROM ob_invoice_documents d JOIN ob_topup_orders o ON o.id=d.order_id WHERE o.id=$1 AND o.user_id=$2`, order, user).Scan(&pdf)
	return pdf, queryError(err)
}

// Thresholds are stored in CNY fen. Wallet values use 10⁻⁸ CNY units.
type BalanceAlert struct {
	Enabled      bool  `json:"enabled"`
	ThresholdFen int64 `json:"threshold_fen"`
	Low          bool  `json:"below_threshold"`
}

func (s *Store) BalanceAlert(ctx context.Context, user int64) (BalanceAlert, error) {
	var out BalanceAlert
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(p.enabled,false),coalesce(p.threshold_fen,5000),
       coalesce(p.enabled,false) AND coalesce(w.available_paid+w.available_grant,0)<coalesce(p.threshold_fen,5000)*1000000
       FROM (SELECT $1::bigint id) u LEFT JOIN ob_balance_alert_preferences p ON p.user_id=u.id
       LEFT JOIN ob_wallets w ON w.user_id=u.id`, user).Scan(&out.Enabled, &out.ThresholdFen, &out.Low)
	return out, err
}
func (s *Store) SaveBalanceAlert(ctx context.Context, user int64, enabled bool, fen int64) error {
	if fen < 1 || fen > 99999999999 {
		return fault(400, "invalid_threshold")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO ob_balance_alert_preferences(user_id,enabled,threshold_fen) VALUES($1,$2,$3)
       ON CONFLICT(user_id) DO UPDATE SET enabled=EXCLUDED.enabled,threshold_fen=EXCLUDED.threshold_fen`, user, enabled, fen)
	return err
}
