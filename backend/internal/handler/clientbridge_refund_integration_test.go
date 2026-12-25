//go:build integration

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// refundChannel answers a refund request and a refund query the way a test
// says the payment channel would.
type refundChannel struct {
	payment.Provider
	refund func(payment.RefundRequest) (*payment.RefundResponse, error)
	query  func(payment.RefundQueryRequest) (*payment.RefundResponse, error)
	sent   []string
	asked  int
}

func (c *refundChannel) Refund(_ context.Context, r payment.RefundRequest) (*payment.RefundResponse, error) {
	c.sent = append(c.sent, r.ExternalRefundID)
	return c.refund(r)
}

func (c *refundChannel) QueryRefund(_ context.Context, r payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	c.asked++
	return c.query(r)
}

type refundFixture struct {
	t  *testing.T
	db *sql.DB
	s  *clientbridge.Store
	h  *ClientBridgeHandler
}

const refundFen, refundUnits = 2500, 25 * clientbridge.UnitsPerYuan

// paidOrder returns a credited ¥100 order paid through the given method.
func (f *refundFixture) paidOrder(method string) string {
	f.t.Helper()
	ctx := context.Background()
	o, e := f.s.CreateOrder(ctx, 1, uuid.NewString(), "100", method)
	require.NoError(f.t, e)
	ch, e := f.s.ChannelForOrder(ctx, o.Order.ID)
	require.NoError(f.t, e)
	trade := "trade-" + o.Order.ID
	require.NoError(f.t, f.s.ReceivePayment(ctx, clientbridge.PaymentEvent{Schema: 1, Issuer: ch.Issuer, ID: "pay/" + trade, Kind: "payment.succeeded",
		Merchant: ch.Merchant, OrderID: o.Order.ID, Trade: trade, Fen: 10000, Currency: "CNY", Occurred: time.Now().UTC()}))
	require.NoError(f.t, f.s.RecoverPayments(ctx))
	require.Equal(f.t, "credited", f.order(o.Order.ID))
	return o.Order.ID
}

// reserve approves a ¥25 refund of the order and returns its number.
func (f *refundFixture) reserve(order string) string {
	f.t.Helper()
	id := order + "-refund-" + uuid.NewString()[:8]
	require.NoError(f.t, f.s.ReserveRefund(context.Background(), order, id, refundFen))
	require.Equal(f.t, "refund_pending", f.order(order))
	return id
}

// pass is one turn of the payment loop for the refund that is due.
func (f *refundFixture) pass(c *refundChannel, id string) error {
	f.t.Helper()
	ctx := context.Background()
	_, e := f.db.Exec("UPDATE ob_refunds SET next_attempt_at=now() WHERE state='reserved'")
	require.NoError(f.t, e)
	w, e := f.s.NextRefund(ctx)
	require.NoError(f.t, e)
	require.Equal(f.t, id, w.Refund)
	ch, e := f.s.ChannelForOrder(ctx, w.Order)
	require.NoError(f.t, e)
	e = f.h.channelEvidence(ctx, c, ch, w)
	require.NoError(f.t, f.s.RecoverPayments(ctx))
	return e
}

func (f *refundFixture) order(id string) string {
	f.t.Helper()
	o, e := f.s.Order(context.Background(), 1, id)
	require.NoError(f.t, e)
	return o.State
}

func (f *refundFixture) refund(id string) (state string, accepted bool) {
	f.t.Helper()
	require.NoError(f.t, f.db.QueryRow("SELECT state,request_accepted FROM ob_refunds WHERE id=$1", id).Scan(&state, &accepted))
	return
}

func (f *refundFixture) wallet() (paid, held int64) {
	f.t.Helper()
	require.NoError(f.t, f.db.QueryRow("SELECT available_paid,held_paid FROM ob_wallets WHERE user_id=1").Scan(&paid, &held))
	return
}

// due reports whether the payment loop still has a refund to work on.
func (f *refundFixture) due() bool {
	f.t.Helper()
	_, e := f.db.Exec("UPDATE ob_refunds SET next_attempt_at=now() WHERE state='reserved'")
	require.NoError(f.t, e)
	w, e := f.s.NextRefund(context.Background())
	require.NoError(f.t, e)
	return w.Refund != ""
}

func accepted(r payment.RefundRequest) (*payment.RefundResponse, error) {
	return &payment.RefundResponse{RefundID: r.ExternalRefundID, Status: payment.ProviderStatusPending}, nil
}

func paidOut(merchant string) func(payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	return func(q payment.RefundQueryRequest) (*payment.RefundResponse, error) {
		return &payment.RefundResponse{RefundID: q.RefundID, Status: payment.ProviderStatusSuccess, OriginalTrade: q.TradeNo,
			NativeReceipt: &payment.NativeQRReceipt{OrderID: q.OrderID, Merchant: merchant, Currency: "CNY", AmountFen: refundFen, PaidAt: time.Now().UTC().Format(time.RFC3339)}}, nil
	}
}

func answer(status string, closed bool) func(payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	return func(q payment.RefundQueryRequest) (*payment.RefundResponse, error) {
		return &payment.RefundResponse{RefundID: q.RefundID, Status: status, Closed: closed}, nil
	}
}

// A refund holds the customer's credit until the channel gives a final answer.
// Proof of payment settles it. The channel's word that the request is over
// gives the credit back, and the order can be refunded again under a new
// number. Anything short of either keeps the hold.
func TestRefundChannelOutcomes(t *testing.T) {
	db := onebridgefixture.Database(t)
	s, e := clientbridge.New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	require.NoError(t, e)
	_, e = db.Exec(`INSERT INTO ob_payment_channels VALUES('wechat_native','wx','fixture-merchant',1,true),('alipay_qr','ali','fixture-seller',2,true);
 INSERT INTO ob_products VALUES ('100',10000,10000000000,0,true)`)
	require.NoError(t, e)
	f := &refundFixture{t: t, db: db, s: s, h: &ClientBridgeHandler{store: s}}
	ctx := context.Background()

	t.Run("closed by the channel", func(t *testing.T) {
		order := f.paidOrder("wechat_native")
		before, _ := f.wallet()
		id := f.reserve(order)
		paid, held := f.wallet()
		require.Equal(t, []int64{before - refundUnits, refundUnits}, []int64{paid, held})

		closed := &refundChannel{refund: accepted, query: answer(payment.ProviderStatusFailed, true)}
		require.NoError(t, f.pass(closed, id))
		state, _ := f.refund(id)
		paid, held = f.wallet()
		require.Equal(t, "failed", state)
		require.Equal(t, []int64{before, 0}, []int64{paid, held})
		require.Equal(t, "credited", f.order(order))
		require.Equal(t, []string{id}, closed.sent)
		require.False(t, f.due(), "a closed refund is still being worked on")

		// The closed number is spent. A new one refunds the same order.
		var fault *clientbridge.Fault
		require.True(t, errors.As(s.ReserveRefund(ctx, order, id, refundFen), &fault) && fault.Reason == "refund_conflict")
		again := f.reserve(order)
		require.NoError(t, f.pass(&refundChannel{refund: accepted, query: paidOut("fixture-merchant")}, again))
		state, _ = f.refund(again)
		paid, held = f.wallet()
		require.Equal(t, "succeeded", state)
		require.Equal(t, []int64{before - refundUnits, 0}, []int64{paid, held})
		require.Equal(t, "partially_refunded", f.order(order))
	})

	t.Run("abnormal keeps its hold", func(t *testing.T) {
		order := f.paidOrder("wechat_native")
		before, _ := f.wallet()
		id := f.reserve(order)
		abnormal := &refundChannel{refund: accepted, query: answer(payment.ProviderStatusFailed, false)}
		require.NoError(t, f.pass(abnormal, id))
		state, sent := f.refund(id)
		paid, held := f.wallet()
		require.Equal(t, "reserved", state)
		require.True(t, sent)
		require.Equal(t, []int64{before - refundUnits, refundUnits}, []int64{paid, held})
		require.Equal(t, "refund_pending", f.order(order))

		// The runbook lists waiting refunds by the wallet entry that took the hold.
		var listed string
		require.NoError(t, db.QueryRow(`SELECT r.id FROM ob_refunds r JOIN ob_wallet_entries e ON e.operation_id='refund-hold/'||r.id
 WHERE r.state='reserved' AND r.request_accepted AND r.amount_fen=$1 AND r.order_id=$2 AND e.occurred_at<=now()`, refundFen, order).Scan(&listed))
		require.Equal(t, id, listed)

		// The merchant deals with it and the channel pays the refund out.
		abnormal.query = paidOut("fixture-merchant")
		require.NoError(t, f.pass(abnormal, id))
		state, _ = f.refund(id)
		_, held = f.wallet()
		require.Equal(t, "succeeded", state)
		require.Zero(t, held)
		require.Equal(t, []string{id}, abnormal.sent, "an accepted request was sent again")
		require.Equal(t, 2, abnormal.asked)
	})

	t.Run("refused request is sent again", func(t *testing.T) {
		order := f.paidOrder("alipay_qr")
		id := f.reserve(order)
		refused := errors.New("seller balance not enough")
		c := &refundChannel{query: paidOut("fixture-seller"), refund: func(r payment.RefundRequest) (*payment.RefundResponse, error) {
			return &payment.RefundResponse{RefundID: r.ExternalRefundID, Status: payment.ProviderStatusPending}, refused
		}}
		require.ErrorIs(t, f.pass(c, id), refused)
		state, sent := f.refund(id)
		_, held := f.wallet()
		require.Equal(t, "reserved", state)
		require.False(t, sent, "a refused request was recorded as accepted")
		require.Equal(t, int64(refundUnits), held)
		require.Zero(t, c.asked, "the channel was asked about a request it never accepted")

		c.refund = accepted
		require.NoError(t, f.pass(c, id))
		state, _ = f.refund(id)
		require.Equal(t, "succeeded", state)
		require.Equal(t, []string{id, id}, c.sent)
	})

	t.Run("ruled out for good", func(t *testing.T) {
		order := f.paidOrder("alipay_qr")
		before, _ := f.wallet()
		id := f.reserve(order)
		over := errors.New("trade has finished")
		c := &refundChannel{query: answer(payment.ProviderStatusPending, false), refund: func(r payment.RefundRequest) (*payment.RefundResponse, error) {
			return &payment.RefundResponse{RefundID: r.ExternalRefundID, Status: payment.ProviderStatusPending, Closed: true}, over
		}}
		require.NoError(t, f.pass(c, id))
		state, _ := f.refund(id)
		paid, held := f.wallet()
		require.Equal(t, "failed", state)
		require.Equal(t, []int64{before, 0}, []int64{paid, held})
		require.Equal(t, "credited", f.order(order))
		require.Equal(t, 1, c.asked, "the hold was freed without asking whether the refund had been paid")
		require.False(t, f.due())
	})

	t.Run("paid out despite a refusal", func(t *testing.T) {
		order := f.paidOrder("alipay_qr")
		before, _ := f.wallet()
		id := f.reserve(order)
		c := &refundChannel{query: paidOut("fixture-seller"), refund: func(r payment.RefundRequest) (*payment.RefundResponse, error) {
			return &payment.RefundResponse{RefundID: r.ExternalRefundID, Status: payment.ProviderStatusPending, Closed: true}, errors.New("trade has finished")
		}}
		require.NoError(t, f.pass(c, id))
		state, _ := f.refund(id)
		paid, held := f.wallet()
		require.Equal(t, "succeeded", state)
		require.Equal(t, []int64{before - refundUnits, 0}, []int64{paid, held})
		require.Equal(t, "partially_refunded", f.order(order))
	})

	t.Run("an answer about another refund frees nothing", func(t *testing.T) {
		order := f.paidOrder("wechat_native")
		id := f.reserve(order)
		other := errors.New("refused")
		c := &refundChannel{
			refund: func(payment.RefundRequest) (*payment.RefundResponse, error) {
				return &payment.RefundResponse{RefundID: "another-refund", Status: payment.ProviderStatusFailed, Closed: true}, other
			},
			query: func(payment.RefundQueryRequest) (*payment.RefundResponse, error) {
				return &payment.RefundResponse{RefundID: "another-refund", Status: payment.ProviderStatusFailed, Closed: true}, nil
			},
		}
		require.ErrorIs(t, f.pass(c, id), other)
		c.refund = accepted
		require.NoError(t, f.pass(c, id))
		state, _ := f.refund(id)
		_, held := f.wallet()
		require.Equal(t, "reserved", state)
		require.Equal(t, int64(refundUnits), held)
	})
}
