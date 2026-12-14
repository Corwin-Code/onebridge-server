// Command onebridge-route stages a private tariff. It cannot enable traffic.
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

var rejected = errors.New("operator request rejected")

func privateFile(name string, v any) error {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 65536 {
		return rejected
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	got, err := f.Stat()
	if err != nil || !os.SameFile(info, got) || got.Mode().Perm()&0077 != 0 {
		return rejected
	}
	raw, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(raw) > 65536 {
		return rejected
	}
	return clientbridge.DecodeOperatorInput(raw, v)
}

func run() error {
	action := flag.String("action", "plan", "plan | check | apply | disable")
	file := flag.String("file", "", "private JSON manifest (0600)")
	base := flag.String("base", "", "private base version for disable")
	flag.Parse()
	dsn := os.Getenv("ONEBRIDGE_ROUTE_DATABASE_URL")
	if dsn == "" || flag.NArg() != 0 {
		return rejected
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if *action == "disable" && *base != "" && *file == "" {
		return clientbridge.DisablePrivateRoute(ctx, db, *base)
	}
	if *base != "" || (*action != "check" && *action != "plan" && *action != "apply") {
		return rejected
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
		return rejected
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
