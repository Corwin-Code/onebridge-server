//go:build integration

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const adminModels = "/api/admin/models"
const publicModels = "/api/v1/public/models"
const modelInput = `{"model":"demo","input":"hello","prompt_cache_key":"shared","max_output_tokens":2}`

func circuitKey(group int64) string { return fmt.Sprintf("onebridge:group:{%d}", group) }

type catalogFixture struct {
	t     *testing.T
	db    *sql.DB
	h     *ClientBridgeHandler
	api   *gin.Engine
	cache *miniredis.Miniredis
	key   string
	busy  map[int64]bool
}

func newCatalogFixture(t *testing.T) *catalogFixture {
	t.Helper()
	db := onebridgefixture.Database(t)
	s, e := clientbridge.New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	require.NoError(t, e)
	_, e = db.Exec(`INSERT INTO ob_wallets(user_id) VALUES(1);
 INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES(1,'fixture','trial',300000000);
 INSERT INTO groups(id,platform) VALUES (2,'openai'),(3,'anthropic'),(4,'openai');
 INSERT INTO accounts(id,platform,credentials) VALUES
 (10,'openai','{"base_url":"https://first.invalid","api_key":"fixture"}'),
 (11,'openai','{"base_url":"https://second.invalid","api_key":"fixture"}'),
 (20,'openai','{"base_url":"https://backup.invalid","api_key":"fixture"}'),
 (30,'anthropic','{"base_url":"https://messages.invalid","api_key":"fixture"}');
 INSERT INTO account_groups VALUES(10,1),(11,1),(20,2),(30,3)`)
	require.NoError(t, e)
	device, _, e := s.IssueAPIKey(context.Background(), 1, uuid.NewString(), "Development")
	require.NoError(t, e)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	f := &catalogFixture{t: t, db: db, key: device.Key, api: gin.New(), cache: mr, busy: map[int64]bool{}}
	f.h = &ClientBridgeHandler{store: s, maxBody: 1 << 20, router: newModelRouter(repository.NewModelCatalogCache(rdb),
		func(_ context.Context, id int64, _ int) (*service.AcquireResult, error) {
			return &service.AcquireResult{Acquired: !f.busy[id]}, nil
		}, 0, 0)}
	f.api.GET(publicModels, f.h.PublicModels)
	f.api.GET("/api/public/pricing", f.h.Catalog)
	f.api.GET("/api/v1/onebridge/prices", f.h.PublicPrices)
	f.h.RegisterModelAdmin(f.api.Group("/api/admin", func(c *gin.Context) { c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1}) }), func(c *gin.Context) { c.Next() })
	for _, path := range []string{"/v1/responses", "/v1/messages", "/v1/chat/completions"} {
		f.api.POST(path, f.h.ManagedGateway)
	}
	return f
}
func (f *catalogFixture) request(method, url string, in any, code int, tags ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, ok := in.(string)
	if !ok {
		b, e := json.Marshal(in)
		require.NoError(f.t, e)
		raw = string(b)
	}
	r := httptest.NewRequest(method, url, strings.NewReader(raw))
	if method == "POST" && strings.HasPrefix(url, "/v1/") {
		r.Header.Set("Authorization", "Bearer "+f.key)
	}
	r.Header.Set("anthropic-version", "2023-06-01")
	if len(tags) > 0 {
		r.Header.Set("If-None-Match", tags[0])
	}
	w := httptest.NewRecorder()
	f.api.ServeHTTP(w, r)
	require.Equal(f.t, code, w.Code, "%s %s %s", method, url, w.Body.String())
	return w
}
func (f *catalogFixture) scalar(q string, args ...any) int64 {
	f.t.Helper()
	var n int64
	require.NoError(f.t, f.db.QueryRow(q, args...).Scan(&n))
	return n
}
func sampleModel() clientbridge.Model {
	return clientbridge.Model{ID: "demo", Name: "Demo", Family: "Examples", Status: "published", Sort: 2,
		Input: "2.00", Read: "0.50", Output: "5.00", Write: "0.00", Tools: []string{"codex_cli", "workbuddy"},
		Routes: []clientbridge.ModelRoute{
			{Group: 1, Priority: 1, Upstream: "inside-a", Enabled: true, Cost: clientbridge.ModelCost{Input: "1.01", Read: "0.10", Output: "2.10"}},
			{Group: 2, Priority: 2, Upstream: "inside-b", Enabled: true, Cost: clientbridge.ModelCost{Input: "1.55", Read: "0.15", Output: "2.30"}},
		}}
}
func (f *catalogFixture) publish() {
	f.t.Helper()
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: sampleModel()}, 200)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{}, 200)
}
func nativeReply(media, body string, status int) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{media}}, Body: io.NopCloser(strings.NewReader(body))}
}
func modelReply(req *http.Request, out int) *http.Response {
	model := "inside-a"
	if req.URL.Host == "backup.invalid" {
		model = "inside-b"
	}
	return nativeReply("application/json", fmt.Sprintf(`{"id":"%s","object":"response","model":"%s","status":"completed","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":%d}}`, uuid.NewString(), model, out), 200)
}
func TestModelCatalogLifecycle(t *testing.T) {
	f := newCatalogFixture(t)
	get := func(tag string) *httptest.ResponseRecorder { return f.request("GET", publicModels, "", 200, tag) }
	checkState := func(pending, live string) {
		t.Helper()
		body := f.request("GET", adminModels, "", 200).Body.String()
		require.JSONEq(t, pending, gjson.Get(body, "data.pending_model_ids").Raw)
		require.JSONEq(t, live, gjson.Get(body, "data.published_model_ids").Raw)
	}
	checkState("[]", "[]")
	initial := get("")
	require.Equal(t, "no-cache", initial.Header().Get("Cache-Control"))
	tag := initial.Header().Get("ETag")
	require.NotEmpty(t, tag)
	require.Equal(t, "[]", gjson.Get(initial.Body.String(), "data.items").Raw)
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_catalog_publications"))
	m := sampleModel()
	m.Routes = nil
	m.Status = "draft"
	// Every price is stated. A model that leaves the cache write price out is
	// not saved, and zero counts as a price only when it is written.
	unpriced := `{"model_id":"unpriced","display_name":"Unpriced","family":"Examples","tools":["claude_code"],"input_price_cny":"2.00","cache_read_price_cny":"0.50","output_price_cny":"5.00"`
	require.Equal(t, "invalid_model_price", gjson.Get(f.request("POST", adminModels, unpriced+"}", 422).Body.String(), "reason").String())
	f.request("POST", adminModels, unpriced+`,"cache_write_price_cny":""}`, 422)
	checkState("[]", "[]")
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 200)
	checkState(`["demo"]`, "[]")
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 409)
	f.request("GET", "/api/admin/model-route-options", "", 200)
	f.request("GET", adminModels+"/demo", "", 200)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{IDs: []string{"demo"}}, 422)
	f.request("PUT", adminModels+"/demo/routes", clientbridge.ModelEdit{Model: clientbridge.Model{Routes: sampleModel().Routes}}, 200)
	require.Empty(t, f.request("GET", publicModels, "", 304, "W/"+tag).Body.String())
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{IDs: []string{"demo"}}, 200)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{IDs: []string{"demo"}}, 409)
	checkState("[]", `["demo"]`)
	live := get(tag)
	tag = live.Header().Get("ETag")
	require.Equal(t, "0.00", gjson.Get(live.Body.String(), "data.items.0.cache_write_price_cny").String())
	// The pricing guide's query lists the published models whose cache writes are free.
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM (SELECT model_id, tools, input_price_cny, cache_write_price_cny FROM public_pricing_catalog WHERE status = 'published' AND cache_write_price_cny = 0 ORDER BY model_id) q"))
	require.EqualValues(t, 1, gjson.Get(live.Body.String(), "data.catalog_version").Int())
	require.Equal(t, "CNY", gjson.Get(live.Body.String(), "data.currency").String())
	require.Equal(t, "Demo", gjson.Get(live.Body.String(), "data.items.0.display_name").String())
	require.Empty(t, f.request("GET", publicModels, "", 304, `"stale", `+tag).Body.String())
	for _, path := range []string{publicModels, "/api/public/pricing?view=website", "/api/v1/onebridge/prices"} {
		body := f.request("GET", path, "", 200).Body.String()
		require.Contains(t, body, "demo")
		for _, forbidden := range []string{"group_id", "upstream", "reference_prices", "inside-", "supplier", "1.01", "api_key", "USD", "priority", "account_id"} {
			require.NotContains(t, body, forbidden)
		}
	}
	m = sampleModel()
	m.Write = ""
	f.request("PUT", adminModels+"/demo", clientbridge.ModelEdit{Expected: 1, Model: m}, 422)
	checkState("[]", `["demo"]`)
	m = sampleModel()
	m.Input = "4.00"
	m.Name = "Demo Plus"
	f.request("PUT", adminModels+"/demo", clientbridge.ModelEdit{Expected: 1, Model: m}, 200)
	checkState(`["demo"]`, `["demo"]`)
	f.request("GET", publicModels, "", 304, tag)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{Expected: 1}, 200)
	require.Equal(t, "4.00", gjson.Get(get(tag).Body.String(), "data.items.0.input_price_cny").String())
	require.Contains(t, f.request("GET", "/api/v1/onebridge/prices", "", 200).Body.String(), "400000000")
	_, err := f.db.Exec("UPDATE accounts SET schedulable=false")
	require.NoError(t, err)
	require.Equal(t, "[]", gjson.Get(get(tag).Body.String(), "data.items").Raw)
	f.request("POST", "/v1/responses", modelInput, 503)
	_, err = f.db.Exec("UPDATE accounts SET schedulable=true")
	require.NoError(t, err)
	f.request("POST", adminModels+"/demo/unpublish?expected_version=2", "", 200)
	require.Equal(t, "[]", gjson.Get(get("").Body.String(), "data.items").Raw)
	f.request("POST", "/v1/responses", modelInput, 503)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{Expected: 3, IDs: []string{"demo"}}, 200)
	f.request("DELETE", adminModels+"/demo?expected_version=4", "", 200)
	f.request("POST", "/v1/responses", modelInput, 503)
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM public_pricing_catalog WHERE deleted_at IS NOT NULL"))
	require.Equal(t, "[]", gjson.Get(f.request("GET", adminModels, "", 200).Body.String(), "data.items").Raw)
	m.Routes = nil
	m.Status = "draft"
	f.request("POST", adminModels, clientbridge.ModelEdit{Expected: 5, Model: m}, 200)
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_effective_routes"))
	require.EqualValues(t, 5, f.scalar("SELECT count(*) FROM ob_catalog_publications"))
	require.Equal(t, "[]", gjson.Get(get("").Body.String(), "data.items").Raw)
}

func TestModelCatalogAffinity(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	fail := 0
	var sent []string
	f.h.http = nativeRoundTrip{send: func(req *http.Request) (*http.Response, error) {
		sent = append(sent, req.URL.Host)
		b, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, "shared", gjson.GetBytes(b, "prompt_cache_key").String())
		model := "inside-a"
		if req.URL.Host == "backup.invalid" {
			model = "inside-b"
		}
		require.Equal(t, model, gjson.GetBytes(b, "model").String())
		require.EqualValues(t, 2, gjson.GetBytes(b, "max_output_tokens").Int())
		if fail != 0 {
			code := fail
			fail = 0
			return nativeReply("application/json", "{}", code), nil
		}
		return modelReply(req, 6), nil
	}}
	run := func(want int) {
		t.Helper()
		w := f.request("POST", "/v1/responses", modelInput, want)
		if want == 200 {
			require.Equal(t, "demo", gjson.Get(w.Body.String(), "model").String())
		}
	}
	for i := 0; i < 3; i++ {
		run(200)
		f.cache.FastForward(10 * time.Minute)
	}
	require.Equal(t, []string{"first.invalid", "first.invalid", "first.invalid"}, sent)
	fail = 429
	run(200)
	require.Equal(t, []string{"first.invalid", "second.invalid"}, sent[3:])
	f.cache.FastForward(time.Minute * 10)
	run(200)
	require.Equal(t, "second.invalid", sent[5])
	f.busy[11] = true
	run(200)
	require.Equal(t, "first.invalid", sent[6])
	// No cross-group drift on a single failure, even when both slots are busy.
	for i := 0; i < 2; i++ {
		fail = 500
		run(502)
	}
	require.Equal(t, []string{"first.invalid", "first.invalid"}, sent[7:])
	fail = 500
	run(200)
	require.Equal(t, []string{"first.invalid", "backup.invalid"}, sent[9:])
	require.Equal(t, 60*time.Second, f.cache.TTL(circuitKey(1)+":open"))
	f.cache.FastForward(61 * time.Second)
	run(200)
	require.Equal(t, "backup.invalid", sent[11])
	f.cache.FastForward(14 * time.Minute)
	run(200)
	require.Equal(t, "backup.invalid", sent[12])
	f.cache.FastForward(15*time.Minute + time.Millisecond)
	run(200)
	require.Equal(t, "first.invalid", sent[13])
	require.EqualValues(t, 10, f.scalar("SELECT count(*) FROM ob_wallet_entries WHERE kind='settle'"))
	require.EqualValues(t, 2, f.scalar("SELECT count(*) FROM ob_wallet_entries WHERE kind='release'"))
	require.EqualValues(t, 10, f.scalar("SELECT count(*) FROM ob_reservations WHERE captured_units=4400 AND output_tokens=6 AND output_cap=2"))
	require.EqualValues(t, 14, f.scalar("SELECT count(*) FROM ob_route_attempts"))
	require.EqualValues(t, 0, f.scalar("SELECT held_grant+held_paid FROM ob_wallets WHERE user_id=1"))
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_routes WHERE NOT enabled AND tariff_version LIKE 'model/%'"))
}

func TestModelCatalogPriceLock(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	count := 0
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		count++
		if count == 1 {
			require.Positive(t, f.scalar("SELECT held_grant FROM ob_wallets WHERE user_id=1"))
			m := sampleModel()
			m.Output = "8.00"
			f.request("PUT", adminModels+"/demo", clientbridge.ModelEdit{Expected: 1, Model: m}, 200)
			f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{Expected: 1}, 200)
		}
		frame := fmt.Sprintf(`{"type":"response.completed","response":{"id":"stream-%d","object":"response","status":"completed","model":"inside-a","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":1000}}}`, count)
		return nativeReply("text/event-stream", "event: response.completed\ndata: "+frame+"\n\ndata: [DONE]\n\n", 200), nil
	}}
	for i, expected := range []int64{501400, 801400} {
		w := f.request("POST", "/v1/responses", strings.Replace(modelInput, `"input":`, `"stream":true,"input":`, 1), 200)
		require.Contains(t, w.Body.String(), `"model":"demo"`)
		require.NotContains(t, w.Body.String(), "inside-a")
		ref := fmt.Sprintf("stream-%d", i+1)
		var id string
		var billed, extra int64
		require.NoError(t, f.db.QueryRow("SELECT id,captured_units,additional_units FROM ob_reservations WHERE receipt_ref=$1", ref).Scan(&id, &billed, &extra))
		require.Equal(t, expected, billed)
		require.Positive(t, extra)
		require.NoError(t, f.h.store.Settle(context.Background(), id, &clientbridge.Receipt{Reference: ref, RetailUnits: expected}))
		require.Error(t, f.h.store.Settle(context.Background(), id, &clientbridge.Receipt{Reference: "duplicate", RetailUnits: 99}))
		require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_wallet_entries WHERE reservation_id=$1 AND kind='settle'", id))
	}
	f.request("DELETE", adminModels+"/demo?expected_version=2", "", 200)
	require.EqualValues(t, 2, f.scalar("SELECT count(*) FROM ob_reservations r JOIN ob_tariff_versions t ON t.version=r.tariff_version WHERE t.model='demo' AND r.state='settled'"))
}
func TestModelCatalogProtection(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) { return modelReply(r, 2000000), nil }}
	f.request("POST", "/v1/responses", modelInput, 200)
	require.EqualValues(t, 300000000, f.scalar("SELECT captured_units FROM ob_reservations"))
	require.EqualValues(t, 1000001400, f.scalar("SELECT reported_units FROM ob_reservations"))
	require.EqualValues(t, 0, f.scalar("SELECT held_paid+held_grant+available_paid+available_grant FROM ob_wallets WHERE user_id=1"))
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_receipt_discrepancies WHERE observed_state='insufficient_available_balance'"))
	f.request("POST", "/v1/responses", modelInput, 402)
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_route_attempts"))
	require.EqualValues(t, 4, f.scalar("SELECT count(*) FROM ob_effective_routes WHERE enabled"))
}
func TestModelCatalogSafeRetries(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	calls, refused := 0, ""
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		calls++
		b, e := io.ReadAll(r.Body)
		require.NoError(t, e)
		require.Equal(t, "false", gjson.GetBytes(b, "store").Raw)
		switch calls {
		case 1:
			return nil, context.DeadlineExceeded
		case 2:
			require.Equal(t, "second.invalid", r.URL.Host)
			return modelReply(r, 3), nil
		case 3:
			refused = r.URL.Host
			return nativeReply("application/json", "{}", 503), nil
		case 4:
			require.NotEqual(t, refused, r.URL.Host)
			return modelReply(r, 3), nil
		case 5:
			return nativeReply("text/event-stream", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"error\"}\n\n", 200), nil
		}
		return modelReply(r, 3), nil
	}}
	f.request("POST", "/v1/responses", modelInput, 200)
	require.Equal(t, 2, calls)
	require.False(t, f.cache.Exists(circuitKey(1)+":streak"))
	// Nothing is stored at the supplier, so a request that asked for it is as
	// safe to send again as any other.
	f.request("POST", "/v1/responses", strings.Replace(modelInput, `"input":`, `"store":true,"input":`, 1), 200)
	require.Equal(t, 4, calls)
	w := f.request("POST", "/v1/responses", strings.Replace(modelInput, `"input":`, `"stream":true,"input":`, 1), 200)
	require.Contains(t, w.Body.String(), "hello")
	require.Equal(t, 5, calls)
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='pending_evidence'"))
	f.request("POST", "/v1/responses", modelInput, 200)
	require.Equal(t, 6, calls)
	require.EqualValues(t, 3, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled'"))
}

// The hold is sized from the request's bytes. A reference to an item kept at
// the supplier would add input no hold has counted, so it is refused before
// any money is held, and nothing sent through the gateway is kept there.
func TestModelCatalogStatelessResponses(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	var sent [][]byte
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		b, e := io.ReadAll(r.Body)
		require.NoError(t, e)
		sent = append(sent, b)
		return modelReply(r, 3), nil
	}}
	wallet := f.scalar("SELECT available_paid+available_grant FROM ob_wallets WHERE user_id=1")
	for _, input := range []string{
		`[{"type":"item_reference","id":"msg_0123456789abcdef"}]`,
		`[{"id":"msg_0123456789abcdef"}]`,
		`[{"role":"user","content":"hello"},{"type":null,"id":"msg_0123456789abcdef"}]`,
	} {
		for _, store := range []string{"", `"store":true,`, `"store":false,`} {
			w := f.request("POST", "/v1/responses", `{"model":"demo",`+store+`"input":`+input+`,"max_output_tokens":2}`, 422)
			require.Contains(t, w.Body.String(), "unsupported_budget_profile")
		}
	}
	require.Empty(t, sent)
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_reservations"))
	require.Equal(t, wallet, f.scalar("SELECT available_paid+available_grant FROM ob_wallets WHERE user_id=1"))

	history := `[{"role":"user","content":"hello"},{"role":"assistant","id":"msg_0123456789abcdef","content":[{"type":"output_text","text":"kept  as sent"}]},{"role":"user","content":"again"}]`
	for _, store := range []string{"", `"store":true,`, `"store":false,`} {
		f.request("POST", "/v1/responses", `{"model":"demo",`+store+`"input":`+history+`,"max_output_tokens":2}`, 200)
	}
	require.Len(t, sent, 3)
	for _, b := range sent {
		require.Equal(t, "false", gjson.GetBytes(b, "store").Raw)
		require.Equal(t, history, gjson.GetBytes(b, "input").Raw)
		require.EqualValues(t, 1, strings.Count(string(b), `"store"`))
	}
	require.EqualValues(t, 3, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled'"))
}
func TestModelCatalogWorkBuddy(t *testing.T) {
	f := newCatalogFixture(t)
	m := sampleModel()
	m.Write = "3.00"
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 200)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{}, 200)
	input := `{"model":"demo","prompt_cache_key":"repeat","prompt_cache_retention":"24h","cache_control":{"type":"ephemeral"},"messages":[{"role":"system","content":[{"type":"text","text":"  exact & stable  ","cache_control":{"type":"ephemeral","ttl":"1h"}}]},{"role":"user","content":"hello","cache_control":{"type":"ephemeral"}}],"tools":[{"type":"function","function":{"name":"zeta","parameters":{"type":"object"}},"cache_control":{"type":"ephemeral"}},{"type":"function","function":{"name":"alpha"}}],"max_tokens":5}`
	var prefix []byte
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "/v1/responses", r.URL.Path)
		b, e := io.ReadAll(r.Body)
		require.NoError(t, e)
		if prefix == nil {
			prefix = b
		} else {
			require.Equal(t, prefix, b)
		}
		for path, want := range map[string]string{"input.0.role": "system", "input.0.content.0.text": "  exact & stable  ", "input.0.content.0.cache_control.ttl": "1h", "input.1.cache_control.type": "ephemeral", "tools.0.name": "zeta", "tools.0.cache_control.type": "ephemeral", "tools.1.name": "alpha", "prompt_cache_key": "repeat", "prompt_cache_retention": "24h", "cache_control.type": "ephemeral"} {
			require.Equal(t, want, gjson.GetBytes(b, path).String(), path)
		}
		return nativeReply("application/json", fmt.Sprintf(`{"id":"%s","object":"response","status":"completed","model":"inside-a","usage":{"input_tokens":12,"input_tokens_details":{"cached_tokens":4,"cache_write_tokens":2},"output_tokens":6}}`, uuid.NewString()), 200), nil
	}}
	for i := 0; i < 3; i++ {
		w := f.request("POST", "/v1/chat/completions", input, 200)
		require.Equal(t, "demo", gjson.Get(w.Body.String(), "model").String())
	}
	require.EqualValues(t, 3, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND captured_units=5000 AND cache_creation_tokens=2"))
}
func TestModelCatalogCodexMetadata(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		b, e := io.ReadAll(r.Body)
		require.NoError(t, e)
		require.Equal(t, "/v1/responses", r.URL.RequestURI())
		require.False(t, gjson.GetBytes(b, "client_metadata").Exists())
		require.Equal(t, "shared", gjson.GetBytes(b, "prompt_cache_key").String())
		require.Equal(t, "inside-a", gjson.GetBytes(b, "model").String())
		return modelReply(r, 2), nil
	}}
	f.request("POST", "/v1/responses?beta=true", modelInput, 422)
	f.request("POST", "/v1/chat/completions?beta=true", modelInput, 422)
	f.request("POST", "/v1/responses", `{"client_metadata":{"client":"codex"},`+modelInput[1:], 200)
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND cache_read_tokens=4 AND captured_units=2400"))
}

func TestModelCatalogDeviceContract(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	client := f.api.Group("/api/v1/client", func(c *gin.Context) { c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1}) })
	client.GET("/profile", f.h.Profile)
	client.POST("/devices/bind", f.h.Bind)
	call := func(method, path, header, body string, code int) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/client/"+path, strings.NewReader(body))
		r.Header.Set("OneBridge-Contract", header)
		r.Header.Set("Idempotency-Key", uuid.NewString())
		w := httptest.NewRecorder()
		f.api.ServeHTTP(w, r)
		require.Equal(t, code, w.Code)
		return w
	}
	legacy := call("GET", "profile", "", "", 200)
	active := call("GET", "profile", "0.1.0-draft.4", "", 200)
	require.NotEqual(t, legacy.Header().Get("ETag"), active.Header().Get("ETag"))
	require.Contains(t, active.Header().Get("Vary"), "OneBridge-Contract")
	require.Equal(t, "0.1.0-draft.2", gjson.Get(legacy.Body.String(), "data.contract_version").String())
	require.NotContains(t, legacy.Body.String(), "workbuddy")
	p := gjson.Get(active.Body.String(), "data")
	require.Equal(t, "0.1.0-draft.4", p.Get("contract_version").String())
	require.Equal(t, "CNY", p.Get("credit_currency").String())
	require.EqualValues(t, 8, p.Get("credit_scale").Int())
	require.Len(t, p.Get("routes").Array(), 2)
	for _, tool := range []string{"codex_cli", "workbuddy"} {
		require.Equal(t, "demo", p.Get(`routes.#(tool=="`+tool+`").model`).String())
		body := fmt.Sprintf(`{"tool":%q,"installation_id":%q,"label":"Fixture"}`, tool, uuid.NewString())
		dev := call("POST", "devices/bind", deviceContract, body, 201)
		require.Equal(t, tool, gjson.Get(dev.Body.String(), "data.tool").String())
	}
}

func TestModelCatalogMessages(t *testing.T) {
	f := newCatalogFixture(t)
	m := sampleModel()
	m.Tools = []string{"claude_code"}
	m.Write = "2.50"
	m.Routes = []clientbridge.ModelRoute{{Group: 3, Priority: 1, Enabled: true, Upstream: "inside-c"}}
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 200)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{}, 200)
	// The fixture takes its blocked list the way the server does, from the
	// configuration through the provider.
	rdb := redis.NewClient(&redis.Options{Addr: f.cache.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	provided, err := ProvideClientBridge(f.db, &config.Config{OneBridge: config.OneBridgeConfig{Enabled: true, GatewayOrigin: "https://gateway.invalid",
		BindingReplayKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)), BlockedAnthropicBetas: []string{"context-1m-", " Fast-Mode- ", ""}}},
		nil, nil, nil, nil, repository.NewModelCatalogCache(rdb), nil)
	require.NoError(t, err)
	f.h.blockedBetas = provided.blockedBetas
	prefix := `"system":[{"type":"text", "text":"line1\nline2", "cache_control":{"type":"ephemeral"}}],"tools":[{"name":"Z","input_schema":{"type":"object"}},{"name":"A","input_schema":{"type":"object"}}]`
	var betas [][]string
	var sent []byte
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "/v1/messages?beta=true", r.URL.RequestURI())
		b, e := io.ReadAll(r.Body)
		require.NoError(t, e)
		require.Contains(t, string(b), prefix)
		sent = b
		betas = append(betas, r.Header.Values("anthropic-beta"))
		return nativeReply("application/json", fmt.Sprintf(`{"id":"%s","type":"message","model":"inside-c","stop_reason":"end_turn","usage":{"input_tokens":6,"cache_read_input_tokens":4,"cache_creation_input_tokens":2,"output_tokens":6}}`, uuid.NewString()), 200), nil
	}}
	for _, query := range []string{"beta=false", "x=1", "beta=true&beta=true", "beta=true&x=1"} {
		f.request("POST", "/v1/messages?"+query, "{}", 422)
	}
	require.Zero(t, f.scalar("SELECT count(*) FROM ob_reservations"))
	body := `{"model":"demo","messages":[{"role":"user","content":"hi"}],"max_tokens":1,` + prefix + "}"
	f.request("POST", "/v1/messages?beta=true", body, 200)
	// Six input tokens at 2.00, four cache reads at 0.50, six output tokens at
	// 5.00 and the two cache writes at their own 2.50.
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND captured_units=4900 AND input_tokens=12 AND cache_creation_tokens=2"))
	// A beta that moves a request to a price the catalog does not carry stays
	// behind, on whichever header line it came. The rest goes on as sent.
	send := func(lines ...string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/messages?beta=true", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+f.key)
		r.Header.Set("anthropic-version", "2023-06-01")
		for _, line := range lines {
			r.Header.Add("anthropic-beta", line)
		}
		w := httptest.NewRecorder()
		f.api.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code, w.Body.String())
	}
	send("claude-code-20250219, context-1m-2025-08-07", "fast-mode-2026-02-01,interleaved-thinking-2025-05-14")
	send("CONTEXT-1M-2025-08-07", "fast-mode-2026-02-01")
	require.Equal(t, [][]string{nil, {"claude-code-20250219,interleaved-thinking-2025-05-14"}, nil}, betas)
	require.EqualValues(t, 3, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND captured_units=4900"))
	// Claude Code asks current models to think adaptively and names an effort.
	// Both reach the supplier as sent, and the charge is the usual one. A
	// budget beside the adaptive mode is refused before any hold.
	adaptive := `{"model":"demo","messages":[{"role":"user","content":"hi"}],"max_tokens":1,"thinking":{"type":"adaptive","display":"summarized"},"output_config":{"effort":"medium"},` + prefix + "}"
	f.request("POST", "/v1/messages?beta=true", adaptive, 200)
	require.Equal(t, `{"type":"adaptive","display":"summarized"}`, gjson.GetBytes(sent, "thinking").Raw)
	require.Equal(t, "medium", gjson.GetBytes(sent, "output_config.effort").String())
	require.EqualValues(t, 4, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND captured_units=4900"))
	budgeted := strings.Replace(adaptive, `"display":"summarized"`, `"budget_tokens":2048`, 1)
	require.Equal(t, "unsupported_budget_profile", gjson.Get(f.request("POST", "/v1/messages?beta=true", budgeted, 422).Body.String(), "error.reason").String())
	require.EqualValues(t, 4, f.scalar("SELECT count(*) FROM ob_reservations"))
}

type modelReadTimeout struct{}

func (modelReadTimeout) Read([]byte) (int, error) { return 0, context.DeadlineExceeded }

func TestModelCatalogUnsentRequests(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	ctx := context.Background()
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	down := map[string]bool{"first.invalid": true}
	lost := false
	var hosts []string
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		if lost {
			// The request arrived. Its answer did not.
			_, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			return nil, io.ErrUnexpectedEOF
		}
		if down[r.URL.Host] {
			return nil, refused
		}
		return modelReply(r, 6), nil
	}}
	run := func(body string, want int, sent ...string) {
		t.Helper()
		hosts = nil
		f.request("POST", "/v1/responses", body, want)
		require.Equal(t, sent, hosts)
	}
	held := func() int64 { return f.scalar("SELECT held_grant+held_paid FROM ob_wallets WHERE user_id=1") }
	count := func(state string) int64 {
		return f.scalar("SELECT count(*) FROM ob_reservations WHERE state=$1", state)
	}
	streak := func(group int64) string {
		n, _ := f.cache.Get(circuitKey(group) + ":streak")
		return n
	}

	// An unreachable account passes the request to the next one in its group.
	run(modelInput, 200, "first.invalid", "second.invalid")
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_route_attempts WHERE outcome='retryable' AND http_status IS NULL"))
	require.EqualValues(t, 1, count("settled"))

	// With the whole group unreachable nothing was sent, so nothing stays held.
	// Stored conversation state does not pin a request that never left.
	down["second.invalid"] = true
	stored := strings.Replace(modelInput, `"input":`, `"store":true,"input":`, 1)
	run(stored, 502, "second.invalid", "first.invalid")
	require.EqualValues(t, 1, count("released"))
	require.EqualValues(t, 0, count("pending_evidence"))
	require.EqualValues(t, 0, held())
	require.Equal(t, "2", streak(1))

	// The third failure in a row opens the circuit and the backup group answers.
	run(modelInput, 200, "first.invalid", "backup.invalid")
	require.Equal(t, time.Minute, f.cache.TTL(circuitKey(1)+":open"))
	require.EqualValues(t, 2, count("settled"))
	require.EqualValues(t, 0, held())

	// A request that left without an answer is never sent again. It still
	// counts against its group, and its hold waits for evidence.
	lost = true
	run(modelInput, 502, "backup.invalid")
	require.Equal(t, "1", streak(2))
	require.EqualValues(t, 1, count("pending_evidence"))
	require.Positive(t, held())

	run(modelInput, 502, "backup.invalid")
	require.Equal(t, "2", streak(2))
	var older, newer string
	require.NoError(t, f.db.QueryRow(`SELECT (array_agg(id::text ORDER BY created_at))[1],(array_agg(id::text ORDER BY created_at))[2]
 FROM ob_reservations WHERE state='pending_evidence'`).Scan(&older, &newer))

	// The sweep leaves a hold alone, however old, while a send is in flight or
	// unanswered. Once every send is known to have been refused, the hold goes
	// back as soon as its handler is certainly gone.
	sweep := func(id, outcome string, age time.Duration, limit int, remaining int64) {
		t.Helper()
		_, err := f.db.Exec("UPDATE ob_route_attempts SET outcome=$2 WHERE reservation_id=$1 AND outcome<>'retryable'", id, outcome)
		require.NoError(t, err)
		_, err = f.db.Exec("UPDATE ob_reservations SET created_at=now()-make_interval(secs=>$2) WHERE id=$1", id, age.Seconds())
		require.NoError(t, err)
		require.NoError(t, f.h.store.ReleaseExpired(ctx, limit))
		require.EqualValues(t, remaining, count("pending_evidence"))
	}
	sweep(older, "uncertain", time.Hour, 10, 2)
	sweep(newer, "sending", time.Hour, 10, 2)
	sweep(newer, "failed", time.Minute, 10, 2)
	// The unanswered hold is due first. It must not take the only place in
	// the batch from the one that can be released.
	_, err := f.db.Exec("UPDATE ob_reservations SET deadline=now()+interval '1 hour' WHERE id=$1", older)
	require.NoError(t, err)
	sweep(newer, "failed", time.Hour, 1, 1)
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_reservations WHERE id=$1 AND state='released'", newer))
	require.Positive(t, held())
}
func TestModelCatalogBreaker(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	ctx := context.Background()
	// The streak and affinity must survive a change of gateway instance.
	peerDB := redis.NewClient(&redis.Options{Addr: f.cache.Addr()})
	t.Cleanup(func() { _ = peerDB.Close() })
	peer := newModelRouter(repository.NewModelCatalogCache(peerDB), f.h.router.acquire, 0, 0)
	for _, r := range []*modelRouter{f.h.router, peer} {
		open, err := r.observe(ctx, 1, true)
		require.NoError(t, err)
		require.False(t, open)
	}
	f.h.router = peer
	calls := 0
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			res := nativeReply("application/json", "", 200)
			res.Body = io.NopCloser(modelReadTimeout{})
			return res, nil
		}
		require.Equal(t, "backup.invalid", r.URL.Host)
		return modelReply(r, 2), nil
	}}
	f.request("POST", "/v1/responses", modelInput, 200)
	f.cache.FastForward(62 * time.Second)
	f.request("POST", "/v1/responses", modelInput, 200)
	require.Equal(t, 3, calls)
	// A caller can change both settings without changing the default.
	custom := newModelRouter(peer.cache, peer.acquire, 2, 12)
	for _, failed := range []bool{true, false, true} {
		open, err := custom.observe(ctx, 3, failed)
		require.NoError(t, err)
		require.False(t, open)
	}
	open, err := custom.observe(ctx, 3, true)
	require.NoError(t, err)
	require.True(t, open)
	require.Equal(t, 12*time.Second, f.cache.TTL(circuitKey(3)+":open"))
	f.cache.FastForward(12 * time.Second)
	require.False(t, f.cache.Exists(circuitKey(3)+":open"))
}
func TestModelCatalogBusyPoolAndInvalidPublication(t *testing.T) {
	f := newCatalogFixture(t)
	m := sampleModel()
	m.Routes[0].Enabled = false
	m.Routes[1].Enabled = false
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 422)
	m = sampleModel()
	m.Routes[1].Priority = 1
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 422)
	m = sampleModel()
	m.Routes[0].Group = 4
	m.Routes[1].Enabled = false
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 200)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{}, 422)
	require.EqualValues(t, 0, f.scalar("SELECT version FROM ob_catalog_revision"))
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_model_routes"))
	f.request("PUT", adminModels+"/demo/routes", clientbridge.ModelEdit{Model: clientbridge.Model{Routes: sampleModel().Routes}}, 200)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{}, 200)
	_, err := f.db.Exec("UPDATE accounts SET schedulable=false WHERE id IN(10,11)")
	require.NoError(t, err)
	f.request("POST", "/v1/responses", modelInput, 503)
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_route_attempts"))
	require.EqualValues(t, 0, f.scalar("SELECT held_grant FROM ob_wallets WHERE user_id=1"))
	n := clientbridge.NativeRequest{Model: "demo", Body: []byte(modelInput)}
	require.Equal(t, modelSession(1, n, "a"), modelSession(1, n, "b"))
	require.NotEqual(t, modelSession(1, n, "a"), modelSession(2, n, "a"))
	n.Body = nil
	require.NotEqual(t, modelSession(1, n, "a"), modelSession(1, n, "b"))
}

func TestModelCatalogThreeRoundsWithCircuit(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	f.busy[11] = true
	var hosts []string
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		body, e := io.ReadAll(r.Body)
		require.NoError(t, e)
		key := gjson.GetBytes(body, "prompt_cache_key").String()
		if strings.HasPrefix(key, "peer-") {
			require.Equal(t, "first.invalid", r.URL.Host)
			return nativeReply("application/json", "{}", 500), nil
		}
		require.Equal(t, "shared", key)
		hosts = append(hosts, r.URL.Host)
		if len(hosts) == 2 {
			return nativeReply("application/json", "{}", 500), nil
		}
		return modelReply(r, 6), nil
	}}
	f.request("POST", "/v1/responses", modelInput, 200)
	// The shared conversation's second turn sees the third consecutive 500.
	for i := 0; i < 2; i++ {
		peer := strings.Replace(modelInput, "shared", fmt.Sprintf("peer-%d", i), 1)
		f.request("POST", "/v1/responses", peer, 502)
		require.False(t, f.cache.Exists(circuitKey(1)+":open"))
	}
	f.request("POST", "/v1/responses", modelInput, 200)
	require.Equal(t, time.Minute, f.cache.TTL(circuitKey(1)+":open"))
	f.cache.FastForward(61 * time.Second)
	f.request("POST", "/v1/responses", modelInput, 200)
	require.Equal(t, []string{"first.invalid", "first.invalid", "backup.invalid", "backup.invalid"}, hosts)
	require.EqualValues(t, 3, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND captured_units=4400"))
	require.EqualValues(t, 3, f.scalar("SELECT count(*) FROM ob_wallet_entries WHERE kind='settle'"))
	require.EqualValues(t, 2, f.scalar("SELECT count(*) FROM ob_wallet_entries WHERE kind='release'"))
}

func TestModelCatalogConcurrentCalls(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) { return modelReply(r, 2), nil }}
	const n = 6
	var group sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			f.request("POST", "/v1/responses", modelInput, 200)
		}()
	}
	close(start)
	group.Wait()
	require.EqualValues(t, n, f.scalar("SELECT count(DISTINCT reservation_id) FROM ob_wallet_entries WHERE kind='settle'"))
	require.EqualValues(t, n, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND captured_units=2400"))
	require.EqualValues(t, 0, f.scalar("SELECT held_grant+held_paid FROM ob_wallets WHERE user_id=1"))
}

// A client that leaves mid-stream neither cancels the supplier call nor
// escapes the charge: the hold settles from the terminal usage.
func TestModelCatalogAbandonedStream(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	body, supplier := io.Pipe()
	sent := make(chan *http.Request, 1)
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		sent <- r
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: body}, nil
	}}
	client, leave := context.WithCancel(context.Background())
	defer leave()
	r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(strings.Replace(modelInput, `"input":`, `"stream":true,"input":`, 1))).WithContext(client)
	r.Header.Set("Authorization", "Bearer "+f.key)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.api.ServeHTTP(w, r)
	}()
	var out *http.Request
	select {
	case out = <-sent:
	case <-done:
		t.Fatalf("no supplier call: %d %s", w.Code, w.Body.String())
	}
	_, e := io.WriteString(supplier, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
	require.NoError(t, e)
	leave()
	require.NoError(t, out.Context().Err())
	_, e = io.WriteString(supplier, `data: {"type":"response.completed","response":{"id":"abandoned","object":"response","status":"completed","model":"inside-a","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2}}}`+"\n\n")
	require.NoError(t, e)
	require.NoError(t, supplier.Close())
	<-done
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND receipt_ref='abandoned' AND captured_units=2400"))
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_route_attempts WHERE outcome='completed'"))
	require.EqualValues(t, 0, f.scalar("SELECT held_grant+held_paid FROM ob_wallets WHERE user_id=1"))
}

func TestModelCatalogOpenSendLimit(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	const limit = 10
	entered := make(chan struct{}, limit)
	release := make(chan struct{})
	var sends atomic.Int32
	f.h.http = nativeRoundTrip{send: func(r *http.Request) (*http.Response, error) {
		if sends.Add(1) <= limit {
			entered <- struct{}{}
			<-release
		}
		return modelReply(r, 2), nil
	}}
	var group sync.WaitGroup
	for i := 0; i < limit; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			f.request("POST", "/v1/responses", modelInput, 200)
		}()
	}
	for i := 0; i < limit; i++ {
		<-entered
	}
	w := f.request("POST", "/v1/responses", modelInput, 429)
	require.Equal(t, "concurrency_limited", gjson.Get(w.Body.String(), "error.reason").String())
	require.EqualValues(t, limit, f.scalar("SELECT count(*) FROM ob_reservations"))
	close(release)
	group.Wait()
	f.request("POST", "/v1/responses", modelInput, 200)
	require.EqualValues(t, limit+1, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled'"))
}
