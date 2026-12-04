package clientbridge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type StatementPayment struct {
	Order  string `json:"order_id"`
	Trade  string `json:"provider_trade_no"`
	Refund string `json:"refund_id,omitempty"`
	Fen    int64  `json:"amount_fen"`
}
type StatementUsage struct {
	Receipt string `json:"receipt_id"`
	Input   *int64 `json:"input_tokens"`
	Output  *int64 `json:"output_tokens"`
}
type Statements struct {
	Payments *[]StatementPayment `json:"payments"`
	Usage    *[]StatementUsage   `json:"usage"`
}
type AuditReport struct {
	Day             string   `json:"singapore_day"`
	Wallets         int      `json:"wallets"`
	Held            int      `json:"open_reservations"`
	PaymentEvidence string   `json:"channel_evidence"`
	UsageEvidence   string   `json:"supplier_evidence"`
	Issues          []string `json:"exceptions"`
}

// Reconcile uses one repeatable-read snapshot. Absent statement files retain
// unknown status. Financial identifiers belong only in the operator's report.
func Reconcile(ctx context.Context, db *sql.DB, day string, ext Statements) (r AuditReport, err error) {
	start, e := time.ParseInLocation("2006-01-02", day, time.FixedZone("Singapore", 8*3600))
	if e != nil {
		return r, e
	}
	end := start.AddDate(0, 0, 1)
	r = AuditReport{Day: day, PaymentEvidence: "NOT_PROVIDED", UsageEvidence: "NOT_PROVIDED", Issues: []string{}}
	tx, e := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return r, e
	}
	defer func() { _ = tx.Rollback() }()
	if e = tx.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM ob_wallets),(SELECT count(*) FROM ob_reservations WHERE state IN ('reserved','dispatching','pending_evidence'))").Scan(&r.Wallets, &r.Held); e != nil {
		return r, e
	}
	rows, e := tx.QueryContext(ctx, `SELECT w.user_id FROM ob_wallets w LEFT JOIN ob_wallet_entries l ON l.user_id=w.user_id GROUP BY w.user_id
 HAVING ROW(w.available_paid,w.available_grant,w.held_paid,w.held_grant) IS DISTINCT FROM ROW(COALESCE(sum(l.available_paid_delta),0),COALESCE(sum(l.available_grant_delta),0),COALESCE(sum(l.held_paid_delta),0),COALESCE(sum(l.held_grant_delta),0)) ORDER BY w.user_id`)
	if e != nil {
		return r, e
	}
	for rows.Next() {
		var user int64
		if e = rows.Scan(&user); e != nil {
			_ = rows.Close()
			return r, e
		}
		r.Issues = append(r.Issues, fmt.Sprintf("wallet_ledger_mismatch/%d", user))
	}
	e = errors.Join(rows.Err(), rows.Close())
	if e != nil {
		return r, e
	}
	if ext.Payments != nil {
		r.PaymentEvidence = "COMPARED"
		key := func(p StatementPayment) string { return p.Order + "/" + p.Trade + "/" + p.Refund }
		expected := map[string]int64{}
		for _, p := range *ext.Payments {
			k := key(p)
			if _, dup := expected[k]; dup || p.Order == "" || p.Trade == "" || p.Fen <= 0 {
				return r, fmt.Errorf("duplicate or invalid payment statement row")
			}
			expected[k] = p.Fen
		}
		rows, e = tx.QueryContext(ctx, `SELECT DISTINCT e.order_id,e.payload->>'provider_trade_no',COALESCE(e.payload->>'refund_id',''),(e.payload->>'amount_fen')::bigint,e.completed_at IS NOT NULL FROM ob_payment_events e
    WHERE (e.payload->>'occurred_at')::timestamptz >=$1 AND (e.payload->>'occurred_at')::timestamptz<$2`, start, end)
		if e != nil {
			return r, e
		}
		for rows.Next() {
			var p StatementPayment
			var done bool
			if e = rows.Scan(&p.Order, &p.Trade, &p.Refund, &p.Fen, &done); e != nil {
				_ = rows.Close()
				return r, e
			}
			k := key(p)
			if fen, ok := expected[k]; !ok || fen != p.Fen {
				r.Issues = append(r.Issues, "channel_mismatch/"+k)
			}
			if !done {
				r.Issues = append(r.Issues, "fulfillment_pending/"+k)
			}
			delete(expected, k)
		}
		e = errors.Join(rows.Err(), rows.Close())
		if e != nil {
			return r, e
		}
		for k := range expected {
			r.Issues = append(r.Issues, "missing_channel_event/"+k)
		}
	}
	if ext.Usage != nil {
		r.UsageEvidence = "COMPARED"
		expected := map[string]StatementUsage{}
		for _, u := range *ext.Usage {
			if _, dup := expected[u.Receipt]; dup || u.Receipt == "" || u.Input == nil || u.Output == nil || *u.Input < 0 || *u.Output < 0 {
				return r, fmt.Errorf("incomplete or duplicate supplier statement row")
			}
			expected[u.Receipt] = u
		}
		rows, e = tx.QueryContext(ctx, `SELECT request_id,COALESCE(receipt_ref,''),input_tokens,output_tokens,state,evidence_anomaly FROM ob_reservations WHERE created_at>=$1 AND created_at<$2 AND attempt_id IS NOT NULL`, start, end)
		if e != nil {
			return r, e
		}
		for rows.Next() {
			var request, ref, state string
			var input, output sql.NullInt64
			var anomaly sql.NullString
			if e = rows.Scan(&request, &ref, &input, &output, &state, &anomaly); e != nil {
				_ = rows.Close()
				return r, e
			}
			u, ok := expected[ref]
			if state != "settled" || !ok || !input.Valid || !output.Valid || *u.Input != input.Int64 || *u.Output != output.Int64 || anomaly.Valid {
				r.Issues = append(r.Issues, "supplier_mismatch/"+request)
			}
			delete(expected, ref)
		}
		e = errors.Join(rows.Err(), rows.Close())
		if e != nil {
			return r, e
		}
		for ref := range expected {
			r.Issues = append(r.Issues, "unmatched_supplier_receipt/"+ref)
		}
	}
	return r, tx.Commit()
}
