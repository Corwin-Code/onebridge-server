package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"strconv"
	"strings"
	"time"
)

// The same allowlist guards product discovery, coupons and creation. Existing
// orders and payment callbacks intentionally do not depend on today's offers.
const storefrontSQL = `p.enabled AND p.amount_fen IN (2500,5000,10000,20000,50000,100000)`

const minimumPaymentFen = 2500

type Product struct {
	ID      string   `json:"product_id"`
	Fen     string   `json:"amount_cny_fen"`
	Units   string   `json:"grant_units"`
	Methods []string `json:"methods"`
}

func (s *Store) Products(ctx context.Context) ([]Product, error) {
	rows, e := s.db.QueryContext(ctx, `SELECT DISTINCT ON (p.amount_fen) p.id,p.amount_fen::text,(p.paid_units+p.grant_units)::text,array_agg(c.method ORDER BY c.method) FROM ob_products p
      CROSS JOIN ob_payment_channels c WHERE c.enabled AND `+storefrontSQL+` GROUP BY p.id ORDER BY p.amount_fen, (p.id = 'cny-' || p.amount_fen/100) DESC, p.id`)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	out := []Product{}
	for rows.Next() {
		var p Product
		if e = rows.Scan(&p.ID, &p.Fen, &p.Units, pq.Array(&p.Methods)); e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type Order struct {
	ID      string    `json:"order_id"`
	State   string    `json:"state"`
	Fen     string    `json:"amount_cny_fen"`
	Units   string    `json:"grant_units"`
	Method  string    `json:"method"`
	Expires time.Time `json:"expires_at"`
	Updated time.Time `json:"updated_at"`
}
type QrOrder struct {
	Order   Order      `json:"order"`
	QR      *string    `json:"qr_payload"`
	Expires *time.Time `json:"qr_expires_at"`
}
type PaymentChannel struct {
	Method, Issuer, Merchant string
	Instance                 int64
}
type OrderIntent struct {
	Order   Order
	Channel PaymentChannel
	QR      *string
	Created bool
}

const orderColumns = `id,CASE WHEN state='waiting_confirmation' AND expires_at<=now() THEN 'expired' WHEN state IN ('credited','partially_refunded') AND EXISTS(SELECT 1 FROM ob_refunds f WHERE f.order_id=ob_topup_orders.id AND f.state='reserved') THEN 'refund_pending' ELSE state END,
      amount_fen::text,(paid_units+grant_units)::text,method,expires_at,updated_at`

func scanOrder(o *Order) []any {
	return []any{&o.ID, &o.State, &o.Fen, &o.Units, &o.Method, &o.Expires, &o.Updated}
}
func (s *Store) Order(ctx context.Context, user int64, id string) (o Order, err error) {
	err = queryError(s.db.QueryRowContext(ctx, "SELECT "+orderColumns+" FROM ob_topup_orders WHERE user_id=$1 AND id=$2", user, id).Scan(scanOrder(&o)...))
	return
}
func (s *Store) CreateOrder(ctx context.Context, user int64, op, product, method string) (out OrderIntent, err error) {
	return s.CreateCouponOrder(ctx, user, op, product, method, "", 0)
}

func (s *Store) CreateCouponOrder(ctx context.Context, user int64, op, product, method, code string, expectedFen int64) (out OrderIntent, err error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code != "" && expectedFen <= 0 {
		return out, fault(422, "quote_required")
	}
	if e := checkIdempotency(op); e != nil {
		return out, e
	}
	if method != "wechat_native" && method != "alipay_qr" {
		return out, fault(422, "unsupported_payment_method")
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		if e := lockUser(ctx, tx, user); e != nil {
			return e
		}
		var oldProduct, oldCoupon string
		load := func() error {
			return tx.QueryRowContext(ctx, "SELECT "+orderColumns+",product_id,issuer,merchant_ref,instance_id,qr_payload,COALESCE((SELECT code FROM promo_codes WHERE id=ob_topup_orders.coupon_id),'') FROM ob_topup_orders WHERE user_id=$1 AND idempotency_key=$2", user, op).Scan(append(scanOrder(&out.Order), &oldProduct, &out.Channel.Issuer, &out.Channel.Merchant, &out.Channel.Instance, &out.QR, &oldCoupon)...)
		}
		e := load()
		if e == nil {
			if product != oldProduct || method != out.Order.Method || oldCoupon != code || (code != "" && out.Order.Fen != strconv.FormatInt(expectedFen, 10)) {
				return fault(409, "idempotency_conflict")
			}
			if out.Order.State == "waiting_confirmation" {
				var current bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM ob_products p WHERE p.id=$1 AND `+storefrontSQL+`)`, product).Scan(&current); err != nil {
					return err
				}
				if !current {
					return fault(422, "product_unavailable")
				}
			}
			out.Channel.Method = method
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e := enroll(ctx, tx, user); e != nil {
			return e
		}
		id := "ob" + strings.ReplaceAll(uuid.NewString(), "-", "")[:30]
		var couponID *int64
		var discountFen int64
		if code != "" {
			quote, err := checkoutQuote(ctx, tx, product, code)
			if err != nil {
				return err
			}
			if quote.PayFen != expectedFen {
				return fault(409, "quote_changed")
			}
			couponID = &quote.id
			discountFen = quote.FaceFen - quote.PayFen
		}
		// Store the exact cash consideration separately from promotional wallet credit.
		r, e := tx.ExecContext(ctx, `INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,
			amount_fen,paid_units,grant_units,coupon_id,coupon_grant_units,state,expires_at)
			SELECT $1,$2,$3,p.id,c.method,c.issuer,c.merchant_ref,c.provider_instance_id,p.amount_fen-$7,
			p.paid_units-d.units,p.grant_units+d.units,$6,d.units,'waiting_confirmation',now()+interval '15 minutes'
			FROM ob_products p JOIN ob_payment_channels c ON c.method=$5
			CROSS JOIN LATERAL (SELECT round(p.paid_units::numeric*$7/p.amount_fen)::bigint units) d
			WHERE p.id=$4 AND `+storefrontSQL+` AND c.enabled AND p.amount_fen-$7 >= $8`, id, user, op, product, method, couponID, discountFen, minimumPaymentFen)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil {
			return e
		}
		if n == 0 {
			return fault(503, "channel_unavailable")
		}
		out.Created = true
		out.Channel.Method = method
		return load()
	})
	return
}
func (s *Store) SaveQR(ctx context.Context, user int64, id, qr string) (QrOrder, error) {
	var out QrOrder
	if qr == "" || len(qr) > 4096 {
		return out, fault(503, "channel_unavailable")
	}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, "UPDATE ob_topup_orders SET qr_payload=COALESCE(qr_payload,$3) WHERE user_id=$1 AND id=$2 AND state='waiting_confirmation' AND expires_at>now() RETURNING "+orderColumns+",qr_payload", user, id, qr).Scan(append(scanOrder(&out.Order), &out.QR)...)
		if errors.Is(e, sql.ErrNoRows) {
			return tx.QueryRowContext(ctx, "SELECT "+orderColumns+" FROM ob_topup_orders WHERE user_id=$1 AND id=$2", user, id).Scan(scanOrder(&out.Order)...)
		}
		if e == nil {
			out.Expires = &out.Order.Expires
		}
		return e
	})
	return out, err
}

type PaymentEvent struct {
	Schema   int       `json:"schema_version"`
	Issuer   string    `json:"issuer"`
	ID       string    `json:"event_id"`
	Kind     string    `json:"event_type"`
	Merchant string    `json:"merchant_ref"`
	OrderID  string    `json:"order_id"`
	Trade    string    `json:"provider_trade_no"`
	Fen      int64     `json:"amount_fen"`
	Currency string    `json:"currency"`
	Occurred time.Time `json:"occurred_at"`
	RefundID string    `json:"refund_id,omitempty"`
}

func (e PaymentEvent) valid() bool {
	return e.Schema == 1 && e.Issuer != "" && e.ID != "" && len(e.ID) <= 192 && e.Trade != "" && len(e.Trade) <= 160 && e.Merchant != "" && e.OrderID != "" && e.Currency == "CNY" && e.Fen > 0 && !e.Occurred.IsZero() && ((e.Kind == "payment.succeeded" && e.RefundID == "") || (e.Kind == "refund.succeeded" && e.RefundID != ""))
}
func (s *Store) ReceivePayment(ctx context.Context, ev PaymentEvent) error {
	if !ev.valid() {
		return fault(422, "invalid_payment_event")
	}
	ev.Occurred = ev.Occurred.UTC()
	payload, e := json.Marshal(ev)
	if e != nil {
		return e
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var fen int64
		var state string
		var trade sql.NullString
		e := tx.QueryRowContext(ctx, "SELECT amount_fen,state,trade_id FROM ob_topup_orders WHERE id=$1 AND issuer=$2 AND merchant_ref=$3 FOR UPDATE", ev.OrderID, ev.Issuer, ev.Merchant).Scan(&fen, &state, &trade)
		if e != nil {
			return queryError(e)
		}
		if trade.Valid && trade.String != ev.Trade {
			return fault(409, "payment_conflict")
		}
		if ev.Kind == "payment.succeeded" && fen != ev.Fen {
			return fault(409, "payment_conflict")
		}
		if ev.Kind == "refund.succeeded" {
			var ok bool
			e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ob_refunds WHERE id=$1 AND order_id=$2 AND amount_fen=$3 AND state IN ('reserved','succeeded'))", ev.RefundID, ev.OrderID, ev.Fen).Scan(&ok)
			if e != nil {
				return e
			}
			if !ok || !trade.Valid {
				return fault(409, "refund_conflict")
			}
		}
		r, e := tx.ExecContext(ctx, "INSERT INTO ob_payment_events(issuer,event_id,order_id,payload) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", ev.Issuer, ev.ID, ev.OrderID, string(payload))
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil {
			return e
		}
		if n == 0 {
			var same bool
			e = tx.QueryRowContext(ctx, "SELECT payload=$3::jsonb FROM ob_payment_events WHERE issuer=$1 AND event_id=$2", ev.Issuer, ev.ID, string(payload)).Scan(&same)
			if e != nil {
				return e
			}
			if !same {
				return fault(409, "event_conflict")
			}
			return nil
		}
		if ev.Kind == "payment.succeeded" && (state == "waiting_confirmation" || state == "expired") {
			_, e = tx.ExecContext(ctx, "UPDATE ob_topup_orders SET state='paid_pending_credit',trade_id=$2,updated_at=now() WHERE id=$1", ev.OrderID, ev.Trade)
			var pg *pq.Error
			if errors.As(e, &pg) && pg.Code == "23505" {
				return fault(409, "trade_already_used")
			}
		}
		return e
	})
}

// FulfillOrder only consumes an order with durable evidence. Repeated delivery and
// an acknowledgement lost after commit both return the same wallet outcome.
func (s *Store) FulfillOrder(ctx context.Context, id string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var user, paid, grant int64
		var state string
		e := tx.QueryRowContext(ctx, "SELECT user_id,paid_units,grant_units,state FROM ob_topup_orders WHERE id=$1 FOR UPDATE", id).Scan(&user, &paid, &grant, &state)
		if e != nil {
			return queryError(e)
		}
		if state == "paid_pending_credit" {
			if e = useOrderCoupon(ctx, tx, id, user); e != nil {
				return e
			}
			if _, e = credit(ctx, tx, user, "topup", "topup/"+id, paid, grant); e != nil {
				return e
			}
			if e = accrueCommission(ctx, tx, id); e != nil {
				return e
			}
			_, e = tx.ExecContext(ctx, "UPDATE ob_topup_orders SET state='credited',updated_at=now(),qr_payload=NULL WHERE id=$1", id)
			if e != nil {
				return e
			}
		} else if state != "credited" && state != "partially_refunded" && state != "refunded" {
			return fault(409, "awaiting_payment_evidence")
		}
		_, e = tx.ExecContext(ctx, "UPDATE ob_payment_events SET completed_at=now() WHERE order_id=$1 AND completed_at IS NULL AND payload->>'event_type'='payment.succeeded'", id)
		return e
	})
}
func (s *Store) RecoverPayments(ctx context.Context) error {
	rows, e := s.db.QueryContext(ctx, `SELECT order_id,payload->>'event_type',COALESCE(payload->>'refund_id','') FROM ob_payment_events
      WHERE completed_at IS NULL ORDER BY received_at LIMIT 100`)
	if e != nil {
		return e
	}
	var events [][3]string
	for rows.Next() {
		var v [3]string
		if e = rows.Scan(&v[0], &v[1], &v[2]); e != nil {
			_ = rows.Close()
			return e
		}
		events = append(events, v)
	}
	e = errors.Join(rows.Err(), rows.Close())
	if e != nil {
		return e
	}
	var failures error
	for _, v := range events {
		if v[1] == "refund.succeeded" {
			e = s.finishRefund(ctx, v[0], v[2], true)
		} else {
			e = s.FulfillOrder(ctx, v[0])
		}
		if e != nil {
			failures = errors.Join(failures, e)
		}
	}
	return failures
}
