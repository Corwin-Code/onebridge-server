//go:build integration

package repository

import (
	"context"
	"database/sql"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// Some upstream migrations use the public schema explicitly. Test each path in
// a fresh database owned by the designated test role.
func TestOneBridgeFullMigrations(t *testing.T) {
	dsn := os.Getenv("ONEBRIDGE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("disposable PostgreSQL test role required")
	}
	base, e := url.Parse(dsn)
	if e != nil {
		t.Fatal(e)
	}
	admin, e := sql.Open("postgres", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = admin.Close() }()
	for _, mode := range []string{"empty", "upstream"} {
		t.Run(mode, func(t *testing.T) {
			name := "obmigration_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			if _, e := admin.Exec("CREATE DATABASE " + name); e != nil {
				t.Fatal(e)
			}
			defer func() {
				if _, e := admin.Exec("DROP DATABASE " + name); e != nil {
					t.Error(e)
				}
			}()
			uri := *base
			uri.Path = "/" + name
			db, e := sql.Open("postgres", uri.String())
			if e != nil {
				t.Fatal(e)
			}
			defer func() { _ = db.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			if mode == "upstream" {
				upstream := fstest.MapFS{}
				entries, e := fs.ReadDir(migrations.FS, ".")
				if e != nil {
					t.Fatal(e)
				}
				for _, entry := range entries {
					n := entry.Name()
					if !strings.HasSuffix(n, ".sql") || strings.Contains(n, "_onebridge_") {
						continue
					}
					b, e := migrations.FS.ReadFile(n)
					if e != nil {
						t.Fatal(e)
					}
					upstream[n] = &fstest.MapFile{Data: b}
				}
				if e := applyMigrationsFS(ctx, db, upstream); e != nil {
					t.Fatal(e)
				}
			}
			if e := ApplyMigrations(ctx, db); e != nil {
				t.Fatal(e)
			}
			var before, after int
			if e = db.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&before); e != nil {
				t.Fatal(e)
			}
			if e := ApplyMigrations(ctx, db); e != nil {
				t.Fatal(e)
			}
			if e = db.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&after); e != nil || after != before {
				t.Fatal(before, after, e)
			}
			var definitions, storefront int
			if e = db.QueryRow("SELECT (SELECT count(*) FROM ob_workbuddy_chat_models),(SELECT count(*) FROM public_pricing_catalog)").Scan(&definitions, &storefront); e != nil || definitions != 4 || storefront != 0 {
				t.Fatal(definitions, storefront, e)
			}
			var exists bool
			if e = db.QueryRow("SELECT to_regclass('public.ob_payment_events') IS NOT NULL").Scan(&exists); e != nil || !exists {
				t.Fatal(e)
			}
		})
	}
}
