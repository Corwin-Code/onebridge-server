//go:build integration

package onebridgefixture

import (
	"database/sql"
	"fmt"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"net/url"
	"os"
	"testing"
)

// Database is a schema of its own with every OneBridge migration applied.
func Database(t *testing.T) *sql.DB {
	t.Helper()
	return DatabaseBefore(t, "")
}

// Apply runs one migration as the server does: all of it, or none.
func Apply(db *sql.DB, file string) error {
	raw, err := migrations.FS.ReadFile(file)
	if err != nil {
		return err
	}
	_, err = db.Exec(string(raw))
	return err
}

// DatabaseBefore is the schema as it stood before the named migration, for a
// test of what that migration does to it.
func DatabaseBefore(t *testing.T, stop string) *sql.DB {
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
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, e := admin.Exec("DROP SCHEMA " + name + " CASCADE")
		if e != nil {
			t.Error(e)
		}
		_ = admin.Close()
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
	_, err = db.Exec(`CREATE TABLE users(id BIGINT PRIMARY KEY,email TEXT DEFAULT '',role TEXT DEFAULT 'user',status TEXT DEFAULT 'active',deleted_at TIMESTAMPTZ,balance NUMERIC(20,8) DEFAULT 0,frozen_balance NUMERIC(20,8) DEFAULT 0,created_at TIMESTAMPTZ NOT NULL DEFAULT now());
      CREATE TABLE user_affiliates(user_id bigint PRIMARY KEY,inviter_id bigint,aff_quota numeric DEFAULT 0,aff_frozen_quota numeric DEFAULT 0,aff_history_quota numeric DEFAULT 0,created_at timestamptz DEFAULT now(),updated_at timestamptz);
CREATE TABLE accounts(id bigint PRIMARY KEY,platform text DEFAULT 'openai',type text DEFAULT 'apikey',status text DEFAULT 'active',credentials jsonb,extra jsonb DEFAULT '{}',deleted_at timestamptz,expires_at timestamptz,proxy_id bigint,proxy_fallback_origin_id bigint,concurrency int DEFAULT 1,schedulable boolean DEFAULT true,rate_limit_reset_at timestamptz,overload_until timestamptz,temp_unschedulable_until timestamptz);
CREATE TABLE account_groups(account_id bigint,group_id bigint,PRIMARY KEY(account_id,group_id));
CREATE TABLE groups(id BIGINT PRIMARY KEY,platform text DEFAULT 'openai',fallback_group_id bigint,fallback_group_id_on_invalid_request bigint,model_routing_enabled boolean DEFAULT false,is_exclusive BOOLEAN DEFAULT false,model_allowlist JSONB DEFAULT '{}',status TEXT DEFAULT 'active',deleted_at TIMESTAMPTZ,subscription_type TEXT DEFAULT 'standard');
      CREATE SEQUENCE api_keys_managed START 900000;
      CREATE TABLE api_keys(id BIGINT PRIMARY KEY DEFAULT nextval('api_keys_managed'),group_id bigint,user_id BIGINT,key TEXT UNIQUE,name TEXT,status TEXT,deleted_at TIMESTAMPTZ);
      CREATE TABLE user_allowed_groups(group_id BIGINT,user_id BIGINT);
      CREATE TABLE usage_logs(id bigserial PRIMARY KEY,user_id bigint,api_key_id bigint,account_id bigint,request_id varchar(64),model varchar(100) NOT NULL,requested_model varchar(100),inbound_endpoint varchar(128),
        input_tokens int NOT NULL DEFAULT 0,output_tokens int NOT NULL DEFAULT 0,cache_creation_tokens int NOT NULL DEFAULT 0,cache_read_tokens int NOT NULL DEFAULT 0,
        input_cost numeric(20,10) NOT NULL DEFAULT 0,output_cost numeric(20,10) NOT NULL DEFAULT 0,cache_creation_cost numeric(20,10) NOT NULL DEFAULT 0,cache_read_cost numeric(20,10) NOT NULL DEFAULT 0,
        total_cost numeric(20,10) NOT NULL DEFAULT 0,actual_cost numeric(20,10) NOT NULL DEFAULT 0,account_stats_cost numeric(20,10),account_rate_multiplier numeric(10,4),first_token_ms int,
        created_at timestamptz NOT NULL DEFAULT now(),UNIQUE(request_id,api_key_id));
      CREATE TABLE user_subscriptions(user_id BIGINT,status TEXT,deleted_at TIMESTAMPTZ);
      CREATE TABLE payment_orders(user_id BIGINT,status TEXT);
      CREATE TABLE redeem_codes(id bigserial PRIMARY KEY,code varchar(32) UNIQUE,type text,value numeric(20,8),status text,notes text,expires_at timestamptz,created_at timestamptz DEFAULT now(),used_by bigint REFERENCES users(id),used_at timestamptz);
      INSERT INTO users(id) VALUES (1),(2),(3);INSERT INTO groups(id) VALUES(1);`)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"033_add_promo_codes.sql", "045_add_announcements.sql", "068_add_announcement_notify_mode.sql", "253_onebridge_wallet.sql", "254_onebridge_devices.sql", "255_onebridge_import.sql", "256_onebridge_native_evidence.sql", "257_onebridge_payments.sql", "258_onebridge_new_user_trial.sql", "259_onebridge_workbuddy.sql", "260_onebridge_account_services.sql", "261_onebridge_support_catalog.sql", "262_onebridge_account_preferences.sql", "263_onebridge_reference_prices.sql", "264_onebridge_console_operations.sql", "265_onebridge_console_v3.sql", "266_onebridge_admin_v3.sql", "267_onebridge_private_routes.sql", "268_onebridge_pilot_ledger.sql", "269_onebridge_model_catalog.sql", "270_onebridge_surface_sync.sql", "271_onebridge_workbuddy_models.sql", "272_onebridge_native_billing.sql", "273_onebridge_native_ungated.sql", "274_onebridge_native_usage.sql", "275_onebridge_native_extras.sql", "276_onebridge_native_workbuddy.sql", "277_onebridge_native_exclusive_routes.sql", "278_onebridge_retire_prepaid.sql", "279_onebridge_refund_grant.sql", "280_onebridge_signup_gift.sql"} {
		if file == stop {
			break
		}
		if e := Apply(db, file); e != nil {
			t.Fatal(file, e)
		}
	}
	// Two prices as the retired prepaid path froze them. Nothing is charged at
	// them: tests that read the history of that path hang its requests here.
	_, err = db.Exec(`INSERT INTO ob_tariff_versions(version,group_id,tool,protocol,model,purchase_unit,source_quote,exchange_rate,multiplier,retail_bands,rules,effective_at)
      VALUES ('v1',1,'claude_code','messages','fixture','USD','{}',7.2,1,'[{"max_context_tokens_inclusive":null,"input_units_per_million":"1000000","output_units_per_million":"2000000"}]','{}',now()),
      ('c1',1,'codex_cli','responses','fixture','USD','{}',7.2,1,'[{"max_context_tokens_inclusive":null,"input_units_per_million":"1000000","output_units_per_million":"2000000"}]','{}',now())`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// Hold writes a request as the retired prepaid path left it while it was in
// flight: held against a frozen price, with the hold in the ledger. The account
// pays out of its paid balance.
func Hold(t *testing.T, db *sql.DB, user int64, binding, tariff string, held int64) string {
	t.Helper()
	id := uuid.NewString()
	run(t, db, `INSERT INTO ob_reservations(id,user_id,binding_id,request_id,fingerprint,tariff_version,output_cap,held_paid,held_grant,state,deadline)
      VALUES ($1::uuid,$2,$3,$1::text,sha256(convert_to($1::text,'UTF8')),$4,4096,$5,0,'reserved',now()+interval '1 hour')`, id, user, binding, tariff, held)
	run(t, db, `INSERT INTO ob_wallet_entries(user_id,operation_id,kind,reservation_id,available_paid_delta,held_paid_delta)
      VALUES ($2,'reserve/'||$1::text,'reserve',$1::uuid,-$3::bigint,$3::bigint)`, id, user, held)
	return id
}

// SettledHold writes a request that path sent and settled: the hold and the
// settlement are in the ledger. The reads that still cover that history are
// tested with it. A token count that is nil was never observed.
func SettledHold(t *testing.T, db *sql.DB, user int64, binding, tariff string, held, charged int64, input, cacheRead, output any) string {
	t.Helper()
	id := Hold(t, db, user, binding, tariff, held)
	run(t, db, `INSERT INTO ob_wallet_entries(user_id,operation_id,kind,reservation_id,available_paid_delta,held_paid_delta)
      VALUES ($2,'terminal/'||$1::text,'settle',$1::uuid,$3::bigint-$4::bigint,-$3::bigint)`, id, user, held, charged)
	run(t, db, `UPDATE ob_reservations SET state='settled',attempt_id=gen_random_uuid(),captured_units=$2::bigint,receipt_ref=$1::text,reported_units=$2::bigint,settled_at=now(),
      input_tokens=$3,cache_read_tokens=$4,output_tokens=$5 WHERE id=$1::uuid`, id, charged, input, cacheRead, output)
	return id
}

func run(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
