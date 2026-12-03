// onebridge-import reads a reviewed JSON array and emits one decision per account.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	_ "github.com/lib/pq"
	"io"
	"os"
	"time"
)

func main() { os.Exit(run()) }
func run() int {
	file := flag.String("manifest", "", "reviewed JSON array of account balances")
	version := flag.String("version", "", "immutable migration version")
	apply := flag.Bool("apply", false, "apply eligible rows with legacy writers quiesced")
	flag.Parse()
	dsn := os.Getenv("ONEBRIDGE_IMPORT_DATABASE_URL")
	if *file == "" || *version == "" || dsn == "" {
		fmt.Fprintln(os.Stderr, "Set the manifest, version and ONEBRIDGE_IMPORT_DATABASE_URL.")
		return 2
	}
	f, e := os.Open(*file)
	if e != nil {
		fmt.Fprintln(os.Stderr, "Cannot read manifest.")
		return 2
	}
	defer func() { _ = f.Close() }()
	var rows []clientbridge.ImportRow
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if e = d.Decode(&rows); e != nil || d.Decode(new(any)) != io.EOF || len(rows) == 0 {
		fmt.Fprintln(os.Stderr, "Invalid import manifest.")
		return 2
	}
	seen := map[int64]bool{}
	for _, r := range rows {
		if seen[r.User] {
			fmt.Fprintln(os.Stderr, "Duplicate account in manifest.")
			return 2
		}
		seen[r.User] = true
	}
	db, e := sql.Open("postgres", dsn)
	if e != nil {
		return 2
	}
	defer func() { _ = db.Close() }()
	status := 0
	out := json.NewEncoder(os.Stdout)
	for _, r := range rows {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		result, e := clientbridge.ApplyImport(ctx, db, *version, r, *apply)
		cancel()
		if e != nil {
			fmt.Fprintf(os.Stderr, "Database operation failed for user %d.\n", r.User)
			return 2
		}
		if e = out.Encode(result); e != nil {
			return 2
		}
		if result.State != "ready" && result.State != "already_applied" && result.State != "applied" {
			status = 1
		}
	}
	return status
}
