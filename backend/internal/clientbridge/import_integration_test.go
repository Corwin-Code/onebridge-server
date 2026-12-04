//go:build integration

package clientbridge

import (
	"context"
	"testing"
)

func TestPostgresImportReviewedBalances(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	if _, e := s.db.Exec("UPDATE users SET balance=10 WHERE id=1; UPDATE users SET balance=100 WHERE id=2; UPDATE users SET balance=-1 WHERE id=3"); e != nil {
		t.Fatal(e)
	}
	usd := ImportRow{User: 1, Currency: "USD", Paid: "8.75", Grant: "1.25", Rate: "7.20", Evidence: "local-reviewed-1"}
	cny := ImportRow{User: 2, Currency: "CNY", Paid: "100", Grant: "0", Rate: "1", Evidence: "local-reviewed-2"}
	for _, tc := range []struct {
		row         ImportRow
		paid, grant string
	}{{usd, "6300000000", "900000000"}, {cny, "10000000000", "0"}} {
		for _, apply := range []bool{false, true} {
			out, e := ApplyImport(ctx, s.db, "v1", tc.row, apply)
			want := "ready"
			if apply {
				want = "applied"
			}
			if e != nil || out.State != want || out.Paid != tc.paid || out.Grant != tc.grant {
				t.Fatal(out, e)
			}
		}
		out, e := ApplyImport(ctx, s.db, "v1", tc.row, true)
		if e != nil || out.State != "already_applied" {
			t.Fatal(out, e)
		}
	}
	if _, e := s.db.Exec("UPDATE users SET balance=1 WHERE id=1"); e == nil {
		t.Fatal("legacy credit after import")
	}
	usd.Grant = "0"
	out, e := ApplyImport(ctx, s.db, "v1", usd, true)
	if e != nil || out.State != "snapshot_conflict" {
		t.Fatal(out, e)
	}
	usd.User = 3
	out, e = ApplyImport(ctx, s.db, "v1", usd, true)
	if e != nil || out.State != "balance_or_unit_mismatch" {
		t.Fatal(out, e)
	}
	var n int
	if e = s.db.QueryRow("SELECT count(*) FROM ob_wallets").Scan(&n); e != nil || n != 2 {
		t.Fatal(n, e)
	}
}
