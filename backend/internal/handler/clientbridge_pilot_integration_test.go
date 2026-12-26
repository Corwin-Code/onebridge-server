//go:build integration

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// The transport is a function, never a socket. Exercise the real handler,
// per-device authentication, final wire, ledger and statement importer.
func TestPrivateMeteredTools(t *testing.T) {
	db := onebridgefixture.Database(t)
	ctx := context.Background()
	store, err := clientbridge.New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE ob_routes SET enabled=false;
 INSERT INTO ob_wallets(user_id) VALUES(1);
 INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES(1,'fixture','trial',100000000);
 INSERT INTO groups(id,is_exclusive,model_allowlist) VALUES(10,true,'{"enabled":true,"models":["demo"]}');
 INSERT INTO user_allowed_groups VALUES(10,1);
 INSERT INTO accounts(id,schedulable,credentials,extra) VALUES(9,false,'{"api_key":"synthetic","base_url":"https://fixture.invalid"}','{"onebridge_private_only":true}');
 INSERT INTO account_groups VALUES(9,10);
 UPDATE ob_catalog_revision SET version=1;
 INSERT INTO public_pricing_catalog VALUES ('demo','','{}',1,0.1,4,true,1,now());
 INSERT INTO ob_catalog_publications(version,published_by,entries) SELECT 1,NULL,jsonb_agg(to_jsonb(p)) FROM public_pricing_catalog p`)
	require.NoError(t, err)
	b := clientbridge.PilotBudget{Campaign: uuid.NewString(), Approval: strings.Repeat("b", 64), HardLimit: true, Starts: time.Now().Add(-time.Minute), Ends: time.Now().Add(time.Hour),
		Total: 12000000, Account: 12000000, FiveHour: 12000000, SevenDay: 12000000, Posts: 6}
	scale := 8
	labels := []string{"codex_cli", "workbuddy"}
	devices := map[string]clientbridge.BoundDevice{}
	versions := map[string]string{}
	overhead := int64(64)
	for _, tool := range labels {
		d, _, e := store.Bind(ctx, 1, uuid.NewString(), clientbridge.DeviceBind{Installation: uuid.NewString(), Tool: tool})
		require.NoError(t, e)
		devices[tool] = d
		p := clientbridge.PrivateRoute{Group: 10, User: 1, Tool: tool, Model: "demo", Binding: d.ID, Pricing: 1,
			Quote: clientbridge.PrivateQuote{Unit: "CNY", Exchange: "1", Input: "0.5", Read: "0.05", Output: "2", Write: "0", Evidence: strings.Repeat("a", 64)},
			Rules: clientbridge.NativeRules{Origin: "https://fixture.invalid", AccountID: 9, InputPerByte: 1, InputOverhead: &overhead, MaxInput: 12000,
				OutputPolicy: clientbridge.OutputPolicy{Maximum: 4096, MinimumToolCap: 4096}}}
		v, e := clientbridge.ConfigurePrivateRoute(ctx, db, p, true)
		require.NoError(t, e)
		versions[tool] = v.Snapshot
		b.Lanes = append(b.Lanes, clientbridge.PilotLane{Base: v.Base, Posts: 3, PerPost: 2000000, Scale: &scale, Trial: true})
	}
	require.NoError(t, clientbridge.ArmPilot(ctx, db, b))
	// The model is one the native path serves to every other Codex binding.
	// A binding is kept from it only while its private route is in effect.
	// The path here has no group to serve from, so what reaches it is counted
	// and refused.
	_, err = db.Exec(`UPDATE public_pricing_catalog SET tools='{codex_cli,workbuddy}' WHERE model_id='demo';
 INSERT INTO ob_native_routes(model_id,group_id) VALUES ('demo',10)`)
	require.NoError(t, err)
	handed := 0
	h := &ClientBridgeHandler{store: store, maxBody: 1 << 20, native: &nativeBilling{minimum: clientbridge.UnitsPerYuan, gate: defaultNativeGate(),
		group: func(context.Context, int64) (*service.Group, error) {
			handed++
			return nil, service.ErrGroupNotFound
		}}}
	router := gin.New()
	router.POST("/v1/chat/completions", h.ManagedGateway)
	router.POST("/v1/responses", h.ManagedGateway)
	call := func(path, key, payload string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("session_id", "fixture-session")
		router.ServeHTTP(w, req)
		return w
	}
	universal, _, err := store.IssueAPIKey(ctx, 1, uuid.NewString(), "fixture")
	require.NoError(t, err)
	// A key without a private route is the native path's.
	require.NotEqual(t, 200, call("/v1/responses", universal.Key, `{"model":"demo","input":"test"}`).Code)
	require.Equal(t, 1, handed)
	// The hold is sized from the request's bytes. A reference to an item kept
	// at the supplier would add input no hold has counted, so it is refused
	// before any money is held.
	for _, input := range []string{`[{"type":"item_reference","id":"msg_0123456789abcdef"}]`, `[{"id":"msg_0123456789abcdef"}]`} {
		w := call("/v1/responses", devices["codex_cli"].Key, `{"model":"demo","input":`+input+`,"max_output_tokens":64}`)
		require.Equal(t, 422, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "unsupported_budget_profile")
	}
	var held int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM ob_reservations").Scan(&held))
	require.Zero(t, held)
	previousSession := ""
	for _, tool := range labels {
		path := "/v1/responses"
		body := []string{
			`{"model":"demo","input":"hello","tools":[{"type":"function","name":"echo"}],"stream":true,"max_output_tokens":8192,"store":true,"client_metadata":{"client":"codex"}}`,
			`{"model":"demo","input":[{"type":"function_call","call_id":"call_1","name":"echo","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"ok"}],"stream":true,"max_output_tokens":64}`,
		}
		if tool == "workbuddy" {
			path = "/v1/chat/completions"
			body = []string{
				`{"model":"demo","messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"echo","parameters":{"type":"object"}}}],"max_tokens":8192,"stream":true,"stream_options":{"include_usage":true}}`,
				`{"model":"demo","messages":[{"role":"user","content":"hello"},{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"echo","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"}],"max_completion_tokens":64,"stream":true,"stream_options":{"include_usage":true}}`,
			}
		}
		session := ""
		for turn, payload := range body {
			hits := 0
			responseID := fmt.Sprintf("resp_%s_%d", tool, turn)
			read := int64(turn * 60)
			h.http = nativeRoundTrip{send: func(req *http.Request) (*http.Response, error) {
				hits++
				require.Equal(t, "https://fixture.invalid/v1/responses", req.URL.String())
				require.Nil(t, req.GetBody)
				got := req.Header.Get("session_id")
				require.Len(t, got, 64)
				if turn == 0 {
					session = got
					require.NotEqual(t, previousSession, got)
				} else {
					require.Equal(t, session, got)
				}
				raw, e := io.ReadAll(req.Body)
				require.NoError(t, e)
				var final struct {
					Cap   int   `json:"max_output_tokens"`
					Store *bool `json:"store"`
				}
				require.NoError(t, json.Unmarshal(raw, &final))
				require.Equal(t, []int{4096, 64}[turn], final.Cap)
				// Nothing sent through the gateway is kept at the supplier,
				// and what Codex says of itself stays here.
				require.NotNil(t, final.Store)
				require.False(t, *final.Store)
				require.NotContains(t, string(raw), "client_metadata")
				events := []string{`{"type":"response.created","response":{"id":"REF","model":"demo","status":"in_progress"}}`}
				if turn == 0 {
					events = append(events, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","name":"echo","call_id":"call_1","id":"item1"}}`,
						`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{"}`,
						`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"}"}`)
				} else {
					require.Contains(t, string(raw), "function_call_output")
					require.Contains(t, string(raw), "call_1")
					events = append(events, `{"type":"response.output_text.delta","delta":"ok"}`)
				}
				events = append(events, fmt.Sprintf(`{"type":"response.completed","response":{"id":"REF","object":"response","model":"demo","status":"completed","usage":{"input_tokens":100,"output_tokens":10,"input_tokens_details":{"cached_tokens":%d}}}}`, read))
				stream := strings.ReplaceAll("data: "+strings.Join(events, "\n\ndata: ")+"\n\n", "REF", responseID)
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"trace-" + responseID}}, Body: io.NopCloser(strings.NewReader(stream))}, nil
			}}
			w := call(path, devices[tool].Key, payload)
			require.Equal(t, 200, w.Code, w.Body.String())
			require.Equal(t, 1, hits)
			if tool == "workbuddy" {
				require.Contains(t, w.Body.String(), "[DONE]")
				require.Contains(t, w.Body.String(), "prompt_tokens")
				require.Contains(t, w.Body.String(), []string{"tool_calls", "stop"}[turn])
			} else {
				require.Contains(t, w.Body.String(), "response.completed")
			}
			var attempt string
			id := w.Header().Get("X-Request-Id")
			require.NoError(t, db.QueryRow("SELECT attempt_id FROM ob_pilot_attempts WHERE request_id=$1", id).Scan(&attempt))
			input, output, write := int64(100), int64(10), int64(0)
			m, e := clientbridge.ReconcilePilot(ctx, db, clientbridge.PilotStatement{
				Attempt: attempt, Request: id, Account: 9, SupplierRequest: "trace-" + responseID, Response: responseID, Statement: uuid.NewString(), Model: "demo",
				Tool: tool, Version: versions[tool], Currency: "CNY", Amount: []string{"0.00007", "0.000043"}[turn], Input: &input, Read: &read, Write: &write, Output: &output}, true)
			require.NoError(t, e)
			require.True(t, m.Recorded)
			require.Equal(t, []int64{14000, 8600}[turn], m.Retail)
		}
		previousSession = session
	}
	summary, err := store.Summary(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "99954800", summary.Available)
	require.Equal(t, "0", summary.Held)
	require.Len(t, summary.Recent, 4)

	// The provider ignores WorkBuddy's final output cap even with duplicate
	// created events. A subsequent Codex send on the account must not escape.
	hits := 0
	h.http = nativeRoundTrip{send: func(req *http.Request) (*http.Response, error) {
		hits++
		var final struct {
			Cap int `json:"max_output_tokens"`
		}
		require.NoError(t, json.NewDecoder(req.Body).Decode(&final))
		require.Equal(t, 64, final.Cap)
		start := `data: {"type":"response.created","response":{"id":"resp_over","model":"demo","status":"in_progress"}}` + "\n\n"
		stream := strings.Replace(start, "in_progress", "queued", 1) + start + `data: {"type":"response.output_text.delta","delta":"ok"}` + "\n\n" +
			`data: {"type":"response.completed","response":{"id":"resp_over","object":"response","model":"demo","status":"completed","usage":{"input_tokens":100,"output_tokens":691,"input_tokens_details":{"cached_tokens":60}}}}` + "\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"trace-over"}}, Body: io.NopCloser(strings.NewReader(stream))}, nil
	}}
	w := call("/v1/chat/completions", devices["workbuddy"].Key, `{"model":"demo","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":64,"stream":true}`)
	require.Equal(t, 200, w.Code)
	var authorized, reported, output int64
	require.NoError(t, db.QueryRow(`SELECT captured_units,reported_units,output_tokens FROM ob_reservations
 WHERE request_id=$1 AND evidence_anomaly='supplier_bound_exceeded'`, w.Header().Get("X-Request-Id")).Scan(&authorized, &reported, &output))
	require.EqualValues(t, 30200, authorized)
	require.EqualValues(t, 281000, reported)
	require.EqualValues(t, 691, output)
	// The overrun stops the campaign. Its bindings stay on the prepaid path,
	// which refuses them: the supplier is not called again, and nothing that
	// had a private route was handed to the native path.
	require.NotEqual(t, 200, call("/v1/responses", devices["codex_cli"].Key, `{"model":"demo","input":"continue"}`).Code)
	require.Equal(t, 1, handed)
	require.Equal(t, 1, hits)
	summary, err = store.Summary(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "99924600", summary.Available)
	require.Equal(t, "0", summary.Held)
}
