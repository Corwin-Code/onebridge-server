//go:build integration

package clientbridge

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestConsoleRedemptionAtomic(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	input := CodeBatch{Kind: "redemption", Count: 2, FaceFen: 2000, Note: "fixture"}
	op := uuid.NewString()
	codes, e := s.IssueCodes(ctx, 3, op, input)
	require.NoError(t, e)
	require.Len(t, codes, 2)
	retry, e := s.IssueCodes(ctx, 3, op, input)
	require.NoError(t, e)
	require.Equal(t, codes, retry)
	changed := input
	changed.FaceFen++
	_, e = s.IssueCodes(ctx, 3, op, changed)
	wantFault(t, e, "operation_conflict")
	type result struct {
		who int
		err error
	}
	ch := make(chan result, 24)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(user int) {
			defer wg.Done()
			_, err := s.RedeemCNY(ctx, int64(user), codes[0])
			ch <- result{user, err}
		}(1 + i%2)
	}
	wg.Wait()
	close(ch)
	winner := 0
	for r := range ch {
		if r.err == nil {
			if winner == 0 {
				winner = r.who
			}
			require.Equal(t, winner, r.who)
		} else {
			wantFault(t, r.err, "code_unavailable")
		}
	}
	require.NotZero(t, winner)
	var n int
	var paid, grant int64
	require.NoError(t, s.db.QueryRow("SELECT count(*),sum(available_paid_delta),sum(available_grant_delta) FROM ob_wallet_entries WHERE kind='redemption'").Scan(&n, &paid, &grant))
	require.Equal(t, 1, n)
	require.Zero(t, paid)
	require.Equal(t, 20*UnitsPerYuan, grant)
	h, e := s.RedemptionHistory(ctx, int64(winner), 0)
	require.NoError(t, e)
	require.Contains(t, string(h), "2000000000")
	var id int64
	require.NoError(t, s.db.QueryRow("SELECT id FROM redeem_codes WHERE code=$1", codes[1]).Scan(&id))
	require.NoError(t, s.VoidCode(ctx, "redemption", id))
	_, e = s.RedeemCNY(ctx, 1, codes[1])
	wantFault(t, e, "code_unavailable")
	expired := time.Now().Add(time.Hour)
	input.Count = 1
	input.Expires = &expired
	more, e := s.IssueCodes(ctx, 3, uuid.NewString(), input)
	require.NoError(t, e)
	_, e = s.db.Exec("UPDATE redeem_codes SET expires_at=now()-interval '1 second' WHERE code=$1", more[0])
	require.NoError(t, e)
	_, e = s.RedeemCNY(ctx, 1, more[0])
	wantFault(t, e, "code_unavailable")
	for _, state := range []string{"used", "void", "expired"} {
		page, e := s.ListCodes(ctx, "redemption", state, 0)
		require.NoError(t, e)
		var result struct{ Total int }
		require.NoError(t, json.Unmarshal(page, &result))
		require.Equal(t, 1, result.Total)
	}
}

func TestConsoleRedeemsReviewedNativeCode(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	var nativeID int64
	code := "historical-mIxEd-code"
	require.NoError(t, s.db.QueryRow("INSERT INTO redeem_codes(code,type,value,status) VALUES($1,'balance',2.125,'unused') RETURNING id", code).Scan(&nativeID))
	_, err := s.RedeemCNY(ctx, 1, code)
	wantFault(t, err, "code_unavailable")
	adopt := "INSERT INTO ob_redeem_valuations(redeem_id,source_currency,source_value,cny_rate,evidence_ref) VALUES($1,'USD',$2,7.25,'fixture-review')"
	_, err = s.db.Exec(adopt, nativeID, "2.25")
	require.Error(t, err)
	_, err = s.db.Exec(adopt, nativeID, "2.125")
	require.NoError(t, err)
	rec, err := s.RedeemCNY(ctx, 1, code)
	require.NoError(t, err)
	require.Equal(t, int64(1540625000), rec.Units)
	repeat, err := s.RedeemCNY(ctx, 1, code)
	require.NoError(t, err)
	require.Equal(t, rec.Entry, repeat.Entry)
	require.Equal(t, rec.Units, repeat.Units)
	require.False(t, rec.AlreadyCredited)
	require.True(t, repeat.AlreadyCredited)
	_, err = s.RedeemCNY(ctx, 2, code)
	wantFault(t, err, "code_unavailable")
	_, err = s.db.Exec("UPDATE ob_redeem_valuations SET cny_rate=8 WHERE redeem_id=$1", nativeID)
	require.Error(t, err)
}

func TestConsoleCouponReservesOnlyOneOrder(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, err := s.db.Exec("INSERT INTO ob_payment_channels VALUES ('wechat_native','wx','fixture',1,true)")
	require.NoError(t, err)
	codes, err := s.IssueCodes(ctx, 3, uuid.NewString(), CodeBatch{Kind: "coupon", Count: 1, DiscountBPS: 2500})
	require.NoError(t, err)
	results := make(chan error, 12)
	for i := 0; i < cap(results); i++ {
		go func(user int64) {
			_, err := s.CreateCouponOrder(ctx, user, uuid.NewString(), "cny-100", "wechat_native", codes[0], 7500)
			results <- err
		}(int64(1 + i%2))
	}
	var admitted int
	for i := 0; i < cap(results); i++ {
		if err := <-results; err != nil {
			wantFault(t, err, "coupon_unavailable")
		} else {
			admitted++
		}
	}
	require.Equal(t, 1, admitted)
	var amount int64
	require.NoError(t, s.db.QueryRow("SELECT sum(amount_fen) FROM ob_topup_orders").Scan(&amount))
	require.Equal(t, int64(7500), amount)
}

func TestConsoleCouponCheckoutAndRefund(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, e := s.db.Exec("INSERT INTO ob_payment_channels VALUES ('wechat_native','wx','fixture',1,true)")
	require.NoError(t, e)
	input := CodeBatch{Kind: "coupon", Count: 1, DiscountBPS: 2500}
	codes, e := s.IssueCodes(ctx, 3, uuid.NewString(), input)
	require.NoError(t, e)
	_, e = s.QuoteCoupon(ctx, "cny-25", codes[0])
	wantFault(t, e, "minimum_payment_required")
	_, e = s.CreateCouponOrder(ctx, 1, uuid.NewString(), "cny-25", "wechat_native", codes[0], 1875)
	wantFault(t, e, "minimum_payment_required")
	q, e := s.QuoteCoupon(ctx, "cny-100", codes[0])
	require.NoError(t, e)
	require.Equal(t, int64(7500), q.PayFen)
	op := uuid.NewString()
	_, e = s.CreateCouponOrder(ctx, 1, op, "cny-100", "wechat_native", codes[0], 7501)
	wantFault(t, e, "quote_changed")
	order, e := s.CreateCouponOrder(ctx, 1, op, "cny-100", "wechat_native", codes[0], 7500)
	require.NoError(t, e)
	again, e := s.CreateCouponOrder(ctx, 1, op, "cny-100", "wechat_native", codes[0], 7500)
	require.NoError(t, e)
	require.Equal(t, order.Order.ID, again.Order.ID)
	_, e = s.CreateOrder(ctx, 1, op, "cny-100", "wechat_native")
	wantFault(t, e, "idempotency_conflict")
	_, e = s.CreateCouponOrder(ctx, 2, uuid.NewString(), "cny-100", "wechat_native", codes[0], 7500)
	wantFault(t, e, "coupon_unavailable")
	require.Error(t, s.VoidCode(ctx, "coupon", q.id))
	event := PaymentEvent{Schema: 1, Issuer: "wx", ID: "fixture-pay", Kind: "payment.succeeded", Merchant: "fixture", OrderID: order.Order.ID, Trade: "fixture-trade", Currency: "CNY", Fen: 10000, Occurred: time.Now().UTC()}
	wantFault(t, s.ReceivePayment(ctx, event), "payment_conflict")
	event.Fen = 7500
	require.NoError(t, s.ReceivePayment(ctx, event))
	require.NoError(t, s.FulfillOrder(ctx, order.Order.ID))
	require.NoError(t, s.FulfillOrder(ctx, order.Order.ID))
	check := func(p, g int64) {
		var paid, grant int64
		require.NoError(t, s.db.QueryRow("SELECT available_paid,available_grant FROM ob_wallets WHERE user_id=1").Scan(&paid, &grant))
		require.Equal(t, p, paid)
		require.Equal(t, g, grant)
	}
	check(75*UnitsPerYuan, 25*UnitsPerYuan)
	var used, count int
	require.NoError(t, s.db.QueryRow("SELECT used_count,(SELECT count(*) FROM promo_code_usages WHERE promo_code_id=$1) FROM promo_codes WHERE id=$1", q.id).Scan(&used, &count))
	require.Equal(t, 1, used)
	require.Equal(t, 1, count)
	require.NoError(t, s.ReserveRefund(ctx, order.Order.ID, "refund-one", 3750))
	check(3750000000, 1250000000)
	require.NoError(t, s.ReleaseFailedRefund(ctx, order.Order.ID, "refund-one"))
	check(75*UnitsPerYuan, 25*UnitsPerYuan)
	require.NoError(t, s.ReserveRefund(ctx, order.Order.ID, "refund-all", 7500))
	check(0, 0)
	event.ID = "fixture-refund"
	event.Kind = "refund.succeeded"
	event.RefundID = "refund-all"
	require.NoError(t, s.ReceivePayment(ctx, event))
	require.NoError(t, s.RecoverPayments(ctx))
	check(0, 0)
}
