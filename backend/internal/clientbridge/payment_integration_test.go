//go:build integration

package clientbridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/google/uuid"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPostgresPaymentProofAndRefund(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, err := s.db.Exec(`INSERT INTO ob_payment_channels VALUES('wechat_native','wx','fixture-merchant',1,true);
 INSERT INTO ob_products VALUES ('100',10000,10000000000,50000000,true)`)
	if err != nil {
		t.Fatal(err)
	}
	op := uuid.NewString()
	o, err := s.CreateOrder(ctx, 1, op, "100", "wechat_native")
	if err != nil || !o.Created {
		t.Fatal(o, err)
	}
	again, err := s.CreateOrder(ctx, 1, op, "100", "wechat_native")
	if err != nil || again.Created || again.Order.ID != o.Order.ID {
		t.Fatal(again, err)
	}
	if _, e := s.Order(ctx, 2, o.Order.ID); e == nil {
		t.Fatal("other user could read order")
	}
	if _, e := s.SaveQR(ctx, 1, o.Order.ID, "fixture-qr"); e != nil {
		t.Fatal(e)
	}
	wantFault(t, s.FulfillOrder(ctx, o.Order.ID), "awaiting_payment_evidence")
	if _, err = s.db.Exec("UPDATE ob_topup_orders SET expires_at=now()-interval '1 minute' WHERE id=$1", o.Order.ID); err != nil {
		t.Fatal(err)
	}
	old, e := s.Order(ctx, 1, o.Order.ID)
	if e != nil || old.State != "expired" {
		t.Fatal(old, e)
	}
	if _, e := s.db.Exec("UPDATE ob_payment_channels SET enabled=false WHERE method='wechat_native'"); e != nil {
		t.Fatal(e)
	}
	_, e = s.CreateOrder(ctx, 1, uuid.NewString(), "100", "wechat_native")
	wantFault(t, e, "channel_unavailable")
	ev := PaymentEvent{Schema: 1, Issuer: "wx", ID: "payment-1", Kind: "payment.succeeded", Merchant: "fixture-merchant", OrderID: o.Order.ID, Trade: "channel-sale", Fen: 10000, Currency: "CNY", Occurred: time.Now().UTC()}
	wrong := ev
	wrong.Fen++
	wantFault(t, s.ReceivePayment(ctx, wrong), "payment_conflict")
	key := RelayKey{ID: "fixture", Issuer: ev.Issuer, Merchant: ev.Merchant, Secret: []byte(strings.Repeat("x", 32))}
	raw, e := json.Marshal(ev)
	if e != nil {
		t.Fatal(e)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	deliver := func(nonce string, body []byte) error {
		sum := sha256.Sum256(raw)
		mac := hmac.New(sha256.New, key.Secret)
		_, _ = mac.Write([]byte(strings.Join([]string{"OB1", "POST", RelayPath, key.ID, ts, nonce, hex.EncodeToString(sum[:])}, "\n")))
		return s.Relay(ctx, key, ts, nonce, hex.EncodeToString(mac.Sum(nil)), body)
	}
	nonce := uuid.NewString()
	wantFault(t, deliver(nonce, append(append([]byte{}, raw...), ' ')), "invalid_relay")
	if e = deliver(nonce, raw); e != nil {
		t.Fatal(e)
	}
	wantFault(t, deliver(nonce, raw), "relay_nonce_reused")
	if e = deliver(uuid.NewString(), raw); e != nil {
		t.Fatal(e)
	}
	pending, e := s.Order(ctx, 1, o.Order.ID)
	if e != nil || pending.State != "paid_pending_credit" {
		t.Fatal(pending, e)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := s.FulfillOrder(ctx, o.Order.ID); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if e = s.RecoverPayments(ctx); e != nil {
		t.Fatal(e)
	}
	ticketID := uuid.NewString()
	if _, e = s.RequestRefund(ctx, 2, o.Order.ID, ticketID, 2500); e == nil {
		t.Fatal("other user requested refund")
	}
	ticket, e := s.RequestRefund(ctx, 1, o.Order.ID, ticketID, 2500)
	if e != nil || ticket.State != "requested" {
		t.Fatal(ticket, e)
	}
	if e = s.ReviewRefund(ctx, ticketID, true); e != nil {
		t.Fatal(e)
	}
	if e = s.ReviewRefund(ctx, ticketID, true); e != nil {
		t.Fatal(e)
	}
	wantFault(t, s.ReviewRefund(ctx, ticketID, false), "refund_already_reviewed")
	sum := sha256.Sum256([]byte(ticketID))
	refundID := o.Order.ID + "-refund-" + hex.EncodeToString(sum[:12])
	refund := ev
	refund.ID = "refund-one"
	refund.Kind = "refund.succeeded"
	refund.Fen = 2500
	refund.RefundID = refundID
	if e = s.ReceivePayment(ctx, refund); e != nil {
		t.Fatal(e)
	}
	if e = s.RecoverPayments(ctx); e != nil {
		t.Fatal(e)
	}
	if e = s.ReceivePayment(ctx, refund); e != nil {
		t.Fatal(e)
	}
	if e = s.RecoverPayments(ctx); e != nil {
		t.Fatal(e)
	}
	wantFault(t, s.ReserveRefund(ctx, o.Order.ID, "too-much", 7501), "refund_exceeds_order")
	var paid, grant, held int64
	e = s.db.QueryRow("SELECT available_paid,available_grant,held_paid FROM ob_wallets WHERE user_id=1").Scan(&paid, &grant, &held)
	// A quarter of the cash went back, and with it a quarter of the product's ¥0.5 grant.
	if e != nil || paid != 75*UnitsPerYuan || grant != 37500000 || held != 0 {
		t.Fatal(paid, grant, held, e)
	}
	day := ev.Occurred.In(time.FixedZone("Singapore", 8*3600)).Format("2006-01-02")
	statement := []StatementPayment{{Order: o.Order.ID, Trade: ev.Trade, Fen: 10000}, {Order: o.Order.ID, Trade: ev.Trade, Refund: refundID, Fen: 2500}}
	usage := []StatementUsage{}
	report, e := Reconcile(ctx, s.db, day, Statements{Payments: &statement, Usage: &usage})
	if e != nil || len(report.Issues) > 0 {
		t.Fatal(report, e)
	}
	statement[0].Fen++
	report, e = Reconcile(ctx, s.db, day, Statements{Payments: &statement})
	if e != nil || len(report.Issues) != 1 || report.UsageEvidence != "NOT_PROVIDED" {
		t.Fatal(report, e)
	}

}

func TestTrialBudgetAcrossAccounts(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, e := s.db.Exec(`INSERT INTO ob_trial_campaigns VALUES('welcome',true,500000000,now()-interval '1 day',now()+interval '1 day');
 INSERT INTO ob_trial_eligibility VALUES ('welcome',1,'invite-1'),('welcome',2,'invite-2')`)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for _, id := range []int64{1, 2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := s.GrantTrial(ctx, id, "welcome", uuid.NewString())
			if e != nil {
				wantFault(t, e, "trial_budget_exhausted")
			}
		}()
	}
	wg.Wait()
	var user int64
	var op string
	if e = s.db.QueryRow("SELECT user_id,idempotency_key FROM ob_trial_grants").Scan(&user, &op); e != nil {
		t.Fatal(e)
	}
	v, e := s.GrantTrial(ctx, user, "welcome", op)
	if e != nil || v.Units != "500000000" {
		t.Fatal(v, e)
	}
	var granted, paid int64
	if e = s.db.QueryRow("SELECT available_grant,available_paid FROM ob_wallets WHERE user_id=$1", user).Scan(&granted, &paid); e != nil || granted != 5*UnitsPerYuan || paid != 0 {
		t.Fatal(granted, paid, e)
	}
	_, e = s.GrantTrial(ctx, user, "welcome", uuid.NewString())
	wantFault(t, e, "trial_already_claimed")
	_, e = s.GrantTrial(ctx, 3, "welcome", uuid.NewString())
	wantFault(t, e, "trial_ineligible")
	_, e = s.db.Exec(`INSERT INTO ob_trial_campaigns VALUES('other',true,500000000,now()-interval '1 day',now()+interval '1 day');
 INSERT INTO ob_trial_eligibility VALUES ('other',3,'verified-invite');UPDATE users SET balance=3 WHERE id=3;UPDATE users SET balance=0 WHERE id=3;`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.GrantTrial(ctx, 3, "other", uuid.NewString())
	wantFault(t, e, "legacy_balance_requires_review")
	var count int
	if e = s.db.QueryRow("SELECT count(*) FROM ob_wallet_entries WHERE kind='trial'").Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
}
