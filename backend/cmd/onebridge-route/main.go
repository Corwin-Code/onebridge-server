// Command onebridge-route stages a private tariff. Traffic requires a separate, explicit spending approval.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	_ "github.com/lib/pq"
)

var errRejected = errors.New("operator request rejected")

func privateBytes(name string, limit int64) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return nil, errRejected
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	got, err := f.Stat()
	if err != nil || !os.SameFile(info, got) || got.Mode().Perm()&0077 != 0 {
		return nil, errRejected
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errRejected
	}
	return raw, nil
}

func privateFile(name string, v any) error {
	raw, err := privateBytes(name, 65536)
	if err != nil {
		return err
	}
	return clientbridge.DecodeOperatorInput(raw, v)
}

func run() error {
	action := flag.String("action", "plan", "plan | check | apply | disable | arm | audit | review-csv | reconcile | record")
	file := flag.String("file", "", "private JSON manifest (0600)")
	base := flag.String("base", "", "private base version for disable")
	csvFile := flag.String("csv", "", "private usage export for offline review (0600)")
	auditFile := flag.String("audit", "", "private audit JSON array for offline review (0600)")
	flag.Parse()
	if *action == "review-csv" {
		var scope clientbridge.StatementScope
		if *base != "" || flag.NArg() != 0 || privateFile(*file, &scope) != nil {
			return errRejected
		}
		data, err := privateBytes(*csvFile, 16<<20)
		if err != nil {
			return errRejected
		}
		audit, err := privateBytes(*auditFile, 16<<20)
		if err != nil {
			return errRejected
		}
		report, err := clientbridge.ReviewStatement(scope, data, audit)
		if err != nil {
			return errRejected
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if *csvFile != "" || *auditFile != "" {
		return errRejected
	}
	dsn := os.Getenv("ONEBRIDGE_ROUTE_DATABASE_URL")
	if dsn == "" || flag.NArg() != 0 {
		return errRejected
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if *action == "audit" && *base != "" && *file == "" {
		rows, e := clientbridge.PilotAudit(ctx, db, *base)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(rows)
	}
	if *action == "disable" && *base != "" && *file == "" {
		return clientbridge.DisablePrivateRoute(ctx, db, *base)
	}
	if *action == "arm" && *base == "" {
		var b clientbridge.PilotBudget
		if err = privateFile(*file, &b); err != nil {
			return err
		}
		return clientbridge.ArmPilot(ctx, db, b)
	}
	if (*action == "reconcile" || *action == "record") && *base == "" {
		var row clientbridge.PilotStatement
		if err = privateFile(*file, &row); err != nil {
			return err
		}
		match, e := clientbridge.ReconcilePilot(ctx, db, row, *action == "record")
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(match)
	}
	if *base != "" || (*action != "check" && *action != "plan" && *action != "apply") {
		return errRejected
	}
	var p clientbridge.PrivateRoute
	if err = privateFile(*file, &p); err != nil {
		return err
	}
	state, err := clientbridge.ConfigurePrivateRoute(ctx, db, p, *action == "apply")
	if err != nil {
		return err
	}
	if err = json.NewEncoder(os.Stdout).Encode(state); err != nil {
		return err
	}
	if *action == "check" && !state.Installed {
		return errRejected
	}
	return nil
}

func main() {
	if run() != nil {
		// Database and decoder errors can contain credentials or private pricing.
		fmt.Fprintln(os.Stderr, "operation failed; check manifest, eligibility and catalog revision")
		os.Exit(1)
	}
}
