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
	// plain, when set, is the ceiling of a request that names no price level.
	plain  float64
	priced bool
	// unlisted, when set, is why the public catalog cannot state a price.
	unlisted error
	asked    []service.InflightEstimateRequest
	groups   int
	reply    string // the body of the last answer
	// requestID is the ID the last answer names for its request.
	requestID string
	// answer, when set, writes the answer of the handler after the entry.
	answer func(*gin.Context)
}

// strictNativeGate keeps out everything the token totals do not cover. The
// entry of these tests runs with it, so that they see the gate refuse.
func strictNativeGate() *clientbridge.Gate {
	lists := config.StrictNativeGate()
	return clientbridge.NewGate(clientbridge.GateRules(lists.Messages), clientbridge.GateRules(lists.Responses), clientbridge.GateRules(lists.Chat))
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
		gate:              strictNativeGate(),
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
			if req.ServiceTier == "" && e.plain != 0 {
				return e.plain, e.priced
			}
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
		"/v1/responses/input_tokens", "/responses/compact", "/backend-api/codex/responses/compact", "/v1/chat/completions"} {
		// The routes name the request before the entry sees it.
		e.router.POST(path, middleware.ClientRequestID(), e.h.ManagedGateway, next)
	}
	return e
}

// publish adds a published model to the catalog, offered to tools. Nothing
// serves it until the native path lists it.
func (e *nativeEntry) publish(model, tools string) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version)
 VALUES ($1,'messages / responses',$2::text[],0.01,0,0.02,true,1)`, model, tools)
	require.NoError(e.t, err)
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
	e.reply, e.requestID = w.Body.String(), w.Header().Get("X-Client-Request-ID")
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

// WorkBuddy speaks chat completions. A request for a model that is listed for
// the native path is handed to the native gateway as it came, on the retail
// group of the model. One for a model that is not listed is refused.
func TestManagedGatewayNativeChatCompletions(t *testing.T) {
	e := newNativeEntry(t)
	e.group.Platform = service.PlatformOpenAI
	_, err := e.db.Exec(`INSERT INTO groups(id,platform) VALUES (903,'openai');
 INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version) VALUES
 ('native-chat','chat/completions','{workbuddy}',1,0,2,true,1),('unrouted-chat','chat/completions','{workbuddy}',1,0,2,true,1);
 UPDATE public_pricing_catalog SET tools='{codex_cli,workbuddy}' WHERE model_id='native-gpt';
 INSERT INTO ob_native_routes(model_id,group_id) VALUES ('native-chat',903)`)
	require.NoError(t, err)
	buddy, codex := e.device(1, "workbuddy"), e.device(1, "codex_cli")
	console, _, err := e.store.IssueAPIKey(context.Background(), 2, uuid.NewString(), "fixture")
	require.NoError(t, err)
	chat := func(model, rest string) string {
		return `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]` + rest + `}`
	}

	// Either field can name the output limit. The estimate takes the larger.
	body := chat("native-chat", `,"stream":true,"max_completion_tokens":512,"max_tokens":256`)
	status, _ := e.post("/v1/chat/completions", buddy.Key, body)
	require.Equal(t, http.StatusTeapot, status, e.reply)
	require.True(t, e.seen.native)
	require.EqualValues(t, 903, *e.seen.key.GroupID)
	require.Equal(t, "OneBridge workbuddy", e.seen.key.Name)
	require.EqualValues(t, 1, e.seen.key.UserID)
	require.Equal(t, 2, e.seen.key.User.Concurrency, "an account that has never paid")
	require.Equal(t, body, e.seen.body)
	require.Len(t, e.asked, 1)
	require.Equal(t, "native-chat", e.asked[0].Model)
	require.Equal(t, 512, e.asked[0].MaxTokens)
	require.Equal(t, len(body), e.asked[0].BodyBytes)

	// A request that names no limit is estimated at the most the model may
	// produce, at the price level it asks for. A completion is not stored.
	status, _ = e.post("/v1/chat/completions", buddy.Key, chat("native-chat", `,"service_tier":"default","store":true`))
	require.Equal(t, http.StatusTeapot, status, e.reply)
	require.JSONEq(t, chat("native-chat", `,"service_tier":"default","store":false`), e.seen.body)
	require.Zero(t, e.asked[1].MaxTokens)
	require.Equal(t, "default", e.asked[1].ServiceTier)

	// A model offered to Codex as well is served from the same group, and a
	// console key is WorkBuddy on this endpoint.
	status, _ = e.post("/v1/chat/completions", buddy.Key, chat("native-gpt", ``))
	require.Equal(t, http.StatusTeapot, status, e.reply)
	require.EqualValues(t, 902, *e.seen.key.GroupID)
	status, _ = e.post("/v1/chat/completions", console.Key, chat("native-chat", ``))
	require.Equal(t, http.StatusTeapot, status, e.reply)
	require.True(t, e.seen.native)
	require.EqualValues(t, 2, e.seen.key.UserID)
	require.Equal(t, "OneBridge workbuddy", e.seen.key.Name)

	// The gate applies the lists of the chat protocol, and an account that
	// has never paid starts only what its balance covers.
	status, reason := e.post("/v1/chat/completions", buddy.Key, chat("native-chat", `,"web_search_options":{}`))
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "unsupported_feature", reason)
	require.False(t, e.seen.reached)
	e.ceiling = 3.01
	status, reason = e.post("/v1/chat/completions", buddy.Key, body)
	require.Equal(t, http.StatusPaymentRequired, status)
	require.Equal(t, "insufficient_budget", reason)
	require.False(t, e.seen.reached)
	e.ceiling = 0
	// A model the gateway cannot price is not served.
	e.priced = false
	status, reason = e.post("/v1/chat/completions", buddy.Key, body)
	require.Equal(t, http.StatusServiceUnavailable, status)
	require.Equal(t, "service_unavailable", reason)
	require.False(t, e.seen.reached)
	e.priced = true

	// Each tool speaks its own protocol.
	status, reason = e.post("/v1/chat/completions", codex.Key, chat("native-gpt", ``))
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, "wrong_device_tool", reason)
	status, reason = e.post("/v1/responses", buddy.Key, `{"model":"native-gpt","input":"hi"}`)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, "wrong_device_tool", reason)

	// A model that is not listed for the path is refused, and nothing is
	// estimated for it.
	estimated := len(e.asked)
	status, _ = e.post("/v1/chat/completions", buddy.Key, chat("unrouted-chat", ``))
	require.Equal(t, http.StatusServiceUnavailable, status, e.reply)
	require.False(t, e.seen.reached)
	require.Len(t, e.asked, estimated)
	require.Equal(t, 6, estimated)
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
	// The answer says what the request may cost, what the balance is, and
	// what would let the request start.
	require.JSONEq(t, `{"type":"error","error":{"type":"billing_error","reason":"insufficient_budget","message":"余额不足，无法开始这笔请求：按最高花费估算约 ¥3.01，当前余额 ¥3.00。尚未充值的账号，余额须够付单笔请求的最高花费；充值到账后不再有此限制。也可以换用单价更低的模型，或缩短上下文后重试。"}}`, e.reply)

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
	// What costs only tokens is served.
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
	require.JSONEq(t, `{"type":"error","error":{"type":"billing_error","reason":"insufficient_budget","message":"余额不足：当前余额 ¥0.99，低于开始请求所需的最低余额 ¥1.00，请充值后重试。"}}`, e.reply)
	// A debt on the paid balance counts against the grant, and is named as one.
	_, err = e.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta) VALUES (1,'usage:1:more','usage',-135000000)`)
	require.NoError(t, err)
	refused(http.StatusPaymentRequired, "insufficient_budget")
	require.Equal(t, "余额不足：当前欠费 ¥0.36，开始请求需要余额不低于 ¥1.00，请充值后重试。", gjson.Get(e.reply, "error.message").String())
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

	// No worst case is estimated, so what the balance covers is not asked
	// about.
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

	// Only the native gateway counts, and for every account. A request it
	// does not take is refused, in the shape Claude Code reads.
	status, _ = e.post(path, outsider.Key, body)
	require.Equal(t, http.StatusTeapot, status)
	require.True(t, e.seen.native)
	require.EqualValues(t, 2, e.seen.key.UserID)
	refused := func(credential, body string, status int, reason string) {
		t.Helper()
		got, why := e.post(path, credential, body)
		require.Equal(t, status, got, body)
		require.Equal(t, reason, why, body)
		require.False(t, e.seen.reached, body)
		require.Equal(t, "error", gjson.Get(e.reply, "type").String(), e.reply)
		require.False(t, gjson.Get(e.reply, "error.code").Exists(), e.reply)
	}
	refused(codex.Key, body, http.StatusForbidden, "wrong_device_tool")
	refused(claude.Key, `{"model":"unlisted","messages":[]}`, http.StatusServiceUnavailable, "service_unavailable")
	// Counting costs nothing, and a model the catalog cannot price is refused
	// all the same: it is offered to nobody.
	priced := e.h.native.prices
	e.h.native.prices = func(context.Context, *service.Group, string) (*service.ContextPricingSchedule, float64, error) {
		return nil, 0, service.ErrModelPricingUnavailable
	}
	refused(claude.Key, body, http.StatusServiceUnavailable, "service_unavailable")
	e.h.native.prices = priced
	refused(claude.Key, `{"model":"native-claude","model":"other","messages":[]}`, http.StatusUnprocessableEntity, "ambiguous_request")
	// A handler built without the path has nowhere to send it.
	native := e.h.native
	e.h.native = nil
	refused(claude.Key, body, http.StatusServiceUnavailable, "service_unavailable")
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
	refused("/v1/responses/compact", codex.Key, body, http.StatusPaymentRequired, "insufficient_budget",
		"余额不足，无法开始这笔请求：按最高花费估算约 ¥3.01，当前余额 ¥3.00。尚未充值的账号，余额须够付单笔请求的最高花费；充值到账后不再有此限制。也可以换用单价更低的模型，或缩短上下文后重试。")
	e.ceiling = 2.5
	// Every account is served it.
	status, _ := e.post("/v1/responses/compact", outsider.Key, body)
	require.Equal(t, http.StatusTeapot, status)
	require.True(t, e.seen.native)
	require.EqualValues(t, 2, e.seen.key.UserID)
	// A handler built without the path has nowhere to send it.
	native := e.h.native
	e.h.native = nil
	refused("/v1/responses/compact", codex.Key, body, http.StatusServiceUnavailable, "service_unavailable", "service unavailable")
	e.h.native = native
	// Counting the input of a responses request is not served.
	refused("/v1/responses/input_tokens", codex.Key, body, http.StatusUnprocessableEntity, "unsupported_budget_profile", "unsupported budget profile")
}

// Every account is served. One that was never entered in ob_native_accounts is
// handed over like any other. A model the native path does not list is
// refused, with no hold and no send.
func TestManagedGatewayNativeServesEveryAccount(t *testing.T) {
	e := newNativeEntry(t)
	e.publish("fixture", "{claude_code,codex_cli}")
	var entered int
	require.NoError(t, e.db.QueryRow(`SELECT count(*) FROM ob_native_accounts WHERE user_id=2`).Scan(&entered))
	require.Zero(t, entered)
	for tool, call := range map[string][2]string{
		"claude_code": {"/v1/messages", nativeMessages},
		"codex_cli":   {"/v1/responses", `{"model":"native-gpt","input":"hi"}`},
	} {
		d := e.device(2, tool)
		status, _ := e.post(call[0], d.Key, call[1])
		require.Equal(t, http.StatusTeapot, status, tool)
		require.True(t, e.seen.reached, tool)
		require.True(t, e.seen.native, tool)
		require.EqualValues(t, 2, e.seen.key.UserID, tool)

		// Published for this very tool, and not listed for the native path.
		*e.seen = nativeHandOff{}
		status, reason := e.post(call[0], d.Key, strings.Replace(call[1], `"model":"native-`+map[string]string{"claude_code": "claude", "codex_cli": "gpt"}[tool]+`"`, `"model":"fixture"`, 1))
		require.Equal(t, http.StatusServiceUnavailable, status, tool)
		require.Equal(t, "service_unavailable", reason, tool)
		require.False(t, e.seen.reached, tool)
	}
	var held int64
	require.NoError(t, e.db.QueryRow(`SELECT coalesce(sum(held_paid+held_grant),0)+(SELECT count(*) FROM ob_reservations) FROM ob_wallets`).Scan(&held))
	require.Zero(t, held)
}

// What is not a device key keeps its old course: key authentication.
func TestManagedGatewayNativeLeavesOthers(t *testing.T) {
	e := newNativeEntry(t)

	// Not a device key: passed on untouched for key authentication.
	status, _ := e.post("/v1/messages", "sk-not-a-device-key", nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	require.True(t, e.seen.reached)
	require.False(t, e.seen.native)
	require.Nil(t, e.seen.key)
	require.JSONEq(t, nativeMessages, e.seen.body)

	// A bad device key is refused here and never reaches key authentication.
	status, reason := e.post("/v1/messages", "ob_device_"+strings.Repeat("0", 64), nativeMessages)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, "invalid_device_key", reason)
	require.False(t, e.seen.reached)
}

// The path has no switch: it is built whenever the handler is, from the limits
// of the configuration.
func TestNewNativeBillingReadsTheConfiguration(t *testing.T) {
	on := newNativeBilling(config.OneBridgeConfig{NativeMinimumBalance: 1.5, NativeConcurrency: 7, NativeUnpaidConcurrency: 3, NativeUnpaidOutputTokens: 12000,
		NativeGate: config.DefaultNativeGate()}, nil, nil)
	require.NotNil(t, on)
	require.NotNil(t, on.gate)
	require.EqualValues(t, 150_000_000, on.minimum)
	require.Equal(t, 7, on.concurrency)
	require.Equal(t, 3, on.unpaidConcurrency)
	require.EqualValues(t, 12000, on.unpaidOutput)
	// A handler put together without the path has nowhere to send a request,
	// and says so.
	var off *nativeBilling
	after, err := off.admit(nil, nil, clientbridge.DeviceIdentity{}, "messages", nil, false)
	require.Nil(t, after)
	var f *clientbridge.Fault
	require.ErrorAs(t, err, &f)
	require.Equal(t, http.StatusServiceUnavailable, f.Status)
	require.Equal(t, "route_unavailable", f.Reason)
}

// The gate is built from the lists of the configuration. Those an installation
// starts with let a client have what it asks for, and an operator keeps one
// feature out again without a release.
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

	// With the lists an installation starts with, both are handed to the
	// native gateway as the client wrote them.
	e.h.native.gate = newNativeBilling(config.OneBridgeConfig{NativeGate: config.DefaultNativeGate()}, nil, nil).gate
	for _, body := range []string{searching, falling, budgeted} {
		status, _ = e.post("/v1/messages", d.Key, body)
		require.Equal(t, http.StatusTeapot, status)
		require.Equal(t, body, e.seen.body)
	}
	// What this path keeps no state for is refused all the same.
	status, reason = e.post("/v1/messages", d.Key, `{"model":"native-claude","max_tokens":2048,"thread":{"type":"create"},"messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "unsupported_feature", reason)
	require.Contains(t, e.reply, "field thread is not available")

	// An operator keeps one tool type and one new field out again, and the
	// rest stays open.
	lists := config.DefaultNativeGate()
	lists.Messages.RefuseTools = []string{"web_search"}
	lists.Messages.Refuse = append(append([]string(nil), lists.Messages.Refuse...), "output_config.task_budget")
	e.h.native.gate = newNativeBilling(config.OneBridgeConfig{NativeGate: lists}, nil, nil).gate
	status, reason = e.post("/v1/messages", d.Key, searching)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "unsupported_feature", reason)
	require.Contains(t, e.reply, "tool type web_search_20260318 is not available")
	require.False(t, e.seen.reached)
	status, reason = e.post("/v1/messages", d.Key, budgeted)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "unsupported_feature", reason)
	require.Contains(t, e.reply, "field output_config.task_budget is not available")
	require.False(t, e.seen.reached)
	status, _ = e.post("/v1/messages", d.Key, falling)
	require.Equal(t, http.StatusTeapot, status)
	require.Equal(t, falling, e.seen.body)
}

// A request for a price level above the standard one is estimated at that
// level, so that an account that has never paid cannot start one whose worst
// case its balance does not cover.
func TestManagedGatewayNativeEstimatesThePriceLevel(t *testing.T) {
	e := newNativeEntry(t)
	e.h.native.gate = newNativeBilling(config.OneBridgeConfig{NativeGate: config.DefaultNativeGate()}, nil, nil).gate
	claude, codex := e.device(1, "claude_code"), e.device(1, "codex_cli")
	message := func(rest string) string {
		return `{"model":"native-claude","max_tokens":2048` + rest + `,"messages":[{"role":"user","content":"hi"}]}`
	}
	for _, tc := range []struct{ path, key, body, tier string }{
		{"/v1/messages", claude.Key, message(`,"speed":"fast"`), "fast"},
		{"/v1/messages", claude.Key, message(`,"speed":"fast","service_tier":"standard_only"`), "fast"},
		{"/v1/messages", claude.Key, message(`,"speed":"standard"`), ""},
		{"/v1/messages", claude.Key, message(``), ""},
		{"/v1/responses", codex.Key, `{"model":"native-gpt","input":"hi","service_tier":"priority"}`, "priority"},
		{"/v1/responses", codex.Key, `{"model":"native-gpt","input":"hi","service_tier":"flex"}`, "flex"},
		{"/v1/responses", codex.Key, `{"model":"native-gpt","input":"hi","speed":"fast"}`, ""},
		{"/v1/responses", codex.Key, `{"model":"native-gpt","input":"hi"}`, ""},
	} {
		e.asked = nil
		status, _ := e.post(tc.path, tc.key, tc.body)
		require.Equal(t, http.StatusTeapot, status, tc.body)
		require.Len(t, e.asked, 1, tc.body)
		require.Equal(t, tc.tier, e.asked[0].ServiceTier, tc.body)
	}
	// The worst case of an account that has never paid is judged at that level.
	e.ceiling = 4
	status, reason := e.post("/v1/messages", claude.Key, message(`,"speed":"fast"`))
	require.Equal(t, http.StatusPaymentRequired, status)
	require.Equal(t, "insufficient_budget", reason)
	require.False(t, e.seen.reached)
	// The level costs this request nothing more, so the answer says nothing
	// of going without it.
	require.NotContains(t, e.reply, "快速模式")

	// Where the request may cost less without the level, the answer says how
	// much, from an estimate of the same request that names none.
	e.plain = 2.004
	for _, tc := range []struct{ path, key, body string }{
		{"/v1/messages", claude.Key, message(`,"speed":"fast"`)},
		{"/v1/responses", codex.Key, `{"model":"native-gpt","input":"hi","service_tier":"priority"}`},
	} {
		e.asked = nil
		status, reason := e.post(tc.path, tc.key, tc.body)
		require.Equal(t, http.StatusPaymentRequired, status, tc.body)
		require.Equal(t, "insufficient_budget", reason, tc.body)
		require.False(t, e.seen.reached, tc.body)
		require.Equal(t, "余额不足，无法开始这笔请求：按最高花费估算约 ¥4.00，当前余额 ¥3.00。尚未充值的账号，余额须够付单笔请求的最高花费；充值到账后不再有此限制。关闭快速模式（优先档）后，这笔请求的最高花费约 ¥2.01。也可以换用单价更低的模型，或缩短上下文后重试。",
			gjson.Get(e.reply, "error.message").String(), tc.body)
		require.Len(t, e.asked, 2, tc.body)
		require.NotEmpty(t, e.asked[0].ServiceTier, tc.body)
		plain := e.asked[0]
		plain.ServiceTier = ""
		require.Equal(t, plain, e.asked[1], tc.body)
	}
	// A request that names no level is estimated once.
	e.plain = 0
	e.asked = nil
	status, _ = e.post("/v1/messages", claude.Key, message(``))
	require.Equal(t, http.StatusPaymentRequired, status)
	require.Len(t, e.asked, 1)
	require.NotContains(t, e.reply, "快速模式")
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
	require.JSONEq(t, `{"stream":true,"usage":`+atEnd+`,"usage_at_start":`+atStart+`,"parts":{"server_tool_use":1,"web_search_tool_result":1,"text":1},"tools":{"web_search":1}}`, rows[0].reported)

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

type extrasRow struct {
	user                                         int64
	request, region                              sql.NullString
	protocol, model, reported                    string
	searches, code, other, sideInput, sideOutput int64
}

func (e *nativeEntry) extras() []extrasRow {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT user_id,request_id,protocol,model,searches,code_runs,other_tools,side_input_tokens,side_output_tokens,inference_geo,reported FROM ob_native_extras ORDER BY id`)
	require.NoError(e.t, err)
	defer func() { _ = rows.Close() }()
	var out []extrasRow
	for rows.Next() {
		var r extrasRow
		require.NoError(e.t, rows.Scan(&r.user, &r.request, &r.protocol, &r.model, &r.searches, &r.code, &r.other, &r.sideInput, &r.sideOutput, &r.region, &r.reported))
		out = append(out, r)
	}
	require.NoError(e.t, rows.Err())
	return out
}

// The wallet is charged from the token totals of a response. What a response
// says it used beside those is kept, whichever account asked, so that it can be
// held against the bill of the supplier. A response that used nothing more
// leaves no row.
func TestManagedGatewayNativeKeepsWhatAResponseUsedBesideItsTokens(t *testing.T) {
	e := newNativeEntry(t)
	e.h.native.gate = newNativeBilling(config.OneBridgeConfig{NativeGate: config.DefaultNativeGate()}, nil, nil).gate
	_, err := e.db.Exec(`INSERT INTO ob_native_accounts(user_id,ungated) VALUES (2,true)`)
	require.NoError(t, err)
	claude, codex, ungated := e.device(1, "claude_code"), e.device(1, "codex_cli"), e.device(2, "claude_code")
	streamed := func(events ...string) {
		e.answer = func(c *gin.Context) {
			c.Header("Content-Type", "text/event-stream")
			c.Status(http.StatusOK)
			for _, event := range events {
				_, _ = c.Writer.WriteString(event)
				c.Writer.Flush()
			}
		}
	}

	// An answer of tokens and nothing else.
	streamed(
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1200,\"output_tokens\":1,\"inference_geo\":\"global\"}}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":300,\"iterations\":[{\"type\":\"message\",\"input_tokens\":1200,\"output_tokens\":300}]}}\n\n")
	status, _ := e.post("/v1/messages", claude.Key, nativeMessages)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, e.extras())

	// Searches by the supplier, a summary made before the answer, and a
	// region asked for.
	const searching = `{"model":"native-claude","max_tokens":2048,"stream":true,"inference_geo":"us","tools":[{"type":"web_search_20260318","name":"web_search"}],"messages":[{"role":"user","content":"hi"}]}`
	const atEnd = `{"output_tokens":300,"server_tool_use":{"web_search_requests":2},"iterations":[{"type":"compaction","input_tokens":900,"output_tokens":90,"cache_read_input_tokens":4000},{"type":"message","input_tokens":1200,"output_tokens":300}]}`
	stream := []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1200,\"output_tokens\":1,\"inference_geo\":\"us\"}}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"server_tool_use\",\"name\":\"web_search\"}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"web_search_tool_result\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"text_delta\",\"text\":\"found\"}}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":" + atEnd + "}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}
	streamed(stream...)
	status, _ = e.post("/v1/messages", claude.Key, searching)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, searching, e.seen.body)
	// The client gets the answer as the gateway wrote it.
	require.Equal(t, strings.Join(stream, ""), e.reply)
	rows := e.extras()
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, rows[0].user)
	// The request is named as the usage record of the gateway names it.
	require.NotEmpty(t, e.requestID)
	require.Equal(t, e.requestID, rows[0].request.String)
	require.Equal(t, "messages", rows[0].protocol)
	require.Equal(t, "native-claude", rows[0].model)
	require.Equal(t, []int64{2, 0, 0, 4900, 90}, []int64{rows[0].searches, rows[0].code, rows[0].other, rows[0].sideInput, rows[0].sideOutput})
	require.Equal(t, "us", rows[0].region.String)
	require.JSONEq(t, atEnd, gjson.Get(rows[0].reported, "usage").Raw)
	require.JSONEq(t, `{"web_search":1}`, gjson.Get(rows[0].reported, "tools").Raw)
	// The account is not ungated, and has no row of the other kind.
	require.Empty(t, e.ungated())

	// Codex with tools the supplier hosts, as a response that is not a stream.
	const answer = `{"id":"resp_1","object":"response","output":[{"type":"web_search_call"},{"type":"code_interpreter_call"},{"type":"image_generation_call"},{"type":"function_call"},{"type":"message"}],"usage":{"input_tokens":7,"output_tokens":9,"total_tokens":16}}`
	e.group.Platform = service.PlatformOpenAI
	e.answer = func(c *gin.Context) { c.Data(http.StatusOK, "application/json", []byte(answer)) }
	status, _ = e.post("/v1/responses", codex.Key, `{"model":"native-gpt","input":"hi","tools":[{"type":"web_search"},{"type":"code_interpreter"},{"type":"image_generation"}]}`)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, answer, e.reply)
	rows = e.extras()
	require.Len(t, rows, 2)
	require.Equal(t, "responses", rows[1].protocol)
	require.Equal(t, "native-gpt", rows[1].model)
	require.Equal(t, []int64{1, 1, 1, 0, 0}, []int64{rows[1].searches, rows[1].code, rows[1].other, rows[1].sideInput, rows[1].sideOutput})
	require.False(t, rows[1].region.Valid)

	// An ungated account has a row for every request, and one of these when
	// the response used something.
	e.group.Platform = service.PlatformAnthropic
	streamed(stream...)
	status, _ = e.post("/v1/messages", ungated.Key, searching)
	require.Equal(t, http.StatusOK, status)
	rows = e.extras()
	require.Len(t, rows, 3)
	require.EqualValues(t, 2, rows[2].user)
	require.EqualValues(t, 2, rows[2].searches)
	kept := e.ungated()
	require.Len(t, kept, 1)
	require.JSONEq(t, kept[0].reported, rows[2].reported)

	// Nothing is kept for an answer that failed, for a count of tokens, or for
	// a request refused at the entry.
	e.answer = func(c *gin.Context) {
		c.Data(http.StatusBadRequest, "application/json", []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"no"}}`))
	}
	status, _ = e.post("/v1/messages", claude.Key, searching)
	require.Equal(t, http.StatusBadRequest, status)
	e.answer = func(c *gin.Context) {
		c.Data(http.StatusOK, "application/json", []byte(`{"input_tokens":12,"server_tool_use":{"web_search_requests":2}}`))
	}
	status, _ = e.post("/v1/messages/count_tokens", claude.Key, searching)
	require.Equal(t, http.StatusOK, status)
	status, reason := e.post("/v1/messages", claude.Key, `{"model":"native-claude","max_tokens":8,"Stream":true,"messages":[]}`)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, "ambiguous_request", reason)
	require.Len(t, e.extras(), 3)
}

// The public catalog lists what an account pays. Every tool is charged by the
// billing engine, so the catalog shows the engine's prices for a model in
// place of the ones recorded when it was published, and offers no tool a
// model the native path does not serve.
func TestManagedGatewayNativeCatalogPrices(t *testing.T) {
	e := newNativeEntry(t)
	e.publish("fixture", "{claude_code,codex_cli,workbuddy}")
	e.router.GET("/api/v1/public/models", e.h.PublicModels)
	e.router.GET("/api/public/pricing", e.h.Catalog)
	e.router.GET("/api/v1/onebridge/prices", e.h.PublicPrices)
	// The routes a client is told of, by tool, for the fixture model.
	routes := func() map[string]gjson.Result {
		t.Helper()
		w := httptest.NewRecorder()
		e.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/onebridge/prices", nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		out := map[string]gjson.Result{}
		for _, r := range gjson.Get(w.Body.String(), `data.routes.#(model=="fixture")#`).Array() {
			out[r.Get("tool").String()] = r
		}
		return out
	}
	read := func(path string) (gjson.Result, string) {
		t.Helper()
		w := httptest.NewRecorder()
		e.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return gjson.Get(w.Body.String(), `data.items.#(model_id=="fixture")`), w.Header().Get("ETag")
	}
	limit := 100000
	price := func(v float64) *float64 { v /= 1e6; return &v }
	// The engine is asked for each model the path lists. Those asked for the
	// fixture model are counted.
	var asked []string
	listed := e.h.native.prices
	e.h.native.prices = func(ctx context.Context, group *service.Group, model string) (*service.ContextPricingSchedule, float64, error) {
		if model != "fixture" {
			return listed(ctx, group, model)
		}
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

	// Published and not listed for the native path: no tool is offered the
	// model, and the engine is not asked. The prices recorded with the model
	// are shown to nobody.
	item, handTag := read("/api/v1/public/models")
	require.False(t, item.Exists())
	require.Empty(t, routes())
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
		require.Len(t, item.Get("tools").Array(), 3, path)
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
	// The routes say where a model can be used. It is charged for every tool
	// at the prices of the catalog, so a route carries none of its own and
	// names the catalog version of its model.
	told := routes()
	require.Len(t, told, 3)
	for tool, protocol := range map[string]string{"claude_code": "messages", "codex_cli": "responses", "workbuddy": "responses"} {
		require.True(t, told[tool].Exists(), tool)
		require.Equal(t, protocol, told[tool].Get("protocol").String(), tool)
		require.Equal(t, "catalog/1", told[tool].Get("tariff_version").String(), tool)
		require.True(t, told[tool].Get("trial_available").Bool(), tool)
		require.False(t, told[tool].Get("active_test_allowed").Bool(), tool)
		require.False(t, told[tool].Get("retail_token_bands").Exists(), tool)
	}

	// A Responses model lists the lifetimes of its own protocol.
	e.group.Platform = service.PlatformOpenAI
	item, _ = read("/api/v1/public/models")
	require.Equal(t, "0.4125", item.Get("cache_write_price_cny").String())
	require.JSONEq(t, `{"30m":"0.4125"}`, item.Get("cache_write_price_cny_by_ttl").Raw)
	e.group.Platform = service.PlatformAnthropic

	// A model that is listed for the path and that the engine cannot price is
	// served to no tool, and neither is one whose retail group cannot be
	// read. Admission turns its requests down, WorkBuddy's included, so the
	// catalog and the routes leave it out.
	priced := e.h.native.prices
	e.h.native.prices = func(context.Context, *service.Group, string) (*service.ContextPricingSchedule, float64, error) {
		return nil, 0, service.ErrModelPricingUnavailable
	}
	unserved := func() {
		t.Helper()
		item, _ := read("/api/v1/public/models")
		require.False(t, item.Exists())
		require.Empty(t, routes())
	}
	unserved()
	e.h.native.prices = priced
	e.groupOK = service.ErrGroupNotFound
	unserved()
	e.groupOK = nil
	// A route to a group that admission turns down is no route, and the model
	// is offered to no tool.
	for _, change := range []string{`status='disabled'`, `subscription_type='subscription'`, `deleted_at=now()`} {
		_, err := e.db.Exec(`UPDATE groups SET ` + change + ` WHERE id=901`)
		require.NoError(t, err)
		unserved()
		_, err = e.db.Exec(`UPDATE groups SET status='active',subscription_type='standard',deleted_at=NULL WHERE id=901`)
		require.NoError(t, err)
	}
	item, _ = read("/api/v1/public/models")
	require.Len(t, item.Get("tools").Array(), 3)

	// Not reaching the groups is not a price. The read fails, and a client
	// keeps the catalog it has rather than one with other prices.
	e.groupOK = errors.New("database is down")
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/public/models", nil))
	require.GreaterOrEqual(t, w.Code, http.StatusInternalServerError, w.Body.String())
	e.groupOK = nil
	for _, path := range []string{"/api/v1/public/models", "/api/v1/onebridge/prices"} {
		e.groupOK = errors.New("database is down")
		w = httptest.NewRecorder()
		e.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.GreaterOrEqual(t, w.Code, http.StatusInternalServerError, path)
		e.groupOK = nil
	}
}

// An account that was granted an exclusive group listed for a model is handed
// to the gateway on that group, and its request is estimated and priced there.
// Every other account is served from the retail group, whose prices the public
// catalog goes on stating.
func TestManagedGatewayNativeExclusiveGroup(t *testing.T) {
	e := newNativeEntry(t)
	e.publish("fixture", "{claude_code,codex_cli}")
	_, err := e.db.Exec(`INSERT INTO groups(id,platform,is_exclusive) VALUES (911,'anthropic',true);
 INSERT INTO ob_native_exclusive_routes(model_id,group_id) VALUES ('native-claude',911),('fixture',911);
 INSERT INTO user_allowed_groups(group_id,user_id) VALUES (911,1)`)
	require.NoError(t, err)
	// The group has a multiplier of its own.
	e.h.native.group = func(_ context.Context, id int64) (*service.Group, error) {
		group := *e.group
		group.ID = id
		if id == 911 {
			group.IsExclusive, group.RateMultiplier = true, 5
		}
		return &group, nil
	}
	var estimated []int64
	e.h.native.ceiling = func(_ context.Context, key *service.APIKey, _ service.InflightEstimateRequest) (float64, bool) {
		estimated = append(estimated, key.Group.ID)
		return 0, true
	}
	mine, theirs := e.device(1, "claude_code"), e.device(2, "claude_code")

	status, _ := e.post("/v1/messages", mine.Key, nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	require.True(t, e.seen.native)
	require.EqualValues(t, 911, *e.seen.key.GroupID)
	require.Same(t, e.seen.key.Group, e.seen.group)
	require.True(t, e.seen.group.IsExclusive)
	require.Equal(t, 5.0, e.seen.group.RateMultiplier)
	status, _ = e.post("/v1/messages", theirs.Key, nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	require.EqualValues(t, 901, *e.seen.key.GroupID)
	require.False(t, e.seen.group.IsExclusive)
	require.Equal(t, []int64{911, 901}, estimated)

	// A model its group cannot price is not served to the account, though the
	// retail group could: the request is the group's or nobody's.
	prices := e.h.native.prices
	e.h.native.prices = func(ctx context.Context, group *service.Group, model string) (*service.ContextPricingSchedule, float64, error) {
		if group.ID == 911 {
			return nil, 0, service.ErrModelPricingUnavailable
		}
		return prices(ctx, group, model)
	}
	status, reason := e.post("/v1/messages", mine.Key, nativeMessages)
	require.Equal(t, http.StatusServiceUnavailable, status)
	require.Equal(t, "service_unavailable", reason)
	require.False(t, e.seen.reached)
	status, _ = e.post("/v1/messages", theirs.Key, nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	e.h.native.prices = prices

	// The public catalog is read without signing in and states what the
	// retail group charges, whoever goes on to be served from another. The
	// routes of an account are its own.
	e.router.GET("/api/v1/public/models", e.h.PublicModels)
	item := func() gjson.Result {
		t.Helper()
		w := httptest.NewRecorder()
		e.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/public/models", nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return gjson.Get(w.Body.String(), `data.items.#(model_id=="fixture")`)
	}
	var reader int64
	e.router.GET("/profile", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: reader})
	}, e.h.Profile)
	tools := func(user int64) []string {
		t.Helper()
		reader = user
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/profile", nil)
		req.Header.Set("OneBridge-Contract", deviceContract)
		e.router.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		out := []string{}
		for _, r := range gjson.Get(w.Body.String(), `data.routes.#(model=="fixture")#`).Array() {
			require.False(t, r.Get("retail_token_bands").Exists())
			out = append(out, r.Get("tool").String())
		}
		return out
	}
	both := []string{"claude_code", "codex_cli"}
	_, err = e.db.Exec(`INSERT INTO ob_native_routes(model_id,group_id) VALUES ('fixture',901)`)
	require.NoError(t, err)
	require.Equal(t, "2.00", item().Get("input_price_cny").String())
	require.ElementsMatch(t, both, tools(1))
	require.ElementsMatch(t, both, tools(2))

	// A model that has no retail group is served to the accounts of its
	// exclusive groups alone. It is not in the public catalog, and only those
	// accounts are told of its routes.
	_, err = e.db.Exec(`DELETE FROM ob_native_routes WHERE model_id='fixture'`)
	require.NoError(t, err)
	require.False(t, item().Exists())
	require.ElementsMatch(t, both, tools(1))
	require.Empty(t, tools(2))
	_, err = e.db.Exec(`DELETE FROM user_allowed_groups WHERE group_id=911 AND user_id=1`)
	require.NoError(t, err)
	require.Empty(t, tools(1))
	status, _ = e.post("/v1/messages", mine.Key, nativeMessages)
	require.Equal(t, http.StatusTeapot, status)
	require.EqualValues(t, 901, *e.seen.key.GroupID)
}
