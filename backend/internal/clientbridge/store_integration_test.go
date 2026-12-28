//go:build integration

package clientbridge

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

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

func TestPostgresBindingRotation(t *testing.T) {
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
	// The key a bind issued is kept sealed for as long as the bind can be
	// retried, and not a moment longer.
	if _, err = s.db.Exec("UPDATE ob_bind_operations SET replay_until=now()-interval '1 second' WHERE idempotency_key=$1", op); err != nil {
		t.Fatal(err)
	}
	if err = s.ForgetReplays(ctx); err != nil {
		t.Fatal(err)
	}
	var kept, live int
	if err = s.db.QueryRow(`SELECT count(*) FILTER(WHERE idempotency_key=$1 AND sealed_key IS NOT NULL),
      count(*) FILTER(WHERE idempotency_key<>$1 AND sealed_key IS NOT NULL) FROM ob_bind_operations`, op).Scan(&kept, &live); err != nil || kept != 0 || live == 0 {
		t.Fatal("sealed keys", kept, live, err)
	}
}

// The ledger is the record of what an account was charged. Its entries cannot
// be rewritten, and the balances are the sum of them.
func TestPostgresLedgerIsImmutable(t *testing.T) {
	s := integrationStore(t)
	seedFunds(t, s, 1, 10*UnitsPerYuan, 3*UnitsPerYuan)
	for _, stmt := range []string{"UPDATE ob_wallet_entries SET kind='trial'", "DELETE FROM ob_wallet_entries", "TRUNCATE ob_wallet_entries", "DELETE FROM ob_tariff_versions"} {
		if _, err := s.db.Exec(stmt); err == nil {
			t.Fatal("expected immutable history: " + stmt)
		}
	}
	var matches bool
	err := s.db.QueryRow(`SELECT (w.available_paid,w.available_grant,w.held_paid,w.held_grant)=(SUM(e.available_paid_delta),SUM(e.available_grant_delta),SUM(e.held_paid_delta),SUM(e.held_grant_delta))
      FROM ob_wallets w JOIN ob_wallet_entries e USING(user_id) WHERE w.user_id=1 GROUP BY w.user_id`).Scan(&matches)
	if err != nil || !matches {
		t.Fatal("ledger projection mismatch", err)
	}
}

// The migration that drops what only the retired prepaid path used leaves the
// database alone while that path has something unfinished: the server it
// ships with could not finish it.
func TestRetiringThePrepaidPathWaitsForItsWork(t *testing.T) {
	const migration = "278_onebridge_retire_prepaid.sql"
	before := func(t *testing.T) *Store {
		t.Helper()
		s, err := New(onebridgefixture.DatabaseBefore(t, migration), "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	pilot := func(t *testing.T, s *Store) bool {
		t.Helper()
		var there bool
		if err := s.db.QueryRow("SELECT to_regclass('ob_pilot_routes') IS NOT NULL").Scan(&there); err != nil {
			t.Fatal(err)
		}
		return there
	}
	for name, arrange := range map[string]func(*testing.T, *Store) string{
		"a request still held": func(t *testing.T, s *Store) string {
			seedFunds(t, s, 1, 10*UnitsPerYuan, 0)
			onebridgefixture.Hold(t, s.db, 1, testDevice(t, s, 1, "codex_cli").ID, "c1", UnitsPerYuan)
			return "still held"
		},
		"a pilot campaign on record": func(t *testing.T, s *Store) string {
			if _, err := s.db.Exec(`INSERT INTO ob_pilot_campaigns(id,approval_sha256,starts_at,ends_at,post_limit,total_units,account_units,five_hour_units,seven_day_units)
              VALUES (gen_random_uuid(),repeat('a',64),now(),now()+interval '1 hour',1,1,1,1,1)`); err != nil {
				t.Fatal(err)
			}
			return "pilot routes or campaigns"
		},
		"an account kept from the scheduler": func(t *testing.T, s *Store) string {
			if _, err := s.db.Exec(`INSERT INTO accounts(id,credentials,extra) VALUES (77,'{}','{"onebridge_private_only":true}')`); err != nil {
				t.Fatal(err)
			}
			return "onebridge_private_only"
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := before(t)
			reason := arrange(t, s)
			err := onebridgefixture.Apply(s.db, migration)
			if err == nil || !strings.Contains(err.Error(), reason) {
				t.Fatalf("want a refusal naming %q, got %v", reason, err)
			}
			if !pilot(t, s) {
				t.Fatal("a refused migration changed the schema")
			}
		})
	}
	// What that path finished stays, and so does what the previous release
	// reads: it runs against this schema if the server is rolled back.
	s := before(t)
	seedFunds(t, s, 1, 10*UnitsPerYuan, 0)
	onebridgefixture.SettledHold(t, s.db, 1, testDevice(t, s, 1, "codex_cli").ID, "c1", UnitsPerYuan, UnitsPerYuan/2, 10, 0, 5)
	if _, err := s.db.Exec(`INSERT INTO accounts(id,credentials,extra,deleted_at) VALUES (77,'{}','{"onebridge_private_only":true}',now())`); err != nil {
		t.Fatal(err)
	}
	if err := onebridgefixture.Apply(s.db, migration); err != nil {
		t.Fatal(err)
	}
	if pilot(t, s) {
		t.Fatal("the pilot tables are still there")
	}
	out, err := s.Summary(context.Background(), 1)
	if err != nil || len(out.Recent) != 1 || out.Held != "0" || out.Available != "950000000" {
		t.Fatalf("%+v %v", out, err)
	}
	for _, view := range []string{"ob_effective_routes", "ob_public_catalog_routes", "ob_model_accounts", "ob_route_accounts", "ob_workbuddy_chat_models"} {
		if _, err := s.db.Exec("SELECT count(*) FROM " + view); err != nil {
			t.Fatal(view, err)
		}
	}
}
