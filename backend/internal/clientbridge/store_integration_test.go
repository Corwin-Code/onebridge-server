//go:build integration

package clientbridge

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/google/uuid"
)

func integrationStore(t *testing.T) *Store {
	t.Helper()
	db := onebridgefixture.Database(t)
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
	onebridgefixture.PublishFixture(t, s.db, "fixture")
	ctx := context.Background()
	seedFunds(t, s, 1, 10*UnitsPerYuan, 0)
	device := testDevice(t, s, 1, "claude_code")
	a := Admission{UserID: 1, BindingID: device.ID, TariffVersion: "v1", BodyHash: digest("body"), OutputCap: 4096, Hold: UnitsPerYuan, EvidenceDeadline: time.Now().Add(time.Hour)}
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
		wantFault(t, s.Dispatch(ctx, id, digest("changed"), a.OutputCap), "dispatch_unavailable")
		wantFault(t, s.Dispatch(ctx, id, a.BodyHash, a.OutputCap+1), "dispatch_unavailable")
		if err := s.Dispatch(ctx, id, a.BodyHash, a.OutputCap); err != nil {
			t.Fatal(err)
		}
		wantFault(t, s.Dispatch(ctx, id, a.BodyHash, a.OutputCap), "dispatch_unavailable")
		if err := s.MarkUncertain(ctx, id); err != nil {
			t.Fatal(err)
		}
		wantFault(t, s.Settle(ctx, id, nil), "awaiting_evidence")
		r := &Receipt{Reference: "fixture/" + id, RetailUnits: UnitsPerYuan / 10}
		if err := s.Settle(ctx, id, r); err != nil {
			t.Fatal(err)
		}
		if err := s.Settle(ctx, id, r); err != nil {
			t.Fatal(err)
		}
	}
	summary, err := s.Summary(ctx, 1)
	if err != nil || summary.Available != "900000000" || summary.Held != "0" || summary.Spent != "100000000" || summary.Savings != nil || len(summary.Recent) != 10 {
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

// A hold that never led to a dispatch is released once its handler is certainly
// gone. A dispatched one waits for its deadline, and a hold that cannot be
// released does not keep the others waiting.
func TestPostgresIdleAndBlockedHolds(t *testing.T) {
	s := integrationStore(t)
	onebridgefixture.PublishFixture(t, s.db, "fixture")
	ctx := context.Background()
	seedFunds(t, s, 1, 10*UnitsPerYuan, 0)
	device := testDevice(t, s, 1, "claude_code")
	a := Admission{UserID: 1, BindingID: device.ID, TariffVersion: "v1", BodyHash: digest("body"), OutputCap: 4096, Hold: UnitsPerYuan, EvidenceDeadline: time.Now().Add(24 * time.Hour)}
	reserve := func() string {
		t.Helper()
		a.RequestID = uuid.NewString()
		id, err := s.Reserve(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	state := func(id string) (out string) {
		t.Helper()
		if err := s.db.QueryRow("SELECT state FROM ob_reservations WHERE id=$1", id).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	abandoned, recent, sent := reserve(), reserve(), reserve()
	if err := s.Dispatch(ctx, sent, a.BodyHash, a.OutputCap); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE ob_reservations SET created_at=now()-interval '16 minutes' WHERE id IN ($1,$2)", abandoned, sent)
	// The dispatched hold is due first and must not take the only place in
	// the batch.
	exec("UPDATE ob_reservations SET deadline=now()+interval '1 hour' WHERE id=$1", sent)
	if err := s.ReleaseExpired(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got := []string{state(abandoned), state(recent), state(sent)}; got[0] != "released" || got[1] != "reserved" || got[2] != "dispatching" {
		t.Fatalf("abandoned, recent, sent: %v", got)
	}

	// The oldest expired hold cannot be released: its ledger entry is taken.
	exec("UPDATE ob_reservations SET deadline=now()-interval '1 hour' WHERE id=$1", sent)
	exec("UPDATE ob_reservations SET deadline=now() WHERE id=$1", recent)
	exec("INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES(1,$1,'trial',1)", "terminal/"+sent)
	if err := s.ReleaseExpired(ctx, 10); err == nil {
		t.Fatal("a hold that could not be released went unreported")
	}
	if got := []string{state(sent), state(recent)}; got[0] != "dispatching" || got[1] != "released" {
		t.Fatalf("blocked, next: %v", got)
	}
}
func TestPostgresBindingRotationAndCrossToolTrial(t *testing.T) {
	s := integrationStore(t)
	onebridgefixture.PublishFixture(t, s.db, "fixture")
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
	page, err := s.Devices(ctx, 1, "", 50, true)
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
	second, err := s.Reserve(ctx, a)
	if err != nil {
		t.Fatal("commercial grant with enough available funds must allow independent holds", err)
	}
	if err = s.Settle(ctx, second, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.Dispatch(ctx, id, a.BodyHash, a.OutputCap); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE ob_reservations SET deadline=now() WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	wantFault(t, s.Settle(ctx, id, &Receipt{Reference: "late", RetailUnits: 1}), "settlement_conflict")
	if err = s.ReleaseExpired(ctx, 10); err != nil {
		t.Fatal(err)
	}
	wantFault(t, s.Settle(ctx, id, &Receipt{Reference: "late", RetailUnits: 1}), "settlement_conflict")
	out, err := s.Summary(ctx, 1)
	if err != nil || out.Available != "300000000" || out.Held != "0" {
		t.Fatal(out, err)
	}
}
