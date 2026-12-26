//go:build integration

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// nativeHandOff is what the handler after ManagedGateway found in the request.
type nativeHandOff struct {
	reached bool
	native  bool
	key     *service.APIKey
	subject middleware.AuthSubject
	role    string
	group   *service.Group
	userID  any
	body    string
	ctx     context.Context
}

type nativeEntry struct {
	t       *testing.T
	db      *sql.DB
	store   *clientbridge.Store
	h       *ClientBridgeHandler
	router  *gin.Engine
	seen    *nativeHandOff
	group   *service.Group
	groupOK error
	ceiling float64
	priced  bool
	// unlisted, when set, is why the public catalog cannot state a price.
	unlisted error
	asked    []service.InflightEstimateRequest
	groups   int
	reply    string // the body of the last answer
	// answer, when set, writes the answer of the handler after the entry.
	answer func(*gin.Context)
}

func defaultNativeGate() *clientbridge.Gate {
	lists := config.DefaultNativeGate()
	return clientbridge.NewGate(clientbridge.GateRules(lists.Messages), clientbridge.GateRules(lists.Responses))
}

func newNativeEntry(t *testing.T) *nativeEntry {
	t.Helper()
	db := onebridgefixture.Database(t)
	store, err := clientbridge.New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO ob_wallets(user_id) VALUES (1),(2);
 INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES (1,'fixture','trial',300000000),(2,'fixture','trial',300000000);
 INSERT INTO groups(id,platform) VALUES (901,'anthropic'),(902,'openai');
 INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version) VALUES
 ('native-claude','messages','{claude_code}',1,0,2,true,1),('native-gpt','responses','{codex_cli}',1,0,2,true,1);
 INSERT INTO ob_native_routes(model_id,group_id) VALUES ('native-claude',901),('native-gpt',902);
 INSERT INTO ob_native_accounts(user_id) VALUES (1)`)
	require.NoError(t, err)
	e := &nativeEntry{t: t, db: db, store: store, seen: &nativeHandOff{}, priced: true,
		group: &service.Group{ID: 901, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, RateMultiplier: 2}}
	e.h = &ClientBridgeHandler{store: store, maxBody: 1 << 20}
	e.h.native = &nativeBilling{
		minimum:           clientbridge.UnitsPerYuan,
		concurrency:       10,
		unpaidConcurrency: 2,
		unpaidOutput:      16000,
		gate:              defaultNativeGate(),
		group: func(_ context.Context, id int64) (*service.Group, error) {
			e.groups++
			if e.groupOK != nil {
				return nil, e.groupOK
			}
			group := *e.group
			group.ID = id
			return &group, nil
		},
		ceiling: func(_ context.Context, key *service.APIKey, req service.InflightEstimateRequest) (float64, bool) {
			require.NotNil(t, key.Group)
			e.asked = append(e.asked, req)
			return e.ceiling, e.priced
		},
		prices: func(_ context.Context, group *service.Group, _ string) (*service.ContextPricingSchedule, float64, error) {
			if e.unlisted != nil {
				return nil, 0, e.unlisted
			}
			in, out := 1e-6, 2e-6
			return &service.ContextPricingSchedule{Tiers: []service.ContextPricingTier{{Input: &in, Output: &out}}}, group.RateMultiplier, nil
		},
	}
	gin.SetMode(gin.TestMode)
	e.router = gin.New()
	next := func(c *gin.Context) {
		seen := &nativeHandOff{reached: true, native: ManagedNative(c), ctx: c.Request.Context()}
		seen.key, _ = middleware.GetAPIKeyFromContext(c)
		seen.subject, _ = middleware.GetAuthSubjectFromContext(c)
		seen.role, _ = middleware.GetUserRoleFromContext(c)
		seen.group, _ = c.Request.Context().Value(ctxkey.Group).(*service.Group)
		seen.userID = c.Request.Context().Value(ctxkey.UserID)
		raw, _ := io.ReadAll(c.Request.Body)
		seen.body = string(raw)
		*e.seen = *seen
		if e.answer != nil {
			e.answer(c)
			return
		}
		c.Status(http.StatusTeapot)
	}
	// The routes run key authentication after ManagedGateway under this same
	// condition; here the next handler stands in for everything after it.
	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/responses", "/v1/responses/compact",
		"/v1/responses/input_tokens", "/responses/compact", "/backend-api/codex/responses/compact"} {
		e.router.POST(path, e.h.ManagedGateway, next)
	}
	return e
}

func (e *nativeEntry) device(user int64, tool string) clientbridge.BoundDevice {
	e.t.Helper()
	d, created, err := e.store.Bind(context.Background(), user, uuid.NewString(), clientbridge.DeviceBind{Installation: uuid.NewString(), Tool: tool})
	require.NoError(e.t, err)
	require.True(e.t, created)
	return d
}

func (e *nativeEntry) post(path, credential, body string) (int, string) {
	e.t.Helper()
	*e.seen = nativeHandOff{}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if strings.HasPrefix(path, "/v1/messages") {
		req.Header.Set("x-api-key", credential)
	} else {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	e.router.ServeHTTP(w, req)
	var reply struct {
		Error struct {
			Reason string `json:"reason"`
		} `json:"error"`
	}
	e.reply = w.Body.String()
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	return w.Code, reply.Error.Reason
}

const nativeMessages = `{"model":"native-claude","max_tokens":2048,"messages":[{"role":"user","content":"hi"}]}`

// A request handed to the native gateway carries what key authentication would
// have left in it, built from the device binding and the wallet.
func TestManagedGatewayNativeHandOff(t *testing.T) {
	e := newNativeEntry(t)
	d := e.device(1, "claude_code")

	status, _ := e.post("/v1/messages", d.Key, nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	seen := e.seen
	require.True(t, seen.reached)
	require.True(t, seen.native)

	var keyID int64
	require.NoError(t, e.db.QueryRow(`SELECT api_key_id FROM ob_device_bindings WHERE id=$1`, d.ID).Scan(&keyID))
	require.NotNil(t, seen.key)
	require.Equal(t, keyID, seen.key.ID)
	require.EqualValues(t, 1, seen.key.UserID)
	require.Equal(t, service.StatusActive, seen.key.Status)
	require.Empty(t, seen.key.Key, "the row's secret never enters the request")
	require.NotNil(t, seen.key.GroupID)
	require.EqualValues(t, 901, *seen.key.GroupID)
	require.Same(t, seen.key.Group, seen.group)
	require.EqualValues(t, 901, seen.group.ID)

	require.NotNil(t, seen.key.User)
	require.EqualValues(t, 1, seen.key.User.ID)
	require.Equal(t, service.StatusActive, seen.key.User.Status)
	require.Equal(t, service.RoleUser, seen.key.User.Role)
	// The account has never paid, so it runs two requests at once.
	require.Equal(t, 2, seen.key.User.Concurrency)
	require.Equal(t, 3.0, seen.key.User.Balance)
	require.False(t, seen.key.User.BalanceNotifyEnabled)
	require.Equal(t, middleware.AuthSubject{UserID: 1, Concurrency: 2}, seen.subject)
	require.Equal(t, service.RoleUser, seen.role)
	require.EqualValues(t, 1, seen.userID)
	require.JSONEq(t, nativeMessages, seen.body)

	// The estimate saw this request on this key.
	require.Equal(t, []service.InflightEstimateRequest{{Model: "native-claude", BodyBytes: len(nativeMessages), MaxTokens: 2048}}, e.asked)

	// The balance the gateway checks is the wallet, read when asked.
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(billing.Stop)
	balance, err := billing.GetUserBalance(seen.ctx, 1)
	require.NoError(t, err)
	require.Equal(t, 3.0, balance)
	_, err = e.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES (1,'usage:1:spent','usage',-125000000)`)
	require.NoError(t, err)
	balance, err = billing.GetUserBalance(seen.ctx, 1)
	require.NoError(t, err)
	require.Equal(t, 1.75, balance)

	// The next request reuses the binding's key row.
	status, _ = e.post("/v1/messages", d.Key, nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	require.Equal(t, keyID, e.seen.key.ID)
	require.Equal(t, 1.75, e.seen.key.User.Balance)
}

func TestManagedGatewayNativeResponses(t *testing.T) {
	e := newNativeEntry(t)
	e.group.Platform = service.PlatformOpenAI
	d := e.device(1, "codex_cli")
	status, _ := e.post("/v1/responses", d.Key, `{"model":"native-gpt","input":"hi","max_output_tokens":512,"store":true,"client_metadata":{"session":"s1"}}`)
	require.Equal(t, http.StatusTeapot, status)
	require.True(t, e.seen.native)
	require.EqualValues(t, 902, *e.seen.key.GroupID)
	require.JSONEq(t, `{"model":"native-gpt","input":"hi","max_output_tokens":512,"store":false}`, e.seen.body)
	require.Len(t, e.asked, 1)
	require.Equal(t, 512, e.asked[0].MaxTokens)
	require.Equal(t, len(e.seen.body), e.asked[0].BodyBytes)
}

// The native gateway sends a compaction on without the output limit it names,
// so an account that has never paid cannot lower its worst case by naming a
// small one there.
func TestManagedGatewayNativeUnpaidCompactionEstimate(t *testing.T) {
	e := newNativeEntry(t)
	e.group.Platform = service.PlatformOpenAI
	d := e.device(1, "codex_cli")
	const small = `{"model":"native-gpt","input":[{"role":"user","content":"hi"}],"max_output_tokens":1}`
	const triggered = `{"model":"native-gpt","input":[{"role":"user","content":"hi"},{"type":"compaction_trigger"}],"max_output_tokens":1}`
	estimated := func(path, body string) int {
		t.Helper()
		e.asked = nil
		status, _ := e.post(path, d.Key, body)
		require.Equal(t, http.StatusTeapot, status, path)
		require.Len(t, e.asked, 1, path)
		return e.asked[0].MaxTokens
	}
	require.Equal(t, 1, estimated("/v1/responses", small))
	for _, path := range []string{"/v1/responses/compact", "/responses/compact", "/backend-api/codex/responses/compact"} {
		require.Zero(t, estimated(path, small), path)
	}
	// A request with a compaction trigger is sent on as a compaction.
	require.Zero(t, estimated("/v1/responses", triggered))
	// The limit goes on in the body as the client wrote it, for the gateway
	// to drop or keep.
	require.EqualValues(t, 1, gjson.Get(e.seen.body, "max_output_tokens").Int())

	// A paying account is estimated at what it names, as on any request.
	_, err := e.db.Exec(`INSERT INTO ob_payment_channels(method,issuer,merchant_ref,provider_instance_id,enabled) VALUES ('alipay_qr','issuer','merchant',1,true);
 INSERT INTO ob_products(id,amount_fen,paid_units,enabled) VALUES ('p10',1000,1000000000,true);
 INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,amount_fen,paid_units,grant_units,state,expires_at)
 VALUES ('first',1,'first','p10','alipay_qr','issuer','merchant',1,1000,1000000000,0,'credited',now()+interval '1 hour')`)
	require.NoError(t, err)
	require.Equal(t, 1, estimated("/v1/responses/compact", small))
	require.Equal(t, 1, estimated("/v1/responses", triggered))
}

// An account that has never paid is handed on with the lowered max_tokens in
// its body, and the estimate is asked about that body. A responses request is
// handed on without a limit and estimated at the most it may produce. Either
// way the account runs two requests at once until it has paid.
func TestManagedGatewayNativeLimitsUnpaidOutput(t *testing.T) {
	e := newNativeEntry(t)
	claude, codex := e.device(1, "claude_code"), e.device(1, "codex_cli")
	const messages = `{"model":"native-claude","max_tokens":128000,"messages":[{"role":"user","content":"hi"}]}`
	const responses = `{"model":"native-gpt","input":"hi"}`

	status, _ := e.post("/v1/messages", claude.Key, messages)
	require.Equal(t, http.StatusTeapot, status)
	require.Equal(t, `{"model":"native-claude","max_tokens":16000,"messages":[{"role":"user","content":"hi"}]}`, e.seen.body)
	require.Len(t, e.asked, 1)
	require.Equal(t, 16000, e.asked[0].MaxTokens)
	require.Equal(t, len(e.seen.body), e.asked[0].BodyBytes)
	e.group.Platform = service.PlatformOpenAI
	status, _ = e.post("/v1/responses", codex.Key, responses)
	require.Equal(t, http.StatusTeapot, status)
	require.JSONEq(t, `{"model":"native-gpt","input":"hi","store":false}`, e.seen.body)
	require.Len(t, e.asked, 2)
	require.Zero(t, e.asked[1].MaxTokens)
	require.Equal(t, 2, e.seen.key.User.Concurrency)
	require.Equal(t, 2, e.seen.subject.Concurrency)

	// A paying account is handed on as its client wrote the request.
	_, err := e.db.Exec(`INSERT INTO ob_payment_channels(method,issuer,merchant_ref,provider_instance_id,enabled) VALUES ('alipay_qr','issuer','merchant',1,true);
 INSERT INTO ob_products(id,amount_fen,paid_units,enabled) VALUES ('p10',1000,1000000000,true);
 INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,amount_fen,paid_units,grant_units,state,expires_at)
 VALUES ('first',1,'first','p10','alipay_qr','issuer','merchant',1,1000,1000000000,0,'credited',now()+interval '1 hour')`)
	require.NoError(t, err)
	e.asked = nil
	e.group.Platform = service.PlatformAnthropic
	status, _ = e.post("/v1/messages", claude.Key, messages)
	require.Equal(t, http.StatusTeapot, status)
	require.Equal(t, messages, e.seen.body)
	require.Len(t, e.asked, 1)
	require.Equal(t, 128000, e.asked[0].MaxTokens)
	require.Equal(t, 10, e.seen.key.User.Concurrency)
	require.Equal(t, 10, e.seen.subject.Concurrency)
}

// Every refusal ends the request at the entry: nothing after it runs.
func TestManagedGatewayNativeRefusals(t *testing.T) {
	e := newNativeEntry(t)
	d := e.device(1, "claude_code")
	refused := func(wantStatus int, wantReason string) {
		t.Helper()
		status, reason := e.post("/v1/messages", d.Key, nativeMessages)
		require.Equal(t, wantStatus, status)
		require.Equal(t, wantReason, reason)
		require.False(t, e.seen.reached)
	}
	admitted := func() {
		t.Helper()
		status, _ := e.post("/v1/messages", d.Key, nativeMessages)
		require.Equal(t, http.StatusTeapot, status)
		require.True(t, e.seen.native)
	}
	admitted()

	// The group cannot be read, or what was read is not a usable group.
	e.groupOK = errors.New("database is down")
	refused(http.StatusServiceUnavailable, "service_unavailable")
	e.groupOK = nil
	e.group.Hydrated = false
	refused(http.StatusServiceUnavailable, "service_unavailable")
	e.group.Hydrated = true
	admitted()

	// A model without a price is not served to anyone.
	e.priced = false
	refused(http.StatusServiceUnavailable, "service_unavailable")
	e.priced = true

	// Nor is one the public catalog cannot state the price of: what is served
	// on this path is charged what the catalog says.
	e.unlisted = service.ErrOneBridgePriceUnlisted
	refused(http.StatusServiceUnavailable, "service_unavailable")
	e.unlisted = nil
	admitted()

	// An account that never paid is held to what its balance covers.
	e.ceiling = 3.0
	admitted()
	e.ceiling = 3.01
	refused(http.StatusPaymentRequired, "insufficient_budget")

	// Once it has paid, the ceiling no longer applies.
	_, err := e.db.Exec(`INSERT INTO ob_payment_channels(method,issuer,merchant_ref,provider_instance_id,enabled) VALUES ('alipay_qr','issuer','merchant',1,true);
 INSERT INTO ob_products(id,amount_fen,paid_units,enabled) VALUES ('p10',1000,1000000000,true);
 INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,amount_fen,paid_units,grant_units,state,expires_at)
 VALUES ('first',1,'first','p10','alipay_qr','issuer','merchant',1,1000,1000000000,0,'credited',now()+interval '1 hour')`)
	require.NoError(t, err)
	admitted()
	// An unpriced model is still refused.
	e.priced = false
	refused(http.StatusServiceUnavailable, "service_unavailable")
	e.priced = true

	// What the gateway would not charge for is refused whatever the balance,
	// and the answer says which part of the request it was.
	for body, message := range map[string]string{
		`{"model":"native-claude","max_tokens":8,"messages":[],"mcp_servers":[]}`:                                             "field mcp_servers is not available",
		`{"model":"native-claude","max_tokens":8,"messages":[],"context_management":{"edits":[{"type":"compact_20260112"}]}}`: "context edit compact_20260112 is not available",
		`{"model":"native-claude","max_tokens":8,"messages":[],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`: "tool type web_search_20250305 is not available",
	} {
		before := len(e.asked)
		status, reason := e.post("/v1/messages", d.Key, body)
		require.Equal(t, http.StatusUnprocessableEntity, status, body)
		require.Equal(t, "unsupported_feature", reason, body)
		require.JSONEq(t, `{"type":"error","error":{"type":"invalid_request_error","reason":"unsupported_feature","message":"`+message+`"}}`, e.reply, body)
		require.False(t, e.seen.reached, body)
		require.Len(t, e.asked, before, body)
	}
	// What the prepaid path turns away and costs only tokens is served.
	for _, body := range []string{
		`{"model":"native-claude","max_tokens":8,"messages":[],"context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"all"}]}}`,
		`{"model":"native-claude","max_tokens":8,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]}]}`,
		`{"model":"native-claude","max_tokens":8,"messages":[],"tools":[{"type":"tool_search_tool_bm25_20251119","name":"tool_search_tool_bm25"}],"some_future_field":1}`,
	} {
		status, _ := e.post("/v1/messages", d.Key, body)
		require.Equal(t, http.StatusTeapot, status, body)
		require.JSONEq(t, body, e.seen.body, body)
	}
	admitted()

	// Below the minimum, paying or not.
	_, err = e.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES (1,'usage:1:most','usage',-200000001)`)
	require.NoError(t, err)
	before := e.groups
	refused(http.StatusPaymentRequired, "insufficient_budget")
	require.Equal(t, before, e.groups, "refused before anything else is looked up")
}

// Counting the tokens of a request is admitted like the request, costs
// nothing, and is handed on as it came.
func TestManagedGatewayNativeCountTokens(t *testing.T) {
	e := newNativeEntry(t)
	claude, codex, outsider := e.device(1, "claude_code"), e.device(1, "codex_cli"), e.device(2, "claude_code")
	const path = "/v1/messages/count_tokens"
	// A request this large and with this tool would be cut down or refused
	// if it were to be answered.
	body := `{"model":"native-claude","max_tokens":128000,"tools":[{"type":"web_search_20250305","name":"web_search"}],"messages":[{"role":"user","content":"hi"}]}`

	// No worst case is estimated, so neither the price of the model nor what
	// the balance covers is asked about.
	e.priced, e.ceiling = false, 1e9
	status, _ := e.post(path, claude.Key, body)
	require.Equal(t, http.StatusTeapot, status)
	require.True(t, e.seen.native)
	require.Equal(t, body, e.seen.body)
	require.Empty(t, e.asked)
	require.EqualValues(t, 901, *e.seen.key.GroupID)
	require.Equal(t, middleware.AuthSubject{UserID: 1, Concurrency: 2}, e.seen.subject)
	var keyID int64
	require.NoError(t, e.db.QueryRow(`SELECT api_key_id FROM ob_device_bindings WHERE id=$1`, claude.ID).Scan(&keyID))
	require.Equal(t, keyID, e.seen.key.ID)

	// Claude Code adds the beta query to this path as it does to messages.
	*e.seen = nativeHandOff{}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path+"?beta=true", strings.NewReader(body))
	req.Header.Set("x-api-key", claude.Key)
	e.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusTeapot, w.Code)
	require.True(t, e.seen.native)

	// Only the native gateway counts. A request it does not take is refused,
	// in the shape Claude Code reads.
	refused := func(credential, body string, status int, reason string) {
		t.Helper()
		got, why := e.post(path, credential, body)
		require.Equal(t, status, got, body)
		require.Equal(t, reason, why, body)
		require.False(t, e.seen.reached, body)
		require.Equal(t, "error", gjson.Get(e.reply, "type").String(), e.reply)
		require.False(t, gjson.Get(e.reply, "error.code").Exists(), e.reply)
	}
	refused(outsider.Key, body, http.StatusUnprocessableEntity, "unsupported_budget_profile")
	refused(codex.Key, body, http.StatusUnprocessableEntity, "unsupported_budget_profile")
	refused(claude.Key, `{"model":"prepaid-only","messages":[]}`, http.StatusUnprocessableEntity, "unsupported_budget_profile")
	refused(claude.Key, `{"model":"native-claude","model":"other","messages":[]}`, http.StatusUnprocessableEntity, "ambiguous_request")
	native := e.h.native
	e.h.native = nil
	refused(claude.Key, body, http.StatusUnprocessableEntity, "unsupported_budget_profile")
	e.h.native = native
	refused("ob_device_"+strings.Repeat("0", 64), body, http.StatusForbidden, "invalid_device_key")

	// Another key is left for key authentication, as on the other paths.
	status, _ = e.post(path, "sk-not-a-device-key", body)
	require.Equal(t, http.StatusTeapot, status)
	require.False(t, e.seen.native)

	// Below the minimum nothing is served, counting included.
	_, err := e.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES (1,'usage:1:most','usage',-200000001)`)
	require.NoError(t, err)
	refused(claude.Key, body, http.StatusPaymentRequired, "insufficient_budget")
	require.Empty(t, e.asked)
}

// Codex asks the supplier to compact a conversation on a path of its own. It
// is a request like any other on the native gateway.
func TestManagedGatewayNativeCompact(t *testing.T) {
	e := newNativeEntry(t)
	e.group.Platform = service.PlatformOpenAI
	e.ceiling = 2.5
	codex, outsider := e.device(1, "codex_cli"), e.device(2, "codex_cli")
	body := `{"model":"native-gpt","instructions":"be brief","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"client_metadata":{"session_id":"s1"}}`
	for _, path := range []string{"/v1/responses/compact", "/responses/compact", "/backend-api/codex/responses/compact"} {
		e.asked = nil
		status, _ := e.post(path, codex.Key, body)
		require.Equal(t, http.StatusTeapot, status, path)
		require.True(t, e.seen.native, path)
		require.EqualValues(t, 902, *e.seen.key.GroupID, path)
		require.JSONEq(t, `{"model":"native-gpt","instructions":"be brief","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"store":false}`, e.seen.body, path)
		// Its worst case is estimated and held against the balance like any other.
		require.Len(t, e.asked, 1, path)
		require.Equal(t, "native-gpt", e.asked[0].Model, path)
	}

	refused := func(path, credential, body string, status int, reason, message string) {
		t.Helper()
		got, why := e.post(path, credential, body)
		require.Equal(t, status, got, body)
		require.Equal(t, reason, why, body)
		require.False(t, e.seen.reached, body)
		require.Equal(t, reason, gjson.Get(e.reply, "error.code").String(), e.reply)
		require.Equal(t, message, gjson.Get(e.reply, "error.message").String(), e.reply)
		require.False(t, gjson.Get(e.reply, "type").Exists(), e.reply)
	}
	// The gate reads it as it reads a responses request.
	refused("/v1/responses/compact", codex.Key, `{"model":"native-gpt","input":[],"previous_response_id":"resp_1"}`,
		http.StatusUnprocessableEntity, "unsupported_feature", "field previous_response_id is not available")
	refused("/v1/responses/compact", codex.Key, `{"model":"native-gpt","input":[{"type":"additional_tools","role":"developer","tools":[{"type":"web_search"}]}]}`,
		http.StatusUnprocessableEntity, "unsupported_feature", "tool type web_search is not available")
	e.ceiling = 3.01
	refused("/v1/responses/compact", codex.Key, body, http.StatusPaymentRequired, "insufficient_budget", "insufficient budget")
	e.ceiling = 2.5
	// The prepaid path has no price for it.
	refused("/v1/responses/compact", outsider.Key, body, http.StatusUnprocessableEntity, "unsupported_budget_profile", "unsupported budget profile")
	native := e.h.native
	e.h.native = nil
	refused("/v1/responses/compact", codex.Key, body, http.StatusUnprocessableEntity, "unsupported_budget_profile", "unsupported budget profile")
	e.h.native = native
	// Counting the input of a responses request is not served on either path.
	refused("/v1/responses/input_tokens", codex.Key, body, http.StatusUnprocessableEntity, "unsupported_budget_profile", "unsupported budget profile")
}

// What is not handed over keeps its old course: the prepaid path for device
// keys, key authentication for everything else.
func TestManagedGatewayNativeLeavesOthers(t *testing.T) {
	e := newNativeEntry(t)
	enrolled, outsider := e.device(1, "claude_code"), e.device(2, "claude_code")

	// Not enrolled: the prepaid path answers, and it has no route for the model.
	status, reason := e.post("/v1/messages", outsider.Key, nativeMessages)
	require.NotEqual(t, http.StatusTeapot, status)
	require.NotEmpty(t, reason)
	require.False(t, e.seen.reached)
	require.Zero(t, e.groups)
	prepaidStatus, prepaidReason := status, reason

	// Switched off: an enrolled account gets exactly that answer too.
	native := e.h.native
	e.h.native = nil
	status, reason = e.post("/v1/messages", enrolled.Key, nativeMessages)
	require.Equal(t, prepaidStatus, status)
	require.Equal(t, prepaidReason, reason)
	require.False(t, e.seen.reached)
	require.Zero(t, e.groups)
	var keys int
	require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM api_keys`).Scan(&keys))
	require.Zero(t, keys)
	e.h.native = native

	// Not a device key: passed on untouched for key authentication.
	status, _ = e.post("/v1/messages", "sk-not-a-device-key", nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	require.True(t, e.seen.reached)
	require.False(t, e.seen.native)
	require.Nil(t, e.seen.key)
	require.JSONEq(t, nativeMessages, e.seen.body)

	// A bad device key is refused here and never reaches key authentication.
	status, reason = e.post("/v1/messages", "ob_device_"+strings.Repeat("0", 64), nativeMessages)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, "invalid_device_key", reason)
	require.False(t, e.seen.reached)
}

func TestNewNativeBillingFollowsTheSwitch(t *testing.T) {
	require.Nil(t, newNativeBilling(config.OneBridgeConfig{NativeMinimumBalance: 1, NativeConcurrency: 10}, nil, nil))
	on := newNativeBilling(config.OneBridgeConfig{NativeBilling: true, NativeMinimumBalance: 1.5, NativeConcurrency: 7, NativeUnpaidConcurrency: 3, NativeUnpaidOutputTokens: 12000,
		NativeGate: config.DefaultNativeGate()}, nil, nil)
	require.NotNil(t, on)
	require.NotNil(t, on.gate)
	require.EqualValues(t, 150_000_000, on.minimum)
	require.Equal(t, 7, on.concurrency)
	require.Equal(t, 3, on.unpaidConcurrency)
	require.EqualValues(t, 12000, on.unpaidOutput)
	// A nil receiver is the switched-off state.
	var off *nativeBilling
	handed, after, err := off.admit(nil, nil, clientbridge.DeviceIdentity{}, "messages", nil, false)
	require.False(t, handed)
	require.Nil(t, after)
	require.NoError(t, err)
}

// The gate is built from the lists of the configuration, so an operator opens
// a feature or keeps a new one out without a release.
func TestManagedGatewayNativeGateFollowsTheConfiguration(t *testing.T) {
	e := newNativeEntry(t)
	d := e.device(1, "claude_code")
	const searching = `{"model":"native-claude","max_tokens":2048,"tools":[{"type":"web_search_20260318","name":"web_search"}],"messages":[{"role":"user","content":"hi"}]}`
	const falling = `{"model":"native-claude","max_tokens":2048,"fallbacks":"default","messages":[{"role":"user","content":"hi"}]}`
	status, reason := e.post("/v1/messages", d.Key, searching)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "unsupported_feature", reason)
	require.Contains(t, e.reply, "tool type web_search_20260318 is not available")
	status, reason = e.post("/v1/messages", d.Key, falling)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "unsupported_feature", reason)
	require.Contains(t, e.reply, "field fallbacks is not available")
	const budgeted = `{"model":"native-claude","max_tokens":2048,"output_config":{"task_budget":{"type":"tokens","total":64000}},"messages":[{"role":"user","content":"hi"}]}`
	status, _ = e.post("/v1/messages", d.Key, budgeted)
	require.Equal(t, http.StatusTeapot, status)

	// One feature the gateway has learned to charge for is opened, one that
	// clients have begun to send is opened, and a new one is kept out.
	lists := config.DefaultNativeGate()
	lists.Messages.Tools = append(append([]string(nil), lists.Messages.Tools...), "web_search")
	var refuse []string
	for _, entry := range lists.Messages.Refuse {
		if entry != "fallbacks" {
			refuse = append(refuse, entry)
		}
	}
	lists.Messages.Refuse = append(refuse, "output_config.task_budget")
	e.h.native.gate = newNativeBilling(config.OneBridgeConfig{NativeBilling: true, NativeGate: lists}, nil, nil).gate
	status, _ = e.post("/v1/messages", d.Key, searching)
	require.Equal(t, http.StatusTeapot, status)
	require.Equal(t, searching, e.seen.body)
	status, _ = e.post("/v1/messages", d.Key, falling)
	require.Equal(t, http.StatusTeapot, status)
	require.Equal(t, falling, e.seen.body)
	status, reason = e.post("/v1/messages", d.Key, budgeted)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "unsupported_feature", reason)
	require.Contains(t, e.reply, "field output_config.task_budget is not available")
	require.False(t, e.seen.reached)
}

type ungatedRow struct {
	user            int64
	protocol, model string
	refused         sql.NullString
	status          int
	reported        string
}

func (e *nativeEntry) ungated() []ungatedRow {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT user_id,protocol,model,refused,status,reported FROM ob_native_ungated_requests ORDER BY id`)
	require.NoError(e.t, err)
	defer func() { _ = rows.Close() }()
	var out []ungatedRow
	for rows.Next() {
		var r ungatedRow
		require.NoError(e.t, rows.Scan(&r.user, &r.protocol, &r.model, &r.refused, &r.status, &r.reported))
		out = append(out, r)
	}
	require.NoError(e.t, rows.Err())
	return out
}

// An ungated account is served what the gate refuses to others. Its answer
// reaches the client as the gateway wrote it, and what the answer said of the
// usage is kept, with what the gate had against the request.
func TestManagedGatewayNativeUngated(t *testing.T) {
	e := newNativeEntry(t)
	_, err := e.db.Exec(`UPDATE ob_native_accounts SET ungated=true WHERE user_id=1; INSERT INTO ob_native_accounts(user_id) VALUES (2)`)
	require.NoError(t, err)
	claude, codex, gated := e.device(1, "claude_code"), e.device(1, "codex_cli"), e.device(2, "claude_code")

	const searching = `{"model":"native-claude","max_tokens":2048,"stream":true,"tools":[{"type":"web_search_20260318","name":"web_search"}],"messages":[{"role":"user","content":"hi"}]}`
	const atStart = `{"input_tokens":1200,"output_tokens":1}`
	const atEnd = `{"output_tokens":300,"server_tool_use":{"web_search_requests":2},"iterations":[{"type":"message","input_tokens":1200,"output_tokens":300}]}`
	stream := []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":" + atStart + "}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"server_tool_use\",\"name\":\"web_search\"}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"web_search_tool_result\"}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":" + atEnd + "}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}
	e.answer = func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		for _, event := range stream {
			_, _ = c.Writer.WriteString(event)
			c.Writer.Flush()
		}
	}
	status, _ := e.post("/v1/messages", claude.Key, searching)
	require.Equal(t, http.StatusOK, status)
	require.True(t, e.seen.native)
	require.Equal(t, searching, e.seen.body)
	require.Equal(t, strings.Join(stream, ""), e.reply)
	rows := e.ungated()
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, rows[0].user)
	require.Equal(t, "messages", rows[0].protocol)
	require.Equal(t, "native-claude", rows[0].model)
	require.Equal(t, "tool type web_search_20260318 is not available", rows[0].refused.String)
	require.Equal(t, http.StatusOK, rows[0].status)
	require.JSONEq(t, `{"stream":true,"usage":`+atEnd+`,"usage_at_start":`+atStart+`,"parts":{"server_tool_use":1,"web_search_tool_result":1,"text":1}}`, rows[0].reported)

	// A request the gate has nothing against leaves a row too, so that what
	// was asked for can be set against everything the account ran.
	const answer = `{"id":"resp_1","object":"response","service_tier":"default","output":[{"type":"web_search_call"},{"type":"message"}],"usage":{"input_tokens":7,"output_tokens":9,"total_tokens":16}}`
	e.group.Platform = service.PlatformOpenAI
	e.answer = func(c *gin.Context) { c.Data(http.StatusOK, "application/json", []byte(answer)) }
	status, _ = e.post("/v1/responses", codex.Key, `{"model":"native-gpt","input":"hi"}`)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, answer, e.reply)
	status, _ = e.post("/v1/responses", codex.Key, `{"model":"native-gpt","input":"hi","tools":[{"type":"web_search"}],"previous_response_id":"resp_0","store":true}`)
	require.Equal(t, http.StatusOK, status)
	require.JSONEq(t, `{"model":"native-gpt","input":"hi","tools":[{"type":"web_search"}],"previous_response_id":"resp_0","store":false}`, e.seen.body)
	rows = e.ungated()
	require.Len(t, rows, 3)
	require.Equal(t, "responses", rows[1].protocol)
	require.False(t, rows[1].refused.Valid)
	require.JSONEq(t, `{"stream":false,"usage":{"input_tokens":7,"output_tokens":9,"total_tokens":16},"parts":{"web_search_call":1,"message":1},"service_tier":"default"}`, rows[1].reported)
	require.Equal(t, "field previous_response_id is not available", rows[2].refused.String)

	// What the supplier refuses is kept with its status and its reason.
	e.answer = func(c *gin.Context) {
		c.Data(http.StatusBadRequest, "application/json", []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"web search is not offered on this route"}}`))
	}
	e.group.Platform = service.PlatformAnthropic
	status, _ = e.post("/v1/messages", claude.Key, searching)
	require.Equal(t, http.StatusBadRequest, status)
	rows = e.ungated()
	require.Len(t, rows, 4)
	require.Equal(t, http.StatusBadRequest, rows[3].status)
	require.JSONEq(t, `{"stream":false,"error":"web search is not offered on this route"}`, rows[3].reported)

	// Nothing is kept for a count of tokens, for a request refused at the
	// entry, or for an account without the mark.
	e.answer = func(c *gin.Context) { c.Data(http.StatusOK, "application/json", []byte(`{"input_tokens":12}`)) }
	status, _ = e.post("/v1/messages/count_tokens", claude.Key, searching)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, `{"input_tokens":12}`, e.reply)
	status, reason := e.post("/v1/messages", claude.Key, `{"model":"native-claude","max_tokens":8,"Stream":true,"messages":[]}`)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "ambiguous_request", reason)
	e.ceiling = 3.01
	status, reason = e.post("/v1/messages", claude.Key, searching)
	require.Equal(t, http.StatusPaymentRequired, status)
	require.Equal(t, "insufficient_budget", reason)
	e.ceiling = 0
	status, reason = e.post("/v1/messages", gated.Key, searching)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "unsupported_feature", reason)
	require.False(t, e.seen.reached)
	e.answer = nil
	status, _ = e.post("/v1/messages", gated.Key, nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	require.Len(t, e.ungated(), 4)
}

// The public catalog lists what an account pays. A model on the native path is
// charged by the billing engine, so the catalog shows the engine's prices for
// it in place of the ones set by hand when it was published.
func TestManagedGatewayNativeCatalogPrices(t *testing.T) {
	e := newNativeEntry(t)
	onebridgefixture.PublishFixture(t, e.db, "fixture")
	e.router.GET("/api/v1/public/models", e.h.PublicModels)
	e.router.GET("/api/public/pricing", e.h.Catalog)
	read := func(path string) (gjson.Result, string) {
		t.Helper()
		w := httptest.NewRecorder()
		e.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return gjson.Get(w.Body.String(), `data.items.#(model_id=="fixture")`), w.Header().Get("ETag")
	}
	limit := 100000
	price := func(v float64) *float64 { v /= 1e6; return &v }
	var asked []string
	e.h.native.prices = func(_ context.Context, group *service.Group, model string) (*service.ContextPricingSchedule, float64, error) {
		asked = append(asked, model)
		require.EqualValues(t, 901, group.ID)
		return &service.ContextPricingSchedule{
			Tiers: []service.ContextPricingTier{
				{MaxTokens: &limit, Input: price(0.1), Output: price(0.5), CacheWrite: price(0.125), CacheWrite1h: price(0.2), CacheRead: price(0.01)},
				{MinTokens: limit, Input: price(0.5), Output: price(2.5), CacheWrite: price(0.625), CacheWrite1h: price(1), CacheRead: price(0.05)},
			},
			TimePricing: &service.TimePricingSchedule{Timezone: "Asia/Shanghai", WeekdaysOnly: true,
				Periods: []service.TimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 2}}},
		}, 3.3, nil
	}

	// Published for the prepaid path only: the engine is not asked.
	item, handTag := read("/api/v1/public/models")
	require.Equal(t, "0.01", item.Get("input_price_cny").String())
	require.Equal(t, "0.02", item.Get("output_price_cny").String())
	require.False(t, item.Get("cache_write_price_cny_by_ttl").Exists())
	require.False(t, item.Get("price_bands").Exists())
	require.False(t, item.Get("time_prices").Exists())
	require.Empty(t, asked)

	_, err := e.db.Exec(`INSERT INTO ob_native_routes(model_id,group_id) VALUES ('fixture',901)`)
	require.NoError(t, err)
	for _, path := range []string{"/api/v1/public/models", "/api/public/pricing"} {
		item, tag := read(path)
		require.Equal(t, "0.33", item.Get("input_price_cny").String(), path)
		require.Equal(t, "0.033", item.Get("cache_read_price_cny").String(), path)
		require.Equal(t, "1.65", item.Get("output_price_cny").String(), path)
		require.Equal(t, "0.4125", item.Get("cache_write_price_cny").String(), path)
		require.JSONEq(t, `{"5m":"0.4125","1h":"0.66"}`, item.Get("cache_write_price_cny_by_ttl").Raw, path)
		require.JSONEq(t, `[
          {"max_context_tokens_inclusive":100000,"input_price_cny":"0.33","cache_read_price_cny":"0.033","output_price_cny":"1.65","cache_write_price_cny_by_ttl":{"5m":"0.4125","1h":"0.66"}},
          {"max_context_tokens_inclusive":null,"input_price_cny":"1.65","cache_read_price_cny":"0.165","output_price_cny":"8.25","cache_write_price_cny_by_ttl":{"5m":"2.0625","1h":"3.30"}}]`,
			item.Get("price_bands").Raw, path)
		require.JSONEq(t, `{"timezone":"Asia/Shanghai","weekdays_only":true,"periods":[{"start":"09:00","end":"12:00","price_factor":"2"}]}`, item.Get("time_prices").Raw, path)
		// What the catalog says of the model itself is untouched.
		require.Equal(t, "fixture", item.Get("display_name").String(), path)
		require.NotEmpty(t, item.Get("tools").Array(), path)
		if path == "/api/v1/public/models" {
			// A client that polls with If-None-Match sees the change of price.
			require.NotEqual(t, handTag, tag)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("If-None-Match", tag)
			e.router.ServeHTTP(w, req)
			require.Equal(t, http.StatusNotModified, w.Code)
		}
	}
	require.Equal(t, []string{"fixture", "fixture", "fixture"}, asked)

	// A Responses model lists the lifetimes of its own protocol.
	e.group.Platform = service.PlatformOpenAI
	item, _ = read("/api/v1/public/models")
	require.Equal(t, "0.4125", item.Get("cache_write_price_cny").String())
	require.JSONEq(t, `{"30m":"0.4125"}`, item.Get("cache_write_price_cny_by_ttl").Raw)
	e.group.Platform = service.PlatformAnthropic

	// A model the engine cannot price keeps the prices set by hand, and so
	// does one whose retail group is gone.
	e.h.native.prices = func(context.Context, *service.Group, string) (*service.ContextPricingSchedule, float64, error) {
		return nil, 0, service.ErrModelPricingUnavailable
	}
	item, _ = read("/api/v1/public/models")
	require.Equal(t, "0.01", item.Get("input_price_cny").String())
	require.False(t, item.Get("price_bands").Exists())
	e.groupOK = service.ErrGroupNotFound
	item, _ = read("/api/v1/public/models")
	require.Equal(t, "0.01", item.Get("input_price_cny").String())

	// Not reaching the groups is not a price. The read fails, and a client
	// keeps the catalog it has rather than one with other prices.
	e.groupOK = errors.New("database is down")
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/public/models", nil))
	require.GreaterOrEqual(t, w.Code, http.StatusInternalServerError, w.Body.String())
	e.groupOK = nil

	// With the switch off every model is on the prepaid path again.
	e.h.native = nil
	item, tag := read("/api/v1/public/models")
	require.Equal(t, "0.01", item.Get("input_price_cny").String())
	require.Equal(t, handTag, tag)
}
