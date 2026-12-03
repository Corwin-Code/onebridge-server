//go:build integration

package clientbridge

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
)

func integrationStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("ONEBRIDGE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ONEBRIDGE_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	uri, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := "obtest_" + fmt.Sprintf("%x", uuid.New())
	if _, err = admin.Exec("CREATE SCHEMA " + name); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, e := admin.Exec("DROP SCHEMA " + name + " CASCADE")
		if e != nil {
			t.Error(e)
		}
		admin.Close()
	})
	q := uri.Query()
	q.Set("search_path", name)
	uri.RawQuery = q.Encode()
	db, err := sql.Open("postgres", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(20)
	_, err = db.Exec(`CREATE TABLE users(id BIGINT PRIMARY KEY,status TEXT DEFAULT 'active',deleted_at TIMESTAMPTZ,balance NUMERIC(20,8) DEFAULT 0,frozen_balance NUMERIC(20,8) DEFAULT 0);
      CREATE TABLE groups(id BIGINT PRIMARY KEY,is_exclusive BOOLEAN DEFAULT false,status TEXT DEFAULT 'active',deleted_at TIMESTAMPTZ,subscription_type TEXT DEFAULT 'standard');
      CREATE TABLE api_keys(id BIGINT PRIMARY KEY,user_id BIGINT,status TEXT,deleted_at TIMESTAMPTZ);
      CREATE TABLE user_allowed_groups(group_id BIGINT,user_id BIGINT);
      CREATE TABLE user_subscriptions(user_id BIGINT,status TEXT,deleted_at TIMESTAMPTZ);
      CREATE TABLE payment_orders(user_id BIGINT,status TEXT);
      INSERT INTO users(id) VALUES (1),(2),(3);INSERT INTO groups(id) VALUES(1);`)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"253_onebridge_wallet.sql", "254_onebridge_devices.sql", "255_onebridge_import.sql"} {
		raw, e := migrations.FS.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(raw)); e != nil {
			t.Fatal(file, e)
		}
	}
	_, err = db.Exec(`INSERT INTO ob_tariff_versions(version,group_id,tool,protocol,model,purchase_unit,source_quote,exchange_rate,multiplier,retail_bands,rules,effective_at)
      VALUES ('v1',1,'claude_code','messages','fixture','USD','{}',7.2,1,'[{"max_context_tokens_inclusive":null,"input_units_per_million":"1000000","output_units_per_million":"2000000"}]','{}',now()),
      ('c1',1,'codex_cli','responses','fixture','USD','{}',7.2,1,'[{"max_context_tokens_inclusive":null,"input_units_per_million":"1000000","output_units_per_million":"2000000"}]','{}',now());
      INSERT INTO ob_routes(tariff_version,enabled,trial_available) VALUES ('v1',true,true),('c1',true,true)`)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func seedFunds(t *testing.T, s *Store, user, paid, grant int64) {
	t.Helper()
	ctx := context.Background()
	if err := s.transaction(ctx, func(tx *sql.Tx) error { _, err := credit(ctx, tx, user, "opening", "fixture", paid, grant); return err }); err != nil {
		t.Fatal(err)
	}
}
func wantFault(t *testing.T, err error, reason string) {
	t.Helper()
	var f *Fault
	if !errors.As(err, &f) || f.Reason != reason {
		t.Fatalf("want %s, got %v", reason, err)
	}
}
func testDevice(t *testing.T, s *Store, user int64, tool string) BoundDevice {
	t.Helper()
	d, new, err := s.Bind(context.Background(), user, uuid.NewString(), DeviceBind{Installation: uuid.NewString(), Tool: tool})
	if !new || err != nil {
		t.Fatal(err)
	}
	return d
}
func TestPostgresReservationConcurrencyAndRecovery(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	seedFunds(t, s, 1, 100*UnitsPerYuan, 0)
	device := testDevice(t, s, 1, "claude_code")
	a := Admission{UserID: 1, BindingID: device.ID, TariffVersion: "v1", BodyHash: digest("body"), OutputCap: 4096, Hold: 10 * UnitsPerYuan, EvidenceDeadline: time.Now().Add(time.Hour)}
	results := make(chan string, 100)
	errs := make(chan error, 100)
	ready := make(chan struct{})
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ready
			req := a
			req.RequestID = uuid.NewString()
			id, e := s.Reserve(ctx, req)
			if e == nil {
				results <- id
				return
			}
			var f *Fault
			if !errors.As(e, &f) || (f.Status != 402 && f.Status != 429) {
				errs <- e
			}
		}()
	}
	close(ready)
	wg.Wait()
	close(results)
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	if len(results) != 10 {
		t.Fatalf("admitted %d", len(results))
	}
	for id := range results {
		if err := s.Dispatch(ctx, id); err != nil {
			t.Fatal(err)
		}
		wantFault(t, s.Dispatch(ctx, id), "dispatch_unavailable")
		if err := s.MarkUncertain(ctx, id); err != nil {
			t.Fatal(err)
		}
		wantFault(t, s.Settle(ctx, id, nil), "awaiting_evidence")
		r := &Receipt{Reference: "fixture/" + id, RetailUnits: UnitsPerYuan}
		if err := s.Settle(ctx, id, r); err != nil {
			t.Fatal(err)
		}
		if err := s.Settle(ctx, id, r); err != nil {
			t.Fatal(err)
		}
	}
	summary, err := s.Summary(ctx, 1)
	if err != nil || summary.Available != "9000000000" || summary.Held != "0" || summary.Spent != "1000000000" || summary.Savings != nil || len(summary.Recent) != 10 {
		t.Fatalf("%+v %v", summary, err)
	}
	for _, stmt := range []string{"UPDATE ob_wallet_entries SET kind='trial'", "DELETE FROM ob_tariff_versions", "TRUNCATE ob_wallet_entries"} {
		if _, err := s.db.Exec(stmt); err == nil {
			t.Fatal("expected immutable history")
		}
	}
	var matches bool
	err = s.db.QueryRow(`SELECT (w.available_paid,w.available_grant,w.held_paid,w.held_grant)=(SUM(e.available_paid_delta),SUM(e.available_grant_delta),SUM(e.held_paid_delta),SUM(e.held_grant_delta))
      FROM ob_wallets w JOIN ob_wallet_entries e USING(user_id) WHERE w.user_id=1 GROUP BY w.user_id`).Scan(&matches)
	if err != nil || !matches {
		t.Fatal("ledger projection mismatch", err)
	}
}
func TestPostgresBindingRotationAndCrossToolTrial(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	op := uuid.NewString()
	in := DeviceBind{Installation: uuid.NewString(), Tool: "claude_code"}
	first, _, err := s.Bind(ctx, 1, op, in)
	if err != nil {
		t.Fatal(err)
	}
	replay, created, err := s.Bind(ctx, 1, op, in)
	if err != nil || created || first != replay {
		t.Fatal("bind retry", err)
	}
	page, err := s.Devices(ctx, 1, "", 50)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != first.ID {
		t.Fatal("list", err)
	}
	in.Rotate = true
	in.Expected = first.ID
	next, _, err := s.Bind(ctx, 1, uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = s.Bind(ctx, 1, uuid.NewString(), in)
	wantFault(t, err, "binding_changed")
	_, err = s.CheckDevice(ctx, 1, "", first.Key)
	wantFault(t, err, "invalid_device_key")
	_, err = s.CheckDevice(ctx, 2, next.ID, "")
	wantFault(t, err, "not_found")
	_, err = s.CheckDevice(ctx, 2, "", next.Key)
	wantFault(t, err, "invalid_device_key")
	if err = s.Revoke(ctx, 1, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CheckDevice(ctx, 1, next.ID, next.Key); err != nil {
		t.Fatal(err)
	}
	seedFunds(t, s, 1, 0, 3*UnitsPerYuan)
	other := testDevice(t, s, 1, "codex_cli")
	a := Admission{UserID: 1, BindingID: next.ID, TariffVersion: "v1", RequestID: "one", BodyHash: digest("x"), Hold: 10000, OutputCap: 2048, EvidenceDeadline: time.Now().Add(time.Hour)}
	id, err := s.Reserve(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	a.RequestID = "two"
	a.BindingID = other.ID
	a.TariffVersion = "c1"
	_, err = s.Reserve(ctx, a)
	wantFault(t, err, "concurrency_limited")
	if err = s.Dispatch(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE ob_reservations SET deadline=now() WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if err = s.ReleaseExpired(ctx, 10); err != nil {
		t.Fatal(err)
	}
	wantFault(t, s.Settle(ctx, id, &Receipt{Reference: "late", RetailUnits: 1}), "settlement_conflict")
	out, err := s.Summary(ctx, 1)
	if err != nil || out.Available != "300000000" || out.Held != "0" {
		t.Fatal(out, err)
	}
}
