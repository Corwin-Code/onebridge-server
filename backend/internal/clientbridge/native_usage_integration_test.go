//go:build integration

package clientbridge

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
)

// The native gateway charges the wallet with an entry of kind 'usage' and
// records the request in usage_logs. Neither is in ob_reservations, where the
// account page, the usage export and the operator report used to look.
func TestNativeUsageInReports(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 2*UnitsPerYuan, UnitsPerYuan)
	nativeFixture(t, s, 1)
	a, err := s.AdmitNative(ctx, identity(1, testDevice(t, s, 1, "claude_code")), "messages", []byte(nativeClaude), limits)
	require.NoError(t, err)

	charge := func(operation string, paid, grant int64) {
		t.Helper()
		_, err := s.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta,available_grant_delta) VALUES (1,$1,'usage',$2,$3)`,
			operation, -paid, -grant)
		require.NoError(t, err)
	}
	summary := func() (Summary, string) {
		t.Helper()
		out, err := s.Summary(ctx, 1)
		require.NoError(t, err)
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		return out, string(raw)
	}
	operations := func() gjson.Result {
		t.Helper()
		raw, err := s.ConsoleOperations(ctx)
		require.NoError(t, err)
		return gjson.ParseBytes(raw)
	}

	// A Claude Code request with cached input, paid from the grant. The retail
	// group charges twice the list price and the supplier 1.5 times.
	// The request ID keeps its own colons.
	charge("usage:"+strconv.FormatInt(a.KeyID, 10)+":client:req-a", 0, 4_080_000)
	_, err = s.db.Exec(`INSERT INTO usage_logs(user_id,api_key_id,request_id,model,requested_model,inbound_endpoint,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,
          input_cost,output_cost,cache_read_cost,cache_creation_cost,total_cost,actual_cost,account_rate_multiplier,first_token_ms)
        VALUES (1,$1,'client:req-a','mapped-claude','native-claude','/v1/messages',1000,500,8000,2000,0.003,0.0075,0.0024,0.0075,0.0204,0.0408,1.5,420)`, a.KeyID)
	require.NoError(t, err)
	// A Responses request on a key that is not tied to one tool. It empties the
	// grant and leaves the paid balance in debt. Its cost has its own basis.
	charge("usage:424242:resp_b", 254_080_000, 95_920_000)
	_, err = s.db.Exec(`INSERT INTO usage_logs(user_id,api_key_id,request_id,model,inbound_endpoint,input_tokens,output_tokens,input_cost,output_cost,total_cost,actual_cost,account_stats_cost)
        VALUES (1,424242,'resp_b','native-gpt','/openai/v1/responses',2000,1000,0.5,1.25,1.75,3.5,1)`)
	require.NoError(t, err)

	out, raw := summary()
	require.Equal(t, "0", out.Available)
	require.Equal(t, "54080000", out.Arrears)
	require.Equal(t, "0", out.Held)
	require.Equal(t, "354080000", out.Spent)
	// What 10000 cached tokens would have cost as input, less what they did cost: (0.03-0.0099)*2.
	require.NotNil(t, out.Savings)
	require.Equal(t, "4020000", *out.Savings)
	require.Len(t, out.Recent, 2)
	second, first := out.Recent[0], out.Recent[1]
	require.Equal(t, "client:req-a", first.Request)
	require.Equal(t, "claude_code", first.Tool)
	require.Equal(t, "native-claude", first.Model)
	require.Equal(t, "settled", first.State)
	require.Equal(t, "4080000", *first.Charged)
	require.EqualValues(t, 11000, *first.Input)
	require.EqualValues(t, 500, *first.Output)
	require.EqualValues(t, 8000, *first.CacheRead)
	require.EqualValues(t, 2000, *first.CacheCreation)
	require.EqualValues(t, 420, *first.TTFT)
	require.Equal(t, "resp_b", second.Request)
	require.Equal(t, "codex_cli", second.Tool)
	require.Equal(t, "native-gpt", second.Model)
	require.Equal(t, "350000000", *second.Charged)
	require.EqualValues(t, 2000, *second.Input)
	require.Nil(t, second.TTFT)
	// Native usage has no tariff version, and the contract takes the field as optional.
	require.False(t, gjson.Get(raw, "recent_usage.0.tariff_version").Exists())
	require.Equal(t, "54080000", gjson.Get(raw, "arrears_units").String())

	activity, err := s.ConsoleActivity(ctx, 1)
	require.NoError(t, err)
	month := gjson.ParseBytes(activity)
	require.EqualValues(t, 2, month.Get("request_count").Int())
	require.Equal(t, "354080000", month.Get("spent_units").String())
	require.Equal(t, "4020000", month.Get("savings_units").String())
	require.Equal(t, "61.5", month.Get("cache_hit_percent").String()) // 8000 of 13000
	require.Equal(t, "354080000", month.Get("daily.6.spent_units").String())

	var sheet bytes.Buffer
	require.NoError(t, s.ExportUsage(ctx, 1, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), &sheet))
	rows, err := csv.NewReader(&sheet).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Equal(t, []string{"client:req-a", "claude_code", "native-claude", "", "settled", "4080000", "0.04080000"}, rows[1][:7])
	require.Equal(t, []string{"resp_b", "codex_cli", "native-gpt", "", "settled", "350000000", "3.50000000"}, rows[2][:7])

	// Revenue is the paid part, the debt included; the grant is not revenue.
	report := operations()
	require.Equal(t, "254080000", report.Get("revenue_units").String())
	require.Equal(t, "103060000", report.Get("cost_units").String()) // 0.0204*1.5 + 1
	require.Equal(t, "151020000", report.Get("gross_profit_units").String())
	require.EqualValues(t, 1, report.Get("active_users").Int())
	require.EqualValues(t, 1, report.Get("paying_users").Int())
	require.Equal(t, "254080000", report.Get("daily.6.spent_units").String())
	require.Equal(t, "103060000", report.Get("daily.6.cost_units").String())
	require.JSONEq(t, `[{"model":"native-gpt","calls":1,"revenue_units":"254080000","cost_units":"100000000"},
        {"model":"native-claude","calls":1,"revenue_units":"0","cost_units":"3060000"}]`, report.Get("models").Raw)
	require.Equal(t, "54080000", report.Get("arrears_units").String())
	require.EqualValues(t, 1, report.Get("arrears.#").Int())
	require.EqualValues(t, 1, report.Get("arrears.0.user_id").Int())
	require.Equal(t, "54080000", report.Get("arrears.0.arrears_units").String())
	require.True(t, report.Get("arrears.0.last_charged_at").Exists())

	// A charge whose usage record was never written is still listed and still
	// counted. What it cannot tell stays unknown and is not taken as zero.
	charge("usage:"+strconv.FormatInt(a.KeyID, 10)+":lost", 1_000_000, 0)
	out, _ = summary()
	require.Equal(t, "55080000", out.Arrears)
	require.Equal(t, "355080000", out.Spent)
	require.Nil(t, out.Savings)
	require.Len(t, out.Recent, 3)
	require.Equal(t, "lost", out.Recent[0].Request)
	require.Equal(t, "claude_code", out.Recent[0].Tool)
	require.Equal(t, "unknown", out.Recent[0].Model)
	require.Equal(t, "1000000", *out.Recent[0].Charged)
	require.Nil(t, out.Recent[0].Input)
	report = operations()
	require.Equal(t, "255080000", report.Get("revenue_units").String())
	require.Equal(t, gjson.Null, report.Get("cost_units").Type)
	require.Equal(t, gjson.Null, report.Get("gross_profit_units").Type)

	// A top-up clears the debt, and the account drops off the list.
	require.NoError(t, s.transaction(ctx, func(tx *sql.Tx) error { _, e := credit(ctx, tx, 1, "topup", "refill", UnitsPerYuan, 0); return e }))
	out, _ = summary()
	require.Equal(t, "44920000", out.Available)
	require.Equal(t, "0", out.Arrears)
	report = operations()
	require.Equal(t, "0", report.Get("arrears_units").String())
	require.EqualValues(t, 0, report.Get("arrears.#").Int())
}

// The requests the retired prepaid path settled stay where an account and the
// operator read them: on the account page, in the export and in the report.
func TestPrepaidHistoryStaysInTheReads(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 10*UnitsPerYuan, 0)
	device := testDevice(t, s, 1, "codex_cli")
	id := onebridgefixture.SettledHold(t, s.db, 1, device.ID, "c1", 5*UnitsPerYuan, 3*UnitsPerYuan, 1000, 400, 50)

	out, err := s.Summary(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "700000000", out.Available)
	require.Equal(t, "0", out.Held)
	require.Equal(t, "300000000", out.Spent)
	require.Len(t, out.Recent, 1)
	used := out.Recent[0]
	require.Equal(t, []string{id, "codex_cli", "fixture", "settled", "c1", "300000000"},
		[]string{used.Request, used.Tool, used.Model, used.State, used.Version, *used.Charged})
	require.EqualValues(t, 1000, *used.Input)

	var sheet bytes.Buffer
	require.NoError(t, s.ExportUsage(ctx, 1, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), &sheet))
	rows, err := csv.NewReader(&sheet).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, []string{id, "codex_cli", "fixture", "c1", "settled", "300000000", "3.00000000"}, rows[1][:7])

	activity, err := s.ConsoleActivity(ctx, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, gjson.GetBytes(activity, "request_count").Int())
	require.Equal(t, "300000000", gjson.GetBytes(activity, "spent_units").String())

	raw, err := s.ConsoleOperations(ctx)
	require.NoError(t, err)
	require.Equal(t, "300000000", gjson.GetBytes(raw, "revenue_units").String())
	require.JSONEq(t, `["fixture"]`, gjson.GetBytes(raw, "models.#.model").Raw)
}

// An account that has spent nothing reads with no debt and no usage.
func TestSummaryOfAnAccountThatSpentNothing(t *testing.T) {
	s := integrationStore(t)
	seedFunds(t, s, 1, UnitsPerYuan, 0)
	out, err := s.Summary(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "100000000", out.Available)
	require.Equal(t, "0", out.Arrears)
	require.Equal(t, "0", out.Spent)
	require.NotNil(t, out.Savings)
	require.Equal(t, "0", *out.Savings)
	require.Empty(t, out.Recent)
}
