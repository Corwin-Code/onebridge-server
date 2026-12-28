//go:build integration

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const adminModels = "/api/admin/models"
const publicModels = "/api/v1/public/models"

const modelPath = "/v1/chat/completions"
const modelInput = `{"model":"demo","messages":[{"role":"user","content":"hello"}],"max_tokens":2}`

type catalogFixture struct {
	t   *testing.T
	db  *sql.DB
	h   *ClientBridgeHandler
	api *gin.Engine
	key string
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
	f := &catalogFixture{t: t, db: db, key: device.Key, api: gin.New()}
	f.h = &ClientBridgeHandler{store: s, maxBody: 1 << 20}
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
	if len(tags) > 0 {
		r.Header.Set("If-None-Match", tags[0])
	}
	w := httptest.NewRecorder()
	f.api.ServeHTTP(w, r)
	require.Equal(f.t, code, w.Code, "%s %s %s", method, url, w.Body.String())
	return w
}

// serve lists models for the native path and gives the handler a path that
// prices them, as the server's always does. A model is listed once the catalog
// has it. The path charges one yuan per million input tokens and two per
// million of output, whatever the operator recorded with the model.
func (f *catalogFixture) serve(models ...string) {
	f.t.Helper()
	for _, model := range models {
		_, err := f.db.Exec(`INSERT INTO ob_native_routes(model_id,group_id) VALUES ($1,1)`, model)
		require.NoError(f.t, err)
	}
	f.h.native = &nativeBilling{minimum: clientbridge.UnitsPerYuan, concurrency: 10, unpaidConcurrency: 2, unpaidOutput: 16000, gate: strictNativeGate(),
		group: func(_ context.Context, id int64) (*service.Group, error) {
			return &service.Group{ID: id, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1}, nil
		},
		prices: func(context.Context, *service.Group, string) (*service.ContextPricingSchedule, float64, error) {
			in, out := 1e-6, 2e-6
			return &service.ContextPricingSchedule{Tiers: []service.ContextPricingTier{{Input: &in, Output: &out}}}, 1, nil
		},
	}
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
func TestModelCatalogLifecycle(t *testing.T) {
	f := newCatalogFixture(t)
	f.serve()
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
	// A published model is offered to nobody until the native path lists it:
	// nothing else could serve it. Publishing writes no price to charge at.
	checkState("[]", "[]")
	unlisted := get(tag)
	tag = unlisted.Header().Get("ETag")
	require.EqualValues(t, 1, gjson.Get(unlisted.Body.String(), "data.catalog_version").Int())
	require.Equal(t, "[]", gjson.Get(unlisted.Body.String(), "data.items").Raw)
	require.Equal(t, "[]", gjson.Get(f.request("GET", "/api/v1/onebridge/prices", "", 200).Body.String(), "data.routes").Raw)
	require.Zero(t, f.scalar("SELECT count(*) FROM ob_tariff_versions WHERE model='demo'"))
	require.EqualValues(t, 2, f.scalar("SELECT count(*) FROM ob_model_routes WHERE model_id='demo'"))
	f.serve("demo")
	checkState("[]", `["demo"]`)
	live := get(tag)
	tag = live.Header().Get("ETag")
	require.EqualValues(t, 1, gjson.Get(live.Body.String(), "data.catalog_version").Int())
	require.Equal(t, "CNY", gjson.Get(live.Body.String(), "data.currency").String())
	require.Equal(t, "Demo", gjson.Get(live.Body.String(), "data.items.0.display_name").String())
	// The catalog states what the path charges, not what was recorded.
	require.Equal(t, "1.00", gjson.Get(live.Body.String(), "data.items.0.input_price_cny").String())
	require.Equal(t, "2.00", gjson.Get(live.Body.String(), "data.items.0.output_price_cny").String())
	require.Equal(t, "0.00", gjson.Get(live.Body.String(), "data.items.0.cache_write_price_cny").String())
	require.Empty(t, f.request("GET", publicModels, "", 304, `"stale", `+tag).Body.String())
	for _, path := range []string{publicModels, "/api/public/pricing?view=website", "/api/v1/onebridge/prices"} {
		body := f.request("GET", path, "", 200).Body.String()
		require.Contains(t, body, "demo")
		for _, forbidden := range []string{"group_id", "upstream", "reference_prices", "inside-", "supplier", "1.01", "api_key", "USD", "priority", "account_id", "retail_token_bands"} {
			require.NotContains(t, body, forbidden)
		}
	}
	// A route names the catalog version the model was published at.
	routes := gjson.Get(f.request("GET", "/api/v1/onebridge/prices", "", 200).Body.String(), "data.routes")
	require.Len(t, routes.Array(), 2)
	require.Equal(t, "codex_cli", routes.Get("0.tool").String())
	require.Equal(t, "responses", routes.Get("0.protocol").String())
	require.Equal(t, "catalog/1", routes.Get("0.tariff_version").String())
	require.Equal(t, "workbuddy", routes.Get("1.tool").String())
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
	renamed := get(tag)
	tag = renamed.Header().Get("ETag")
	require.Equal(t, "Demo Plus", gjson.Get(renamed.Body.String(), "data.items.0.display_name").String())
	require.Equal(t, "1.00", gjson.Get(renamed.Body.String(), "data.items.0.input_price_cny").String())
	require.Equal(t, "catalog/2", gjson.Get(f.request("GET", "/api/v1/onebridge/prices", "", 200).Body.String(), "data.routes.0.tariff_version").String())
	// The group the model is served from decides whether it is offered. The
	// accounts in it are the gateway's to choose from.
	_, err := f.db.Exec("UPDATE groups SET status='inactive' WHERE id=1")
	require.NoError(t, err)
	require.Equal(t, "[]", gjson.Get(get(tag).Body.String(), "data.items").Raw)
	checkState("[]", "[]")
	f.request("POST", modelPath, modelInput, 503)
	_, err = f.db.Exec("UPDATE groups SET status='active' WHERE id=1")
	require.NoError(t, err)
	checkState("[]", `["demo"]`)
	f.request("POST", adminModels+"/demo/unpublish?expected_version=2", "", 200)
	require.Equal(t, "[]", gjson.Get(get("").Body.String(), "data.items").Raw)
	f.request("POST", modelPath, modelInput, 503)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{Expected: 3, IDs: []string{"demo"}}, 200)
	require.Len(t, gjson.Get(get("").Body.String(), "data.items").Array(), 1)
	f.request("DELETE", adminModels+"/demo?expected_version=4", "", 200)
	f.request("POST", modelPath, modelInput, 503)
	require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM public_pricing_catalog WHERE deleted_at IS NOT NULL"))
	require.Equal(t, "[]", gjson.Get(f.request("GET", adminModels, "", 200).Body.String(), "data.items").Raw)
	m.Routes = nil
	m.Status = "draft"
	f.request("POST", adminModels, clientbridge.ModelEdit{Expected: 5, Model: m}, 200)
	require.EqualValues(t, 5, f.scalar("SELECT count(*) FROM ob_catalog_publications"))
	require.Equal(t, "[]", gjson.Get(get("").Body.String(), "data.items").Raw)
	require.Zero(t, f.scalar("SELECT count(*) FROM ob_tariff_versions WHERE model='demo'"))
}

// A device key is served by the native path or not at all. A published model
// the path does not list is refused to every tool, and nothing is held for
// the request.
func TestModelCatalogRefusesWhatIsNotListed(t *testing.T) {
	f := newCatalogFixture(t)
	f.publish()
	const responses = `{"model":"demo","input":"hello","max_output_tokens":2}`
	const messages = `{"model":"demo","messages":[{"role":"user","content":"hello"}],"max_tokens":2}`
	refused := func() {
		t.Helper()
		for path, body := range map[string]string{"/v1/responses": responses, "/v1/messages": messages, modelPath: modelInput} {
			w := f.request("POST", path, body, 503)
			require.Equal(t, "service_unavailable", gjson.Get(w.Body.String(), "error.reason").String(), path)
		}
	}
	// A handler built without the native path has nowhere to send a request.
	refused()
	// The server always has the path. A model that is published and not
	// routed there is refused by it.
	f.serve()
	refused()
	// A query string is refused on every path but the one Claude Code sends.
	f.request("POST", "/v1/responses?beta=true", responses, 422)
	f.request("POST", modelPath+"?beta=true", modelInput, 422)
	f.request("POST", "/v1/messages?beta=true", messages, 503)
	require.Zero(t, f.scalar("SELECT count(*) FROM ob_reservations"))
	require.Zero(t, f.scalar("SELECT held_paid+held_grant FROM ob_wallets WHERE user_id=1"))
	require.EqualValues(t, 300000000, f.scalar("SELECT available_grant FROM ob_wallets WHERE user_id=1"))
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
	// Published and not listed for the native path: a client is not told of
	// a route it cannot use.
	f.serve()
	unserved := call("GET", "profile", "0.1.0-draft.4", "", 200)
	require.Equal(t, "[]", gjson.Get(unserved.Body.String(), "data.routes").Raw)
	f.serve("demo")
	legacy := call("GET", "profile", "", "", 200)
	active := call("GET", "profile", "0.1.0-draft.4", "", 200)
	require.NotEqual(t, unserved.Header().Get("ETag"), active.Header().Get("ETag"))
	require.NotEqual(t, legacy.Header().Get("ETag"), active.Header().Get("ETag"))
	require.Contains(t, active.Header().Get("Vary"), "OneBridge-Contract")
	require.Equal(t, "0.1.0-draft.2", gjson.Get(legacy.Body.String(), "data.contract_version").String())
	require.NotContains(t, legacy.Body.String(), "workbuddy")
	p := gjson.Get(active.Body.String(), "data")
	require.Equal(t, "0.1.0-draft.4", p.Get("contract_version").String())
	require.Equal(t, "CNY", p.Get("credit_currency").String())
	require.EqualValues(t, 8, p.Get("credit_scale").Int())
	require.Len(t, p.Get("routes").Array(), 2)
	for tool, protocol := range map[string]string{"codex_cli": "responses", "workbuddy": "responses"} {
		route := p.Get(`routes.#(tool=="` + tool + `")`)
		require.Equal(t, "demo", route.Get("model").String())
		require.Equal(t, protocol, route.Get("protocol").String(), tool)
		// A route names the catalog version of its model. What the model
		// costs is in the model catalog, and a route carries no prices.
		require.Equal(t, "catalog/1", route.Get("tariff_version").String(), tool)
		require.True(t, route.Get("trial_available").Bool(), tool)
		require.False(t, route.Get("active_test_allowed").Bool(), tool)
		require.False(t, route.Get("retail_token_bands").Exists(), tool)
		body := fmt.Sprintf(`{"tool":%q,"installation_id":%q,"label":"Fixture"}`, tool, uuid.NewString())
		dev := call("POST", "devices/bind", deviceContract, body, 201)
		require.Equal(t, tool, gjson.Get(dev.Body.String(), "data.tool").String())
	}
}

// What is saved with a model is checked when it is saved and again when it is
// published. A publication that fails writes nothing.
func TestModelCatalogInvalidPublication(t *testing.T) {
	f := newCatalogFixture(t)
	m := sampleModel()
	m.Routes[0].Enabled = false
	m.Routes[1].Enabled = false
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 422)
	m = sampleModel()
	m.Routes[1].Priority = 1
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 422)
	m = sampleModel()
	m.Routes[0].Group = 99
	m.Routes[1].Enabled = false
	f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 200)
	require.Equal(t, "invalid_model_route", gjson.Get(f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{}, 422).Body.String(), "reason").String())
	require.EqualValues(t, 0, f.scalar("SELECT version FROM ob_catalog_revision"))
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_model_routes"))
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_catalog_publications"))
	f.request("PUT", adminModels+"/demo/routes", clientbridge.ModelEdit{Model: clientbridge.Model{Routes: sampleModel().Routes}}, 200)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{}, 200)
	require.EqualValues(t, 1, f.scalar("SELECT version FROM ob_catalog_revision"))
	require.EqualValues(t, 2, f.scalar("SELECT count(*) FROM ob_model_routes"))
}

// A model offered to WorkBuddy alone is named by the protocol that tool
// speaks, and one offered to several tools by those of the others.
func TestModelCatalogNamesTheProtocol(t *testing.T) {
	f := newCatalogFixture(t)
	for id, tc := range map[string]struct {
		tools    []string
		protocol string
	}{
		"chat-only": {[]string{"workbuddy"}, "chat/completions"},
		"shared":    {[]string{"codex_cli", "workbuddy"}, "responses"},
		"claude":    {[]string{"claude_code"}, "messages"},
		"all":       {[]string{"claude_code", "codex_cli", "workbuddy"}, "messages / responses"},
	} {
		m := sampleModel()
		m.ID, m.Tools = id, tc.tools
		version := f.scalar("SELECT version FROM ob_catalog_revision")
		f.request("POST", adminModels, clientbridge.ModelEdit{Expected: version, Model: m}, 200)
		f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{Expected: version}, 200)
		var protocol string
		require.NoError(t, f.db.QueryRow("SELECT protocol FROM public_pricing_catalog WHERE model_id=$1", id).Scan(&protocol))
		require.Equal(t, tc.protocol, protocol, id)
	}
}
