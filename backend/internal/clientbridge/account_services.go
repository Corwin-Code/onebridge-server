package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
)

// Net consideration excludes successful refunds. Pending refunds prevent an application
// until the channel has finalized them. The order lock is shared with refund reservation.
const invoiceNet = `o.amount_fen-coalesce((SELECT sum(r.amount_fen) FROM ob_refunds r WHERE r.order_id=o.id AND r.state='succeeded'),0)`
const invoiceUncontested = `o.state IN ('credited','partially_refunded') AND NOT EXISTS
 (SELECT 1 FROM ob_refunds r WHERE r.order_id=o.id AND r.state='reserved')`

func (s *Store) TopupDenominations(ctx context.Context) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(amount_fen::text ORDER BY amount_fen),'[]') FROM (SELECT DISTINCT amount_fen FROM ob_products WHERE enabled) offers`).Scan(&raw)
	return raw, err
}

func (s *Store) BillingOrders(ctx context.Context, user int64) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(b) ORDER BY b.updated_at DESC,b.order_id),'[]') FROM (
    SELECT o.id order_id,o.updated_at,o.amount_fen::text amount_fen,o.state,`+invoiceNet+` net_fen,
    (`+invoiceUncontested+` AND `+invoiceNet+`>=50000) invoice_eligible,
    CASE WHEN d.order_id IS NOT NULL THEN 'issued' WHEN i.order_id IS NOT NULL THEN
      CASE WHEN `+invoiceUncontested+` AND `+invoiceNet+`=i.requested_net_fen THEN 'requested' ELSE 'review' END END invoice_state
    FROM ob_topup_orders o LEFT JOIN ob_invoice_requests i ON i.order_id=o.id
    LEFT JOIN ob_invoice_documents d ON d.order_id=o.id WHERE o.user_id=$1
    ORDER BY o.updated_at DESC,o.id LIMIT 100) b`, user).Scan(&raw)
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
		if !allowed || net < 50000 {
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

// Legacy referral quota has no currency column. Its approved import rate is the
// conversion authority; a wallet created by an initial trial proves no such rate.
func (s *Store) ReferralBalance(ctx context.Context, user int64) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT jsonb_build_object(
   'available_units',CASE WHEN a.aff_quota IS NULL OR a.aff_quota=0 THEN '0' ELSE trunc(a.aff_quota*i.exchange_rate*100000000)::text END,
   'currency_review_required',coalesce(a.aff_quota,0)>0 AND i.user_id IS NULL)
   FROM (SELECT $1::bigint id) u LEFT JOIN user_affiliates a ON a.user_id=u.id LEFT JOIN ob_wallet_imports i ON i.user_id=u.id`, user).Scan(&raw)
	return raw, err
}

func (s *Store) TransferReferral(ctx context.Context, user int64, op string) (string, error) {
	if err := checkIdempotency(op); err != nil {
		return "", err
	}
	var units int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := lockUser(ctx, tx, user); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT credited_units FROM ob_referral_transfers WHERE user_id=$1 AND operation_id=$2`, user, op).Scan(&units)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var amount, rate, currency string
		err = tx.QueryRowContext(ctx, `SELECT aff_quota::text FROM user_affiliates WHERE user_id=$1 AND aff_quota>0 FOR UPDATE`, user).Scan(&amount)
		if errors.Is(err, sql.ErrNoRows) {
			return fault(409, "no_available_commission")
		}
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT source_currency,exchange_rate::text,trunc($2::numeric*exchange_rate*100000000)::bigint FROM ob_wallet_imports WHERE user_id=$1`, user, amount).Scan(&currency, &rate, &units)
		if errors.Is(err, sql.ErrNoRows) {
			return fault(409, "referral_currency_requires_review")
		}
		if err != nil {
			return err
		}
		if units <= 0 {
			return fault(409, "commission_below_wallet_precision")
		}
		var sourceEntry int64
		err = tx.QueryRowContext(ctx, `WITH cleared AS (UPDATE user_affiliates SET aff_quota=0,updated_at=now() WHERE user_id=$1 RETURNING *)
     INSERT INTO user_affiliate_ledger(user_id,action,amount,aff_quota_after,aff_frozen_quota_after,aff_history_quota_after,created_at,updated_at)
     SELECT user_id,'transfer',$2::numeric,0,aff_frozen_quota,aff_history_quota,now(),now() FROM cleared RETURNING id`, user, amount).Scan(&sourceEntry)
		if err != nil {
			return err
		}
		entry, err := credit(ctx, tx, user, "adjustment", "referral/"+op, 0, units)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO ob_referral_transfers(user_id,operation_id,affiliate_entry_id,wallet_entry_id,source_amount,source_currency,exchange_rate,credited_units) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, user, op, sourceEntry, entry, amount, currency, rate, units)
		return err
	})
	return strconv.FormatInt(units, 10), err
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
