package clientbridge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"github.com/google/uuid"
)

type RefundTicket struct {
	ID    string `json:"refund_request_id"`
	Order string `json:"order_id"`
	Fen   string `json:"amount_cny_fen"`
	State string `json:"state"`
}

func (s *Store) RequestRefund(ctx context.Context, user int64, order, id string, fen int64) (out RefundTicket, err error) {
	if _, e := uuid.Parse(id); e != nil || fen <= 0 {
		return out, fault(422, "invalid_refund")
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var total int64
		var state string
		e := tx.QueryRowContext(ctx, "SELECT amount_fen,state FROM ob_topup_orders WHERE id=$1 AND user_id=$2 FOR UPDATE", order, user).Scan(&total, &state)
		if e != nil {
			return queryError(e)
		}
		read := func() error {
			return tx.QueryRowContext(ctx, "SELECT id,order_id,amount_fen::text,state FROM ob_customer_refund_requests WHERE order_id=$1 AND id=$2", order, id).Scan(&out.ID, &out.Order, &out.Fen, &out.State)
		}
		if e = read(); e == nil {
			if out.Fen != unitsText(fen) {
				return fault(409, "refund_conflict")
			}
			return nil
		} else if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if (state != "credited" && state != "partially_refunded") || fen > total {
			return fault(409, "order_not_refundable")
		}
		r, e := tx.ExecContext(ctx, "INSERT INTO ob_customer_refund_requests(id,order_id,amount_fen,state) VALUES($1,$2,$3,'requested') ON CONFLICT DO NOTHING", id, order, fen)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil {
			return e
		}
		if n == 0 {
			return fault(409, "refund_request_pending")
		}
		return read()
	})
	return
}
func (s *Store) RefundRequests(ctx context.Context) ([]RefundTicket, error) {
	rows, e := s.db.QueryContext(ctx, "SELECT id,order_id,amount_fen::text,state FROM ob_customer_refund_requests WHERE state='requested' ORDER BY created_at,id LIMIT 100")
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	out := []RefundTicket{}
	for rows.Next() {
		var t RefundTicket
		if e = rows.Scan(&t.ID, &t.Order, &t.Fen, &t.State); e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func (s *Store) ReviewRefund(ctx context.Context, id string, approve bool) error {
	if _, e := uuid.Parse(id); e != nil {
		return fault(400, "invalid_request")
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var order, state string
		var fen int64
		e := tx.QueryRowContext(ctx, "SELECT order_id,amount_fen,state FROM ob_customer_refund_requests WHERE id=$1 FOR UPDATE", id).Scan(&order, &fen, &state)
		if e != nil {
			return queryError(e)
		}
		next := "declined"
		if approve {
			next = "accepted"
		}
		if state == next {
			return nil
		}
		if state != "requested" {
			return fault(409, "refund_already_reviewed")
		}
		if approve {
			sum := sha256.Sum256([]byte(id))
			if e = reserveRefund(ctx, tx, order, order+"-refund-"+hex.EncodeToString(sum[:12]), fen); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, "UPDATE ob_customer_refund_requests SET state=$2 WHERE id=$1", id, next)
		return e
	})
}
