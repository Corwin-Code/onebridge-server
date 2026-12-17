//go:build integration

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type nativeRoundTrip struct {
	service.HTTPUpstream
	send func(*http.Request) (*http.Response, error)
}

func (s nativeRoundTrip) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return s.send(req)
}
func TestManagedGatewayFinalSend(t *testing.T) {
	t.Run("tool-scoped", func(t *testing.T) { exerciseManagedGateway(t, false) })
	t.Run("general", func(t *testing.T) { exerciseManagedGateway(t, true) })
}

func exerciseManagedGateway(t *testing.T, general bool) {
	db := onebridgefixture.Database(t)
	ctx := context.Background()
	store, e := clientbridge.New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	if e != nil {
		t.Fatal(e)
	}
	_, e = db.Exec(`INSERT INTO ob_wallets(user_id) VALUES(1),(2),(3);
 INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES(1,'fixture','trial',300000000),(2,'fixture','trial',300000000),(3,'fixture','trial',300000000);
 INSERT INTO ob_tariff_versions SELECT 'live-'||version,group_id,tool,protocol,'native',purchase_unit,source_quote,exchange_rate,multiplier,
 '[{"max_context_tokens_inclusive":null,"input_units_per_million":"1000000","output_units_per_million":"2000000","cache_read_units_per_million":"100000"}]',
 '{"maximum_output_tokens":16384,"minimum_tool_output_tokens":2048,"supports_2048":true,"verified_origin":"https://supplier.invalid","verified_account_id":9,"input_overhead_tokens":100,"input_tokens_per_wire_byte":2,"max_input_tokens":100000,"cache_disabled":true}',now()
 FROM ob_tariff_versions;
 INSERT INTO ob_tariff_versions SELECT 'live-w1',group_id,'workbuddy','responses',model,purchase_unit,source_quote,exchange_rate,multiplier,retail_bands,rules,effective_at FROM ob_tariff_versions WHERE version='live-c1';
 INSERT INTO ob_routes(tariff_version,enabled,trial_available) VALUES('live-v1',true,true),('live-c1',true,true),('live-w1',true,true)`)
	if e != nil {
		t.Fatal(e)
	}
	onebridgefixture.PublishFixture(t, db, "native")
	for i, tool := range []string{"claude_code", "codex_cli", "workbuddy"} {
		t.Run(tool, func(t *testing.T) {
			user := int64(i + 1)
			var d clientbridge.BoundDevice
			var err error
			if general {
				d, _, err = store.IssueAPIKey(ctx, user, uuid.NewString(), "Development")
			} else {
				d, _, err = store.Bind(ctx, user, uuid.NewString(), clientbridge.DeviceBind{Installation: uuid.NewString(), Tool: tool})
			}
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			missing := false
			var supplierRequest string
			var payload, reply, path, capField string
			if tool == "claude_code" {
				path = "/v1/messages"
				capField = "max_tokens"
				payload = `{"model":"native","messages":[{"role":"user","content":"hi"}],"thinking":{"type":"enabled","budget_tokens":1024},"max_tokens":12000,"stream":true}`
				reply = "event: message_start\ndata: " + `{"type":"message_start","message":{"id":"m1","model":"native","usage":{"input_tokens":10,"output_tokens":1}}}` + "\n\nevent: message_delta\ndata: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}` + "\n\nevent: message_stop\ndata: " + `{"type":"message_stop"}` + "\n\n"
			} else {
				path = "/v1/responses"
				capField = "max_output_tokens"
				payload = `{"model":"native","input":"hi","max_output_tokens":12000}`
				reply = `{"id":"r1","object":"response","model":"native","status":"completed","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":0},"output_tokens":5}}`
			}
			publicPath := path
			if tool == "workbuddy" {
				publicPath = "/v1/chat/completions"
				payload = `{"model":"native","messages":[{"role":"user","content":"hello"}],"max_tokens":12000}`
			}
			h := &ClientBridgeHandler{store: store, maxBody: 1 << 20, selectAccount: func(context.Context, string, *int64, string, string, int64) (*service.AccountSelectionResult, error) {
				return &service.AccountSelectionResult{Account: &service.Account{ID: 9, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://supplier.invalid", "api_key": "supplier-test"}}, Acquired: true}, nil
			}}
			h.http = nativeRoundTrip{send: func(req *http.Request) (*http.Response, error) {
				calls++
				supplierRequest = req.Header.Get("X-Client-Request-Id")
				if _, err := uuid.Parse(supplierRequest); err != nil {
					t.Fatal("missing supplier reconciliation request ID")
				}
				if req.URL.String() != "https://supplier.invalid"+path || req.GetBody != nil {
					t.Fatalf("unexpected final send: %v", req.URL)
				}
				if (tool == "claude_code" && req.Header.Get("x-api-key") != "supplier-test") || (tool == "codex_cli" && req.Header.Get("Authorization") != "Bearer supplier-test") {
					t.Fatal("wrong supplier authentication")
				}
				var body map[string]any
				if e := json.NewDecoder(req.Body).Decode(&body); e != nil || body[capField] != float64(4096) {
					t.Fatal("effective cap missing", e)
				}
				b := reply
				if calls == 3 {
					b = strings.ReplaceAll(strings.ReplaceAll(b, `"id":"r1"`, `"id":"r3"`), `"id":"m1"`, `"id":"m3"`)
				}
				media := "application/json"
				if tool == "claude_code" {
					media = "text/event-stream"
					if missing {
						b = strings.Replace(b, `,"usage":{"output_tokens":5}`, "", 1)
					}
				} else if missing {
					b = `{"id":"r2","object":"response","model":"native","status":"completed"}`
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {media}}, Body: io.NopCloser(strings.NewReader(b))}, nil
			}}
			r := gin.New()
			r.POST(publicPath, h.ManagedGateway, func(c *gin.Context) { c.Status(418) })
			if tool == "codex_cli" {
				w := httptest.NewRecorder()
				req := httptest.NewRequest("POST", publicPath, strings.NewReader(payload))
				req.Header.Set("x-api-key", d.Key)
				r.ServeHTTP(w, req)
				var body struct {
					Type  string
					Error struct{ Code string }
				}
				if w.Code != http.StatusUnauthorized || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Type != "" || body.Error.Code != "invalid_device_key" || calls != 0 {
					t.Fatalf("unexpected Responses authentication response: %d %s", w.Code, w.Body.String())
				}
			}
			run := func(raw, key string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				req := httptest.NewRequest("POST", publicPath, strings.NewReader(raw))
				req.Header.Set("authorization", "Bearer "+key)
				req.Header.Set("anthropic-version", "2023-06-01")
				r.ServeHTTP(w, req)
				return w
			}
			if w := run(payload, d.Key); w.Code != 200 || (tool == "workbuddy" && !strings.Contains(w.Body.String(), `"object":"chat.completion"`)) {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			summary, err := store.Summary(ctx, user)
			if err != nil || len(summary.Recent) != 1 || summary.Recent[0].Charged == nil || *summary.Recent[0].Charged != "20" {
				t.Fatal(summary, err)
			}
			if w := run(strings.Replace(payload, `"model":"native"`, `"model":"native","store input":true`, 1), d.Key); w.Code != 422 {
				t.Fatal(w.Code)
			}
			missing = true
			expected := 200
			if tool == "workbuddy" {
				expected = 503
			}
			if w := run(payload, d.Key); w.Code != expected {
				t.Fatal(w.Code)
			}
			summary, err = store.Summary(ctx, user)
			if err != nil || summary.Held == "0" {
				t.Fatal(summary, err)
			}
			// A pending receipt protects its own funds, not other spendable credit.
			pending := supplierRequest
			missing = false
			if w := run(payload, d.Key); w.Code != 200 {
				t.Fatal(w.Code)
			}
			if pending == supplierRequest {
				t.Fatal("physical send reused request ID")
			}
			if tool == "codex_cli" {
				row := clientbridge.ReviewedUsage{Request: pending, Version: "live-c1", Account: 9, Native: json.RawMessage(reply)}
				row.Native = json.RawMessage(strings.Replace(reply, `"id":"r1"`, `"id":"r2"`, 1))
				wrong := row
				wrong.Account++
				if _, err := clientbridge.ReviewUsage(ctx, db, wrong, true); err == nil {
					t.Fatal("accepted evidence from another account")
				}
				for _, apply := range []bool{false, true, true} {
					receipt, err := clientbridge.ReviewUsage(ctx, db, row, apply)
					if err != nil || receipt.RetailUnits != 20 {
						t.Fatal("external settlement", err)
					}
					report, err := store.Summary(ctx, user)
					if err != nil || (report.Held == "0") != apply {
						t.Fatal("unexpected reservation state", err)
					}
				}
			}
			if _, e := store.ConsoleActivity(ctx, user); e != nil {
				t.Fatal(e)
			}
			if _, e := store.ConsoleOperations(ctx); e != nil {
				t.Fatal(e)
			}
			if err := store.Revoke(ctx, user, d.ID); err != nil {
				t.Fatal(err)
			}
			if w := run(payload, d.Key); w.Code != 403 && w.Code != 401 {
				t.Fatal(w.Code)
			}
			if calls != 3 {
				t.Fatal("unexpected number of physical calls", calls)
			}
		})
	}
}
