package clientbridge

import (
	"context"
	"database/sql"
	"errors"
)

// ReserveRefund is called before initiating the channel refund. The caller must
// keep the same refund ID while a channel result is unknown.
func (s *Store) ReserveRefund(ctx context.Context, order, id string, fen int64) error {
	return s.transaction(ctx, func(tx *sql.Tx) error { return reserveRefund(ctx, tx, order, id, fen) })
}
func reserveRefund(ctx context.Context, tx *sql.Tx, order, id string, fen int64) error {
	if id == "" || fen <= 0 {
		return fault(422, "invalid_refund")
	}

	var user, amount, paid, granted int64
	var state string
	e := tx.QueryRowContext(ctx, "SELECT user_id,amount_fen,paid_units,grant_units,state FROM ob_topup_orders WHERE id=$1 FOR UPDATE", order).Scan(&user, &amount, &paid, &granted, &state)
	if e != nil {
		return queryError(e)
	}
	var old, oldOrder string
	var oldAmount int64
	e = tx.QueryRowContext(ctx, "SELECT order_id,amount_fen,state FROM ob_refunds WHERE id=$1", id).Scan(&oldOrder, &oldAmount, &old)
	if e == nil {
		if oldOrder == order && oldAmount == fen && old != "failed" {
			return nil
		}
		return fault(409, "refund_conflict")
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if state != "credited" && state != "partially_refunded" {
		return fault(409, "order_not_refundable")
	}
	if fen > amount {
		return fault(409, "refund_exceeds_order")
	}
	// The order's paid credit and its whole grant, the product's own and a
	// coupon's alike, come back in the proportion of the cash returned so far.
	var remaining, units, grant int64
	e = tx.QueryRowContext(ctx, `SELECT ($2::numeric-COALESCE(sum(amount_fen),0))::bigint,
          (round((COALESCE(sum(amount_fen),0)+$3::numeric)*$4::numeric/$2::numeric)-COALESCE(sum(paid_units),0))::bigint,
          (round((COALESCE(sum(amount_fen),0)+$3::numeric)*$5::numeric/$2::numeric)-COALESCE(sum(grant_units),0))::bigint
          FROM ob_refunds WHERE order_id=$1 AND state IN ('reserved','succeeded')`, order, amount, fen, paid, granted).Scan(&remaining, &units, &grant)
	if e != nil {
		return e
	}
	if fen > remaining || units < 0 || grant < 0 {
		return fault(409, "refund_exceeds_order")
	}
	b, e := lockWallet(ctx, tx, user)
	if e != nil {
		return e
	}
	// Requests spend the grant before paid credit, so part of the grant to take
	// back may be gone. The paid balance covers that part: the account pays for
	// the grant it used, and the refund is refused when the balance cannot
	// cover both. A balance in debt covers nothing.
	short := max(grant-b.grant, 0)
	if units+short > b.paid {
		return fault(409, "insufficient_paid_credit")
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO ob_refunds(id,order_id,amount_fen,paid_units,grant_units,grant_from_paid,state) VALUES($1,$2,$3,$4,$5,$6,'reserved')", id, order, fen, units, grant, short)
	if e != nil {
		return e
	}
	_, e = record(ctx, tx, user, "refund-hold/"+id, "refund", nil, delta{paid: -units - short, heldPaid: units + short, grant: short - grant, heldGrant: grant - short})
	return e
}

// ReleaseFailedRefund is reserved for a confirmed channel failure.
func (s *Store) ReleaseFailedRefund(ctx context.Context, order, id string) error {
	return s.finishRefund(ctx, order, id, false)
}
func (s *Store) finishRefund(ctx context.Context, order, id string, success bool) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var user int64
		e := tx.QueryRowContext(ctx, "SELECT user_id FROM ob_topup_orders WHERE id=$1 FOR UPDATE", order).Scan(&user)
		if e != nil {
			return queryError(e)
		}
		var units, grant, short int64
		var state string
		e = tx.QueryRowContext(ctx, "SELECT paid_units,grant_units,grant_from_paid,state FROM ob_refunds WHERE id=$1 AND order_id=$2 FOR UPDATE", id, order).Scan(&units, &grant, &short, &state)
		if e != nil {
			return queryError(e)
		}
		next := "failed"
		// The hold sits in the two buckets as reserveRefund took it from them.
		d := delta{paid: units + short, heldPaid: -units - short, grant: grant - short, heldGrant: short - grant}
		if success {
			next = "succeeded"
			d.paid = 0
			d.grant = 0
			var proved bool
			e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ob_payment_events WHERE order_id=$1 AND payload->>'event_type'='refund.succeeded' AND payload->>'refund_id'=$2)", order, id).Scan(&proved)
			if e != nil {
				return e
			}
			if !proved {
				return fault(409, "awaiting_refund_evidence")
			}
		}
		if state != next {
			if state != "reserved" {
				return fault(409, "refund_conflict")
			}
			if _, e = lockWallet(ctx, tx, user); e != nil {
				return e
			}
			if _, e = record(ctx, tx, user, "refund-terminal/"+id, "refund", nil, d); e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, "UPDATE ob_refunds SET state=$2 WHERE id=$1", id, next); e != nil {
				return e
			}
			if success {
				if e = reverseCommission(ctx, tx, id); e != nil {
					return e
				}
			}
		}
		if success {
			if _, e = tx.ExecContext(ctx, `UPDATE ob_topup_orders SET state=CASE WHEN amount_fen=(SELECT sum(amount_fen) FROM ob_refunds WHERE order_id=$1 AND state='succeeded')
              THEN 'refunded' ELSE 'partially_refunded' END,updated_at=now() WHERE id=$1`, order); e != nil {
				return e
			}
			_, e = tx.ExecContext(ctx, "UPDATE ob_payment_events SET completed_at=COALESCE(completed_at,now()) WHERE order_id=$1 AND payload->>'refund_id'=$2", order, id)
		}
		return e
	})
}
