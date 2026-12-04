// Reprice a verified supplier receipt for one interrupted request.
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

func run() error {
	file := flag.String("receipt", "", "private supplier evidence JSON")
	apply := flag.Bool("apply", false, "settle verified evidence, or record an expired receipt as a discrepancy")
	flag.Parse()
	dsn := os.Getenv("ONEBRIDGE_USAGE_REVIEW_DATABASE_URL")
	if *file == "" || dsn == "" {
		return errors.New("supply -receipt and ONEBRIDGE_USAGE_REVIEW_DATABASE_URL")
	}
	f, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return errors.New("invalid receipt file")
	}
	var row clientbridge.ReviewedUsage
	d := json.NewDecoder(io.LimitReader(f, 1<<20))
	d.DisallowUnknownFields()
	if err = d.Decode(&row); err != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid evidence JSON")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	proof, err := clientbridge.ReviewUsage(ctx, db, row, *apply)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"request_id": row.Request, "receipt_id": proof.Reference, "retail_units": fmt.Sprint(proof.RetailUnits), "applied": *apply})
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
