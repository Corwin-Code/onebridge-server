package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	_ "github.com/lib/pq"
	"io"
	"os"
	"sort"
	"time"
)

func run() (int, error) {
	day := flag.String("day", "", "Singapore YYYY-MM-DD")
	input := flag.String("statements", "", "private normalized statement JSON")
	flag.Parse()
	var statements clientbridge.Statements
	if *input != "" {
		f, e := os.Open(*input)
		if e != nil {
			return 1, e
		}
		defer func() { _ = f.Close() }()
		d := json.NewDecoder(f)
		d.DisallowUnknownFields()
		if e = d.Decode(&statements); e != nil {
			return 1, e
		}
		if d.Decode(new(any)) != io.EOF {
			return 1, errors.New("invalid statement data")
		}
	}
	dsn := os.Getenv("ONEBRIDGE_RECONCILE_DATABASE_URL")
	if dsn == "" {
		return 1, errors.New("set ONEBRIDGE_RECONCILE_DATABASE_URL")
	}
	db, e := sql.Open("postgres", dsn)
	if e != nil {
		return 1, e
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	report, e := clientbridge.Reconcile(ctx, db, *day, statements)
	if e != nil {
		return 1, e
	}
	sort.Strings(report.Issues)
	if e = json.NewEncoder(os.Stdout).Encode(report); e != nil {
		return 1, e
	}
	if len(report.Issues) > 0 {
		return 2, nil
	}
	if report.PaymentEvidence != "COMPARED" || report.UsageEvidence != "COMPARED" {
		return 3, nil
	}
	return 0, nil
}
func main() {
	code, e := run()
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
	}
	os.Exit(code)
}
