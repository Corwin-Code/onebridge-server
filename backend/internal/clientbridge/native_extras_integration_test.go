//go:build integration

package clientbridge

import (
	"context"
	"database/sql"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// What a request used beyond its tokens is kept as it was read from the
// response, whichever account sent it.
func TestRecordExtras(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, UnitsPerYuan, 0)

	const reported = `{"stream":true,"usage":{"output_tokens":300,"server_tool_use":{"web_search_requests":2}},"tools":{"web_search":2}}`
	require.NoError(t, s.RecordExtras(ctx, NativeExtras{User: 1, RequestID: "req-a", Protocol: "messages", Model: "native-claude",
		Searches: 2, CodeRuns: 1, OtherTools: 3, SideInput: 5000, SideOutput: 90, Region: "us", Reported: []byte(reported)}))
	require.NoError(t, s.RecordExtras(ctx, NativeExtras{User: 1, Protocol: "responses", Model: "native-gpt", CodeRuns: 4, Reported: []byte(`{}`)}))

	rows, err := s.db.Query(`SELECT request_id,protocol,model,searches,code_runs,other_tools,side_input_tokens,side_output_tokens,inference_geo,reported,created_at>now()-interval '1 minute'
        FROM ob_native_extras WHERE user_id=1 ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	type row struct {
		request, region                              sql.NullString
		protocol, model, reported                    string
		searches, code, other, sideInput, sideOutput int64
		fresh                                        bool
	}
	var got []row
	for rows.Next() {
		var r row
		require.NoError(t, rows.Scan(&r.request, &r.protocol, &r.model, &r.searches, &r.code, &r.other, &r.sideInput, &r.sideOutput, &r.region, &r.reported, &r.fresh))
		got = append(got, r)
	}
	require.NoError(t, rows.Err())
	require.Len(t, got, 2)
	require.Equal(t, "req-a", got[0].request.String)
	require.Equal(t, "messages", got[0].protocol)
	require.Equal(t, "native-claude", got[0].model)
	require.Equal(t, []int64{2, 1, 3, 5000, 90}, []int64{got[0].searches, got[0].code, got[0].other, got[0].sideInput, got[0].sideOutput})
	require.Equal(t, "us", got[0].region.String)
	require.JSONEq(t, reported, got[0].reported)
	require.True(t, got[0].fresh)
	// A request that named no ID and no region has neither.
	require.False(t, got[1].request.Valid)
	require.False(t, got[1].region.Valid)
	require.Equal(t, []int64{0, 4, 0, 0, 0}, []int64{got[1].searches, got[1].code, got[1].other, got[1].sideInput, got[1].sideOutput})

	// An account without a wallet, a protocol the path does not speak and a
	// count below zero are refused.
	require.Error(t, s.RecordExtras(ctx, NativeExtras{User: 404, Protocol: "messages", Model: "m", Searches: 1, Reported: []byte(`{}`)}))
	require.Error(t, s.RecordExtras(ctx, NativeExtras{User: 1, Protocol: "embeddings", Model: "m", Searches: 1, Reported: []byte(`{}`)}))
	require.Error(t, s.RecordExtras(ctx, NativeExtras{User: 1, Protocol: "messages", Model: "m", Searches: -1, Reported: []byte(`{}`)}))
}

// The operator reads, a day at a time, what the native gateway charged, what
// it recorded as the cost of the supplier, and what the requests of the day
// used that the recorded cost leaves out. That is what is held against the
// bill of the supplier.
func TestNativeReconciliationByDay(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 20*UnitsPerYuan, UnitsPerYuan)
	nativeFixture(t, s, 1)
	a, err := s.AdmitNative(ctx, identity(1, testDevice(t, s, 1, "claude_code")), "messages", []byte(nativeClaude), limits)
	require.NoError(t, err)
	key := strconv.FormatInt(a.KeyID, 10)

	days := func() gjson.Result {
		t.Helper()
		raw, err := s.ConsoleOperations(ctx)
		require.NoError(t, err)
		return gjson.GetBytes(raw, "reconciliation")
	}
	day := func(ago int) string {
		t.Helper()
		var out string
		require.NoError(t, s.db.QueryRow(`SELECT ((now() AT TIME ZONE 'Asia/Shanghai')::date - $1::int)::text`, ago).Scan(&out))
		return out
	}
	// charge posts a charge of the native gateway some days ago, with the
	// usage record that states its cost, or without one.
	charge := func(request string, ago int, units int64, cost string) {
		t.Helper()
		_, err := s.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta,available_grant_delta,occurred_at)
            VALUES (1,$1,'usage',$2,0,now()-make_interval(days => $3))`, "usage:"+key+":"+request, -units, ago)
		require.NoError(t, err)
		if cost == "" {
			return
		}
		_, err = s.db.Exec(`INSERT INTO usage_logs(user_id,api_key_id,request_id,model,requested_model,inbound_endpoint,input_tokens,output_tokens,total_cost,actual_cost,account_rate_multiplier)
            VALUES (1,$1,$2,'mapped-claude','native-claude','/v1/messages',1000,500,$3::numeric,$3::numeric*2,1.5)`, a.KeyID, request, cost)
		require.NoError(t, err)
	}
	extras := func(ago int, x NativeExtras) {
		t.Helper()
		x.User, x.Protocol, x.Model, x.Reported = 1, "messages", "native-claude", []byte(`{}`)
		require.NoError(t, s.RecordExtras(ctx, x))
		_, err := s.db.Exec(`UPDATE ob_native_extras SET created_at=now()-make_interval(days => $1) WHERE id=(SELECT max(id) FROM ob_native_extras)`, ago)
		require.NoError(t, err)
	}

	require.JSONEq(t, `[]`, days().Raw)

	// Today: two requests, one of which searched and had a summary made, one
	// of which ran code in a region.
	charge("client:req-a", 0, 4_000_000, "0.02")
	charge("client:req-b", 0, 6_000_000, "0.03")
	extras(0, NativeExtras{RequestID: "req-a", Searches: 2, OtherTools: 1, SideInput: 5000, SideOutput: 90})
	extras(0, NativeExtras{RequestID: "req-b", CodeRuns: 3, Region: "us"})
	// Three days ago: a charge whose usage record was never written. The cost
	// of that day is unknown and is not taken as zero.
	charge("client:req-c", 3, 1_000_000, "0.01")
	charge("lost", 3, 2_000_000, "")
	extras(3, NativeExtras{Searches: 4})
	// Five days ago: a response that used something and was never charged.
	extras(5, NativeExtras{SideInput: 144, SideOutput: 276})
	// The list goes back thirty days and no further.
	charge("client:req-d", 30, 3_000_000, "0.04")
	charge("client:req-e", 31, 9_000_000, "0.09")
	extras(31, NativeExtras{Searches: 9})

	require.JSONEq(t, `[
        {"day":"`+day(0)+`","requests":2,"charged_units":"10000000","cost_units":"7500000","extra_requests":2,"searches":2,"code_runs":3,"other_tools":1,"side_input_tokens":5000,"side_output_tokens":90,"regional_requests":1},
        {"day":"`+day(3)+`","requests":2,"charged_units":"3000000","cost_units":null,"extra_requests":1,"searches":4,"code_runs":0,"other_tools":0,"side_input_tokens":0,"side_output_tokens":0,"regional_requests":0},
        {"day":"`+day(5)+`","requests":0,"charged_units":"0","cost_units":"0","extra_requests":1,"searches":0,"code_runs":0,"other_tools":0,"side_input_tokens":144,"side_output_tokens":276,"regional_requests":0},
        {"day":"`+day(30)+`","requests":1,"charged_units":"3000000","cost_units":"6000000","extra_requests":0,"searches":0,"code_runs":0,"other_tools":0,"side_input_tokens":0,"side_output_tokens":0,"regional_requests":0}
    ]`, days().Raw)
}
