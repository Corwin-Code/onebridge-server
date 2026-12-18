package clientbridge

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type CouponQuote struct {
	id      int64
	FaceFen int64 `json:"original_fen"`
	PayFen  int64 `json:"payable_fen"`
}

func checkoutQuote(ctx context.Context, tx *sql.Tx, product, code string) (q CouponQuote, err error) {
	if len(code) != 32 || !strings.HasPrefix(code, "OBP-") {
		return q, fault(422, "coupon_unavailable")
	}
	var p service.PromoCode
	// The admin void action and all checkouts take this same row lock.
	err = tx.QueryRowContext(ctx, `SELECT c.id,c.status,c.expires_at,c.used_count,c.max_uses,p.amount_fen,
		greatest(1,round(p.amount_fen::numeric*(10000-c.ob_discount_bps)/10000))::bigint
		FROM promo_codes c JOIN ob_products p ON p.id=$2 AND `+storefrontSQL+`
		WHERE c.code=$1 AND c.ob_discount_bps IS NOT NULL FOR UPDATE OF c FOR SHARE OF p`, code, product).
		Scan(&q.id, &p.Status, &p.ExpiresAt, &p.UsedCount, &p.MaxUses, &q.FaceFen, &q.PayFen)
	if errors.Is(err, sql.ErrNoRows) {
		return q, fault(422, "coupon_unavailable")
	}
	if err != nil {
		return q, err
	}
	if q.PayFen < minimumPaymentFen {
		return q, fault(422, "minimum_payment_required")
	}
	if !p.CanUse() || q.PayFen >= q.FaceFen {
		return q, fault(409, "coupon_unavailable")
	}
	var reserved bool
	err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ob_topup_orders WHERE coupon_id=$1)", q.id).Scan(&reserved)
	if err == nil && reserved {
		return q, fault(409, "coupon_unavailable")
	}
	return q, err
}
func (s *Store) QuoteCoupon(ctx context.Context, product, code string) (q CouponQuote, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		q, e = checkoutQuote(ctx, tx, product, strings.ToUpper(strings.TrimSpace(code)))
		return e
	})
	return
}

// The unique order reservation survives a delayed payment notification. Mark the
// native usage only when the credited order and its ledger entry commit together.
func useOrderCoupon(ctx context.Context, tx *sql.Tx, order string, user int64) error {
	_, err := tx.ExecContext(ctx, `WITH beneficiary AS MATERIALIZED (
		SELECT id FROM users WHERE id=$2 FOR KEY SHARE
	), consumed AS (
		INSERT INTO promo_code_usages(promo_code_id,user_id,bonus_amount)
		SELECT o.coupon_id,u.id,0 FROM ob_topup_orders o CROSS JOIN beneficiary u
		WHERE o.id=$1 AND o.coupon_id IS NOT NULL
		ON CONFLICT(promo_code_id,user_id) DO NOTHING RETURNING promo_code_id)
		UPDATE promo_codes SET used_count=used_count+1,updated_at=now() FROM consumed WHERE id=consumed.promo_code_id`, order, user)
	return err
}
