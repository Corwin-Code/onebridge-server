//go:build integration

package clientbridge

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPostgresReferralAccounting(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.db.Exec(`INSERT INTO ob_payment_channels VALUES('wechat_native','wx','fixture',1,true);
 INSERT INTO user_affiliates(user_id,inviter_id) VALUES(1,2),(2,NULL);
 UPDATE users SET email='invited@example.invalid' WHERE id=1;
 INSERT INTO ob_products VALUES ('offer',10000,10000000000,999000000,true)`)
	must(err)
	pay := func() PaymentEvent {
		o, err := s.CreateOrder(ctx, 1, uuid.NewString(), "offer", "wechat_native")
		must(err)
		e := PaymentEvent{Schema: 1, Issuer: "wx", ID: uuid.NewString(), Kind: "payment.succeeded", Merchant: "fixture", OrderID: o.Order.ID, Trade: uuid.NewString(), Fen: 10000, Currency: "CNY", Occurred: time.Now().UTC()}
		must(s.ReceivePayment(ctx, e))
		must(s.FulfillOrder(ctx, e.OrderID))
		must(s.FulfillOrder(ctx, e.OrderID))
		return e
	}
	refund := func(e PaymentEvent, fen int64) {
		e.ID = uuid.NewString()
		e.RefundID = uuid.NewString()
		e.Kind = "refund.succeeded"
		e.Fen = fen
		must(s.ReserveRefund(ctx, e.OrderID, e.RefundID, fen))
		must(s.ReceivePayment(ctx, e))
		must(s.RecoverPayments(ctx))
		must(s.ReceivePayment(ctx, e))
		must(s.RecoverPayments(ctx))
	}
	check := func(want string, offset string) {
		t.Helper()
		raw, err := s.ReferralBalance(ctx, 2)
		must(err)
		var row map[string]any
		must(json.Unmarshal(raw, &row))
		if row["available_units"] != want || row["pending_offset_units"] != offset || strings.Contains(string(raw), "invited@") {
			t.Fatalf("wrong referral totals: %s", raw)
		}
	}
	first := pay()
	check("1000000000", "0")
	refund(first, 1)
	check("999900000", "0")
	_, err = s.TransferReferral(ctx, 2, uuid.NewString())
	wantFault(t, err, "commission_below_minimum")
	refund(first, 9999)
	check("0", "0")
	second := pay()
	check("1000000000", "0")
	op := uuid.NewString()
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, e := s.TransferReferral(ctx, 2, op)
			if u != "1000000000" || e != nil {
				t.Error(u, e)
			}
		}()
	}
	wg.Wait()
	check("0", "0")
	_, err = s.TransferReferral(ctx, 2, uuid.NewString())
	wantFault(t, err, "no_available_commission")
	_, err = s.db.Exec("UPDATE user_affiliates SET inviter_id=3 WHERE user_id=1")
	must(err)
	refund(second, 2500)
	check("0", "250000000")
	_, err = s.db.Exec("UPDATE user_affiliates SET inviter_id=2 WHERE user_id=1")
	must(err)
	pay()
	check("750000000", "0")
	var grant, paid int64
	must(s.db.QueryRow("SELECT available_grant,available_paid FROM ob_wallets WHERE user_id=2").Scan(&grant, &paid))
	if grant != 10*UnitsPerYuan || paid != 0 {
		t.Fatal(grant, paid)
	}
	if _, err = s.db.Exec("DELETE FROM ob_commissions"); err == nil {
		t.Fatal("ledger was mutable")
	}
}

func TestPostgresConsoleRotation(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	k, _, err := s.IssueAPIKey(ctx, 1, uuid.NewString(), "test")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := s.ListAPIKeys(ctx, 1, "", 100)
	if err != nil || len(keys.Items) != 1 || keys.Items[0].Prefix != k.Key[:16] || keys.Items[0].Created == nil {
		t.Fatal("missing list metadata", err)
	}
	op := uuid.NewString()
	if _, _, err = s.RotateAPIKey(ctx, 2, op, k.ID); err == nil {
		t.Fatal("cross-account rotation")
	}
	next, newKey, err := s.RotateAPIKey(ctx, 1, op, k.ID)
	if err != nil || !newKey || next.Key == k.Key {
		t.Fatal("failed rotation", err)
	}
	retry, created, err := s.RotateAPIKey(ctx, 1, op, k.ID)
	if err != nil || created || retry.Key != next.Key {
		t.Fatal("failed replay", err)
	}
	if _, _, err = s.RotateAPIKey(ctx, 1, uuid.NewString(), k.ID); err == nil {
		t.Fatal("stale rotation")
	}
	if _, err = s.AuthenticateDevice(ctx, k.Key); err == nil {
		t.Fatal("stale credential")
	}
	if _, err = s.AuthenticateDevice(ctx, next.Key); err != nil {
		t.Fatal(err)
	}
}

// Commission may not open a wallet beside live legacy funds or credentials.
func TestPostgresReferralTransferEnrollment(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.db.Exec(`INSERT INTO ob_payment_channels VALUES('wechat_native','wx','fixture',1,true);
 INSERT INTO user_affiliates(user_id,inviter_id) VALUES(1,2),(2,NULL);
 INSERT INTO ob_products VALUES ('offer',10000,10000000000,999000000,true)`)
	must(err)
	o, err := s.CreateOrder(ctx, 1, uuid.NewString(), "offer", "wechat_native")
	must(err)
	e := PaymentEvent{Schema: 1, Issuer: "wx", ID: uuid.NewString(), Kind: "payment.succeeded", Merchant: "fixture", OrderID: o.Order.ID, Trade: uuid.NewString(), Fen: 10000, Currency: "CNY", Occurred: time.Now().UTC()}
	must(s.ReceivePayment(ctx, e))
	must(s.FulfillOrder(ctx, e.OrderID))
	for _, legacy := range []struct{ hold, clear string }{
		{"UPDATE users SET balance=5 WHERE id=2", "UPDATE users SET balance=0 WHERE id=2"},
		{"INSERT INTO api_keys(id,user_id,status) VALUES(900,2,'active')", "UPDATE api_keys SET status='disabled' WHERE id=900"},
		{"INSERT INTO user_subscriptions(user_id,status) VALUES(2,'active')", "UPDATE user_subscriptions SET status='expired' WHERE user_id=2"},
		{"INSERT INTO payment_orders(user_id,status) VALUES(2,'PENDING')", "UPDATE payment_orders SET status='EXPIRED' WHERE user_id=2"},
	} {
		_, err = s.db.Exec(legacy.hold)
		must(err)
		_, err = s.TransferReferral(ctx, 2, uuid.NewString())
		wantFault(t, err, "legacy_balance_requires_review")
		_, err = s.db.Exec(legacy.clear)
		must(err)
	}
	var wallets, moved int
	must(s.db.QueryRow(`SELECT (SELECT count(*) FROM ob_wallets WHERE user_id=2),
 (SELECT count(*) FROM ob_commissions WHERE user_id=2 AND transfer_operation IS NOT NULL)`).Scan(&wallets, &moved))
	if wallets != 0 || moved != 0 {
		t.Fatal("a refused transfer left a wallet or a ledger entry", wallets, moved)
	}
	units, err := s.TransferReferral(ctx, 2, uuid.NewString())
	if err != nil || units != "1000000000" {
		t.Fatal(units, err)
	}
	var grant int64
	must(s.db.QueryRow("SELECT available_grant FROM ob_wallets WHERE user_id=2").Scan(&grant))
	if grant != 1000000000 {
		t.Fatal("commission did not reach the wallet", grant)
	}
}
