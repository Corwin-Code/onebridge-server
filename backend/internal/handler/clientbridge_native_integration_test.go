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
	asked   []service.InflightEstimateRequest
	groups  int
	reply   string // the body of the last answer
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
	on := newNativeBilling(config.OneBridgeConfig{NativeBilling: true, NativeMinimumBalance: 1.5, NativeConcurrency: 7, NativeUnpaidConcurrency: 3, NativeUnpaidOutputTokens: 12000}, nil, nil)
	require.NotNil(t, on)
	require.EqualValues(t, 150_000_000, on.minimum)
	require.Equal(t, 7, on.concurrency)
	require.Equal(t, 3, on.unpaidConcurrency)
	require.EqualValues(t, 12000, on.unpaidOutput)
	// A nil receiver is the switched-off state.
	var off *nativeBilling
	handed, err := off.admit(nil, nil, clientbridge.DeviceIdentity{}, "messages", nil, false)
	require.False(t, handed)
	require.NoError(t, err)
}
