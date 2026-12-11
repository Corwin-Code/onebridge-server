//go:build integration

package clientbridge

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func TestInvoiceEligibilityAndOwnership(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, err := s.db.Exec("INSERT INTO ob_payment_channels VALUES('wechat_native','issuer','merchant',1,true)")
	if err != nil {
		t.Fatal(err)
	}
	makeOrder := func(product string) string {
		order, e := s.CreateOrder(ctx, 1, uuid.NewString(), product, "wechat_native")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.db.Exec("UPDATE ob_topup_orders SET state='credited' WHERE id=$1", order.Order.ID); e != nil {
			t.Fatal(e)
		}
		return order.Order.ID
	}
	exact, above := makeOrder("cny-500"), makeOrder("cny-1000")
	if err = s.RequestInvoice(ctx, 1, exact); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("INSERT INTO ob_refunds(id,order_id,amount_fen,paid_units,state) VALUES('one-fen',$1,1,0,'succeeded')", exact); err != nil {
		t.Fatal(err)
	}
	wantFault(t, s.RequestInvoice(ctx, 1, exact), "order_not_eligible_for_online_invoice")
	wantFault(t, s.RequestInvoice(ctx, 2, above), "not_found")
	for i := 0; i < 2; i++ {
		if err = s.RequestInvoice(ctx, 1, above); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err = s.db.QueryRow("SELECT count(*) FROM ob_invoice_requests").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	_, err = s.InvoiceDocument(ctx, 1, above)
	wantFault(t, err, "not_found")
	_, err = s.db.Exec("INSERT INTO ob_refunds(id,order_id,amount_fen,paid_units,state) VALUES('test-refund',$1,50000,0,'reserved')", above)
	if err != nil {
		t.Fatal(err)
	}
	wantFault(t, s.RequestInvoice(ctx, 1, above), "order_not_eligible_for_online_invoice")
	orders, err := s.BillingOrders(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		ID    string `json:"order_id"`
		State string `json:"invoice_state"`
	}
	if err = json.Unmarshal(orders, &rows); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.ID == above && r.State == "review" {
			found = true
		}
	}
	if !found {
		t.Fatal("refund did not flag invoice for review")
	}
	_, err = s.db.Exec("INSERT INTO ob_invoice_documents VALUES($1,'issuer-test',now(),$2)", above, []byte("%PDF-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.InvoiceDocument(ctx, 2, above)
	wantFault(t, err, "not_found")
	pdf, err := s.InvoiceDocument(ctx, 1, above)
	if err != nil || string(pdf) != "%PDF-fixture" {
		t.Fatal(err)
	}
}

func TestReferralTransferConcurrentAndCurrency(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, err := s.db.Exec(`CREATE TABLE user_affiliates(user_id bigint PRIMARY KEY,aff_quota numeric,aff_frozen_quota numeric,aff_history_quota numeric,updated_at timestamptz);
CREATE TABLE user_affiliate_ledger(id bigserial PRIMARY KEY,user_id bigint,action text,amount numeric,aff_quota_after numeric,aff_frozen_quota_after numeric,aff_history_quota_after numeric,created_at timestamptz,updated_at timestamptz);
INSERT INTO user_affiliates VALUES (1,2.50,1,3.50,now()),(2,1,0,1,now())`)
	if err != nil {
		t.Fatal(err)
	}
	seedFunds(t, s, 1, 0, 0)
	_, err = s.db.Exec(`INSERT INTO ob_wallet_imports SELECT 1,'test',decode(repeat('01',32),'hex'),'USD',0,0,7.20,id,'fixture' FROM ob_wallet_entries WHERE user_id=1 LIMIT 1`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.TransferReferral(ctx, 2, uuid.NewString())
	wantFault(t, err, "referral_currency_requires_review")
	op := uuid.NewString()
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, e := s.TransferReferral(ctx, 1, op)
			if e != nil || u != "1800000000" {
				t.Error(u, e)
			}
		}()
	}
	wg.Wait()
	var transfers, ledger, available int64
	var frozen bool
	err = s.db.QueryRow(`SELECT (SELECT count(*) FROM ob_referral_transfers),(SELECT count(*) FROM user_affiliate_ledger),available_grant,(SELECT aff_frozen_quota=1 AND aff_quota=0 FROM user_affiliates WHERE user_id=1) FROM ob_wallets WHERE user_id=1`).Scan(&transfers, &ledger, &available, &frozen)
	if err != nil || transfers != 1 || ledger != 1 || available != 1800000000 || !frozen {
		t.Fatal(transfers, ledger, available, frozen, err)
	}
	_, err = s.TransferReferral(ctx, 1, uuid.NewString())
	wantFault(t, err, "no_available_commission")
}

func TestAccountPreferencesAndGeneralKeys(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	pref, e := s.BalanceAlert(ctx, 1)
	if e != nil || pref.Enabled || pref.ThresholdFen != 5000 {
		t.Fatal("default balance alert invalid", e)
	}
	if e = s.SaveBalanceAlert(ctx, 1, true, 5000); e != nil {
		t.Fatal(e)
	}
	pref, e = s.BalanceAlert(ctx, 1)
	if e != nil || !pref.Enabled || !pref.Low {
		t.Fatal("expected low alert", e)
	}
	seedFunds(t, s, 1, 50*UnitsPerYuan, 0)
	pref, e = s.BalanceAlert(ctx, 1)
	if e != nil || pref.Low {
		t.Fatal("incorrect CNY threshold comparison", e)
	}
	if e = s.SaveBalanceAlert(ctx, 1, false, 1234); e != nil {
		t.Fatal(e)
	}
	pref, e = s.BalanceAlert(ctx, 1)
	if e != nil || pref.ThresholdFen != 1234 || pref.Enabled {
		t.Fatal("preferences did not persist", e)
	}
	wantFault(t, s.SaveBalanceAlert(ctx, 1, true, 0), "invalid_threshold")
	op := uuid.NewString()
	key, created, e := s.IssueAPIKey(ctx, 1, op, "Build workstation")
	if e != nil || !created {
		t.Fatal("issue failed", e)
	}
	replay, created, e := s.IssueAPIKey(ctx, 1, op, "Build workstation")
	if e != nil || created || key.Key != replay.Key {
		t.Fatal("idempotent retry failed", e)
	}
	for _, wb := range []bool{true, false} {
		page, e := s.Devices(ctx, 1, "", 50, wb)
		if e != nil || len(page.Items) != 0 {
			t.Fatal("legacy tool list changed", e)
		}
	}
	page, e := s.ListAPIKeys(ctx, 1, "", 50)
	if e != nil || len(page.Items) != 1 || page.Items[0].Tool != "universal" {
		t.Fatal("console key missing", e)
	}
	if e = s.Revoke(ctx, 1, key.ID); e != nil {
		t.Fatal(e)
	}
	_, e = s.AuthenticateDevice(ctx, key.Key)
	wantFault(t, e, "invalid_device_key")
}
