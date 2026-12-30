//go:build integration

package clientbridge

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// refundLedger is account 1 buying the ¥100 product while it carries a ¥10
// grant, the way a top-up bonus is configured.
type refundLedger struct {
	t     *testing.T
	s     *Store
	order string
}

func newRefundLedger(t *testing.T) *refundLedger {
	t.Helper()
	s := integrationStore(t)
	_, err := s.db.Exec("INSERT INTO ob_payment_channels VALUES ('wechat_native','wx','fixture',1,true)")
	require.NoError(t, err)
	_, err = s.db.Exec("UPDATE ob_products SET grant_units=$1 WHERE id='cny-100'", 10*UnitsPerYuan)
	require.NoError(t, err)
	return &refundLedger{t: t, s: s}
}

// buy pays for the product in full, or at a quarter off with a coupon.
func (l *refundLedger) buy(coupon bool) {
	l.t.Helper()
	ctx := context.Background()
	code, quoted, fen := "", int64(0), int64(10000)
	if coupon {
		codes, err := l.s.IssueCodes(ctx, 3, uuid.NewString(), CodeBatch{Kind: "coupon", Count: 1, DiscountBPS: 2500})
		require.NoError(l.t, err)
		code, quoted, fen = codes[0], 7500, 7500
	}
	o, err := l.s.CreateCouponOrder(ctx, 1, uuid.NewString(), "cny-100", "wechat_native", code, quoted)
	require.NoError(l.t, err)
	l.order = o.Order.ID
	require.NoError(l.t, l.s.ReceivePayment(ctx, PaymentEvent{Schema: 1, Issuer: "wx", ID: "pay/" + l.order, Kind: "payment.succeeded", Merchant: "fixture",
		OrderID: l.order, Trade: "trade/" + l.order, Currency: "CNY", Fen: fen, Occurred: time.Now().UTC()}))
	require.NoError(l.t, l.s.FulfillOrder(ctx, l.order))
}

// spend writes one usage charge. The gateway takes the grant first, and the
// caller states the split it would make.
func (l *refundLedger) spend(paid, grant int64) {
	l.t.Helper()
	_, err := l.s.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta,available_grant_delta) VALUES (1,$1,'usage',$2,$3)`,
		"usage:"+uuid.NewString(), -paid, -grant)
	require.NoError(l.t, err)
}

func (l *refundLedger) reserve(id string, fen int64) error {
	return l.s.ReserveRefund(context.Background(), l.order, id, fen)
}

// succeed delivers the channel's word that the refund was paid out.
func (l *refundLedger) succeed(id string, fen int64) {
	l.t.Helper()
	ctx := context.Background()
	require.NoError(l.t, l.s.ReceivePayment(ctx, PaymentEvent{Schema: 1, Issuer: "wx", ID: "refund/" + id, Kind: "refund.succeeded", Merchant: "fixture",
		OrderID: l.order, Trade: "trade/" + l.order, RefundID: id, Currency: "CNY", Fen: fen, Occurred: time.Now().UTC()}))
	require.NoError(l.t, l.s.RecoverPayments(ctx))
}

func (l *refundLedger) fail(id string) {
	l.t.Helper()
	require.NoError(l.t, l.s.ReleaseFailedRefund(context.Background(), l.order, id))
}

// wallet checks the four buckets and that the ledger adds up to them.
func (l *refundLedger) wallet(paid, grant, heldPaid, heldGrant int64) {
	l.t.Helper()
	var got, sum [4]int64
	require.NoError(l.t, l.s.db.QueryRow("SELECT available_paid,available_grant,held_paid,held_grant FROM ob_wallets WHERE user_id=1").Scan(&got[0], &got[1], &got[2], &got[3]))
	require.Equal(l.t, [4]int64{paid, grant, heldPaid, heldGrant}, got)
	require.NoError(l.t, l.s.db.QueryRow(`SELECT sum(available_paid_delta),sum(available_grant_delta),sum(held_paid_delta),sum(held_grant_delta)
      FROM ob_wallet_entries WHERE user_id=1`).Scan(&sum[0], &sum[1], &sum[2], &sum[3]))
	require.Equal(l.t, got, sum)
}

// A refund takes back the grant the order came with as it takes back its paid
// credit: in the proportion of the cash returned, the parts adding up to the
// whole order.
func TestRefundTakesBackTheProductGrant(t *testing.T) {
	l := newRefundLedger(t)
	l.buy(false)
	l.wallet(100*UnitsPerYuan, 10*UnitsPerYuan, 0, 0)

	require.NoError(t, l.reserve("quarter", 2500))
	l.wallet(75*UnitsPerYuan, 750000000, 25*UnitsPerYuan, 250000000)
	l.fail("quarter")
	l.wallet(100*UnitsPerYuan, 10*UnitsPerYuan, 0, 0)

	require.NoError(t, l.reserve("third", 3333))
	l.succeed("third", 3333)
	l.wallet(6667000000, 666700000, 0, 0)
	require.NoError(t, l.reserve("rest", 6667))
	l.wallet(0, 0, 6667000000, 666700000)
	l.succeed("rest", 6667)
	l.wallet(0, 0, 0, 0)
	var state string
	require.NoError(t, l.s.db.QueryRow("SELECT state FROM ob_topup_orders WHERE id=$1", l.order).Scan(&state))
	require.Equal(t, "refunded", state)
}

// Requests spend the grant before paid credit, and a refund still takes back
// its whole share of the grant. The paid balance covers the part that is
// spent, so the cash an account can get back shrinks by what it used at the
// price it paid: buying, spending the grant and refunding earns nothing.
func TestRefundChargesSpentGrantToPaidCredit(t *testing.T) {
	l := newRefundLedger(t)
	l.buy(false)
	l.spend(10*UnitsPerYuan, 10*UnitsPerYuan)
	l.wallet(90*UnitsPerYuan, 0, 0, 0)

	wantFault(t, l.reserve("all", 10000), "insufficient_paid_credit")
	// ¥81.82 takes ¥81.82 of paid credit and ¥8.182 more for its share of the grant.
	wantFault(t, l.reserve("a fen too much", 8182), "insufficient_paid_credit")
	require.NoError(t, l.reserve("most", 8181))
	l.wallet(900000, 0, 8999100000, 0)
	var units, grant, fromPaid int64
	require.NoError(t, l.s.db.QueryRow("SELECT paid_units,grant_units,grant_from_paid FROM ob_refunds WHERE id='most'").Scan(&units, &grant, &fromPaid))
	require.Equal(t, [3]int64{8181000000, 818100000, 818100000}, [3]int64{units, grant, fromPaid})

	l.fail("most")
	l.wallet(90*UnitsPerYuan, 0, 0, 0)
	require.NoError(t, l.reserve("again", 8181))
	l.succeed("again", 8181)
	l.wallet(900000, 0, 0, 0)
}

// What is left of the grant returns from the grant, and only the spent part
// from paid credit.
func TestRefundSplitsAPartlySpentGrant(t *testing.T) {
	l := newRefundLedger(t)
	l.buy(false)
	l.spend(0, 4*UnitsPerYuan)
	l.wallet(100*UnitsPerYuan, 6*UnitsPerYuan, 0, 0)

	// The whole order would take ¥100 and the ¥4 of grant that is spent.
	wantFault(t, l.reserve("all", 10000), "insufficient_paid_credit")
	require.NoError(t, l.reserve("most", 9615))
	l.wallet(23500000, 0, 9976500000, 6*UnitsPerYuan)
	l.fail("most")
	l.wallet(100*UnitsPerYuan, 6*UnitsPerYuan, 0, 0)
	require.NoError(t, l.reserve("again", 9615))
	l.succeed("again", 9615)
	l.wallet(23500000, 0, 0, 0)
}

// An account in debt has nothing to cover a refund with.
func TestRefundRefusedWhileInDebt(t *testing.T) {
	l := newRefundLedger(t)
	l.buy(false)
	l.spend(110*UnitsPerYuan, 10*UnitsPerYuan)
	l.wallet(-10*UnitsPerYuan, 0, 0, 0)
	wantFault(t, l.reserve("any", 100), "insufficient_paid_credit")
	l.wallet(-10*UnitsPerYuan, 0, 0, 0)
}

// A coupon turns part of the paid credit into grant. To a refund that grant
// and the product's own are one.
func TestRefundTakesBackCouponAndProductGrantTogether(t *testing.T) {
	l := newRefundLedger(t)
	l.buy(true)
	l.wallet(75*UnitsPerYuan, 35*UnitsPerYuan, 0, 0)
	require.NoError(t, l.reserve("half", 3750))
	l.wallet(3750000000, 1750000000, 3750000000, 1750000000)
	l.succeed("half", 3750)
	// The ¥17.5 of grant that is left goes first, then ¥5 of paid credit.
	l.spend(5*UnitsPerYuan, 1750000000)
	require.NoError(t, l.reserve("a fifth", 1500))
	l.wallet(1050000000, 0, 2200000000, 0)
}

// A refund the release before this one reserved finishes after the upgrade
// with the amounts it holds, and the next refund of the order counts it.
func TestRefundReservedBeforeTheUpgradeCarriesOver(t *testing.T) {
	const migration = "279_onebridge_refund_grant.sql"
	s, err := New(onebridgefixture.DatabaseBefore(t, migration), "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)
	seedFunds(t, s, 1, 75*UnitsPerYuan, 25*UnitsPerYuan)
	for _, stmt := range []string{
		"INSERT INTO ob_payment_channels VALUES ('wechat_native','wx','fixture',1,true)",
		`INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,amount_fen,paid_units,grant_units,coupon_grant_units,state,expires_at)
 VALUES ('old',1,'old','cny-100','wechat_native','wx','fixture',1,7500,7500000000,2500000000,2500000000,'credited',now()+interval '1 hour')`,
		"INSERT INTO ob_refunds(id,order_id,amount_fen,paid_units,coupon_grant_units,state) VALUES ('half','old',3750,3750000000,1250000000,'reserved')",
		`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta,available_grant_delta,held_paid_delta,held_grant_delta)
 VALUES (1,'refund-hold/half','refund',-3750000000,-1250000000,3750000000,1250000000)`,
	} {
		_, err = s.db.Exec(stmt)
		require.NoError(t, err)
	}
	require.NoError(t, onebridgefixture.Apply(s.db, migration))

	l := &refundLedger{t: t, s: s, order: "old"}
	l.wallet(3750000000, 1250000000, 3750000000, 1250000000)
	wantFault(t, l.reserve("too much", 3751), "refund_exceeds_order")
	require.NoError(t, l.reserve("rest", 3750))
	l.wallet(0, 0, 75*UnitsPerYuan, 25*UnitsPerYuan)
	l.fail("half")
	l.wallet(3750000000, 1250000000, 3750000000, 1250000000)
}
