//go:build integration

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// The whole server runs here against a real PostgreSQL and Redis, with a local
// stub in place of the suppliers. A device key request goes in at the HTTP
// entry and the test reads what came out in the wallet ledger and usage_logs.
//
// Prices, the group rate and every credential in this file are synthetic.

const (
	nativeInputPrice  = 0.000002 // per token
	nativeOutputPrice = 0.00001
	nativeClaudeRate  = 2.5
	nativeOpenAIRate  = 0.5
	nativeChatRate    = 1.5
	nativeOwnRate     = 4
	nativeClaudeModel = "claude-sonnet-4-5"
	nativeOpenAIModel = "gpt-5.1"
	// Served by a supplier that speaks chat completions and nothing else.
	nativeChatModel = "native-fixture-chat"
	// Published for WorkBuddy and not listed for the native path.
	nativeUnroutedChatModel = "native-fixture-unrouted-chat"
	// Routed in the catalog, but no channel prices it.
	nativeUnpricedModel = "native-fixture-unpriced"
	// Each served by a group that holds two suppliers: one to ask first and
	// one to fall back on.
	nativePairedClaudeModel = "native-fixture-paired-claude"
	nativePairedOpenAIModel = "native-fixture-paired-openai"
	nativePairedChatModel   = "native-fixture-paired-chat"
	nativePairedRate        = 3
	// What a token read from the cache costs on the paired Claude model.
	nativePairedCacheReadPrice = 0.0000002
	// A field the configuration of this server keeps out, beside the defaults.
	nativeBrake = "output_config.fixture_brake"
	walletUnits = 100_000_000 // per CNY
)

// supplierStub answers the supplier APIs with the usage the test sets.
type supplierStub struct {
	mu       sync.Mutex
	input    int
	output   int
	requests []supplierRequest
	// While gate is set, requests wait on it and are counted in waiting.
	gate    chan struct{}
	waiting int
	// While extras is set, an answer says what a supplier says of the tools
	// it ran itself: the searches in the usage and the parts they left.
	extras bool
	// While status is set, the supplier answers every request with it.
	status int
}

type supplierRequest struct {
	Path string
	Auth string
	Beta string // the anthropic-beta header
	Body []byte
}

// searching makes the supplier answer as one that ran two searches of its own.
func (s *supplierStub) searching(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extras = on
}

const (
	supplierSearches   = `{"web_search_requests":2}`
	supplierIterations = `[{"type":"message","input_tokens":3,"output_tokens":4}]`
)

// failing makes the supplier answer every request with the status, as one
// that is down does. Zero puts it back.
func (s *supplierStub) failing(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

func (s *supplierStub) usage(input, output int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.input, s.output = input, output
}

// hold makes the supplier keep every request open until the returned function
// is called.
func (s *supplierStub) hold() (release func()) {
	gate := make(chan struct{})
	s.mu.Lock()
	s.gate, s.waiting = gate, 0
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.gate = nil
		s.mu.Unlock()
		close(gate)
	}
}

func (s *supplierStub) held() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waiting
}

func (s *supplierStub) seen() []supplierRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]supplierRequest(nil), s.requests...)
}

func (s *supplierStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	auth := r.Header.Get("x-api-key")
	if auth == "" {
		auth = r.Header.Get("Authorization")
	}
	s.mu.Lock()
	s.requests = append(s.requests, supplierRequest{Path: r.URL.Path, Auth: auth, Beta: strings.Join(r.Header.Values("anthropic-beta"), ","), Body: body})
	input, output, extras, status := s.input, s.output, s.extras, s.status
	gate := s.gate
	if gate != nil {
		s.waiting++
	}
	s.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if status != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"fixture outage"}}`)
		return
	}
	var req struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	_ = json.Unmarshal(body, &req)
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	switch {
	case strings.HasSuffix(r.URL.Path, "/messages/count_tokens"):
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"input_tokens":%d}`, input)
	case strings.HasSuffix(r.URL.Path, "/responses/compact"):
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"resp_%s","object":"response.compaction","created_at":1,"output":[{"type":"compaction","id":"cmp_%s","encrypted_content":"opaque"}],"usage":{"input_tokens":%d,"input_tokens_details":{"cached_tokens":0},"output_tokens":%d,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":%d}}`,
			id, id, input, output, input+output)
	case strings.HasSuffix(r.URL.Path, "/messages") && req.Stream:
		w.Header().Set("Content-Type", "text/event-stream")
		events := [][2]string{
			{"message_start", fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_%s","type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"usage":{"input_tokens":%d,"output_tokens":1}}}`, id, req.Model, input)},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":%d}}`, output)},
			{"message_stop", `{"type":"message_stop"}`},
		}
		if extras {
			events[4][1] = fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":%d,"server_tool_use":%s,"iterations":%s}}`, output, supplierSearches, supplierIterations)
			events = append([][2]string{events[0],
				{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{}}}`},
				{"content_block_stop", `{"type":"content_block_stop","index":0}`},
				{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[]}}`},
				{"content_block_stop", `{"type":"content_block_stop","index":1}`},
				{"content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"ok"}}`},
				{"content_block_stop", `{"type":"content_block_stop","index":2}`},
			}, events[4:]...)
		}
		for _, event := range events {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event[0], event[1])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	case strings.HasSuffix(r.URL.Path, "/messages"):
		w.Header().Set("Content-Type", "application/json")
		if extras {
			_, _ = fmt.Fprintf(w, `{"id":"msg_%s","type":"message","role":"assistant","model":%q,"content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{}},{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[]},{"type":"text","text":"ok"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":%d,"output_tokens":%d,"server_tool_use":%s,"iterations":%s}}`,
				id, req.Model, input, output, supplierSearches, supplierIterations)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":"msg_%s","type":"message","role":"assistant","model":%q,"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":%d,"output_tokens":%d}}`, id, req.Model, input, output)
	case strings.HasSuffix(r.URL.Path, "/responses"):
		completed := fmt.Sprintf(`{"id":"resp_%s","object":"response","status":"completed","model":%q,"output":[{"type":"message","id":"msg_%s","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}],"usage":{"input_tokens":%d,"input_tokens_details":{"cached_tokens":0},"output_tokens":%d,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":%d}}`,
			id, req.Model, id, input, output, input+output)
		const searched = `{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"search","query":"fixture"}}`
		if extras {
			completed, _ = sjson.SetRaw(completed, "output", "["+searched+","+gjson.Get(completed, "output.0").Raw+"]")
			completed, _ = sjson.Set(completed, "service_tier", "default")
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			if extras {
				_, _ = fmt.Fprintf(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":%s}\n\n", searched)
				_, _ = fmt.Fprintf(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":%s}\n\n", gjson.Get(completed, "output.1").Raw)
			}
			_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\n", completed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, completed)
	case strings.HasSuffix(r.URL.Path, "/chat/completions"):
		usage := fmt.Sprintf(`{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}`, input, output, input+output)
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-%s","object":"chat.completion","created":1,"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":%s}`,
				id, req.Model, usage)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			fmt.Sprintf(`{"id":"chatcmpl-%s","object":"chat.completion.chunk","created":1,"model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}`, id, req.Model),
			fmt.Sprintf(`{"id":"chatcmpl-%s","object":"chat.completion.chunk","created":1,"model":%q,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`, id, req.Model),
		}
		// A supplier states the usage of a stream only when the request asks.
		if gjson.GetBytes(body, "stream_options.include_usage").Bool() {
			chunks = append(chunks, fmt.Sprintf(`{"id":"chatcmpl-%s","object":"chat.completion.chunk","created":1,"model":%q,"choices":[],"usage":%s}`, id, req.Model, usage))
		}
		for _, chunk := range append(chunks, "[DONE]") {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	default:
		http.NotFound(w, r)
	}
}

type nativeWorld struct {
	t        *testing.T
	db       *sql.DB
	store    *clientbridge.Store
	gateway  string
	supplier *supplierStub
	// The two suppliers of the paired groups, in the order they are asked.
	first, second *supplierStub
}

func (w *nativeWorld) exec(query string, args ...any) {
	w.t.Helper()
	_, err := w.db.Exec(query, args...)
	require.NoError(w.t, err)
}

func (w *nativeWorld) scalar(query string, args ...any) int64 {
	w.t.Helper()
	var n int64
	require.NoError(w.t, w.db.QueryRow(query, args...).Scan(&n))
	return n
}

// account creates a user with a wallet and one device key for the tool. That
// is all an account needs to be served.
func (w *nativeWorld) account(tool string, paid, grant int64) (int64, clientbridge.BoundDevice) {
	w.t.Helper()
	var user int64
	require.NoError(w.t, w.db.QueryRow(`INSERT INTO users(email,password_hash,role,status) VALUES ($1,'fixture','user','active') RETURNING id`,
		uuid.NewString()+"@fixture.invalid").Scan(&user))
	w.exec(`INSERT INTO ob_wallets(user_id) VALUES ($1)`, user)
	if paid > 0 {
		w.exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta) VALUES ($1,'fixture-paid','opening',$2)`, user, paid)
	}
	if grant > 0 {
		w.exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES ($1,'fixture-grant','trial',$2)`, user, grant)
	}
	device, created, err := w.store.Bind(context.Background(), user, uuid.NewString(), clientbridge.DeviceBind{Installation: uuid.NewString(), Tool: tool})
	require.NoError(w.t, err)
	require.True(w.t, created)
	return user, device
}

// paying records a credited top-up, which is what makes an account a paying one.
func (w *nativeWorld) paying(user int64) {
	w.t.Helper()
	w.exec(`INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,amount_fen,paid_units,grant_units,state,expires_at)
 VALUES ($1,$2,$1,'fixture','alipay_qr','issuer','merchant',1,1000,1000000000,0,'credited',now()+interval '1 hour')`, uuid.NewString(), user)
}

func (w *nativeWorld) wallet(user int64) (paid, grant int64) {
	w.t.Helper()
	require.NoError(w.t, w.db.QueryRow(`SELECT available_paid,available_grant FROM ob_wallets WHERE user_id=$1`, user).Scan(&paid, &grant))
	return
}

type gatewayReply struct {
	Status int
	Body   string
}

func (r gatewayReply) reason() string {
	var body struct {
		Error struct {
			Reason string `json:"reason"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(r.Body), &body)
	return body.Error.Reason
}

// send posts a request with a device key. headers are names and values in turn.
func (w *nativeWorld) send(path string, device clientbridge.BoundDevice, body string, headers ...string) gatewayReply {
	w.t.Helper()
	req, err := http.NewRequest(http.MethodPost, w.gateway+path, strings.NewReader(body))
	require.NoError(w.t, err)
	req.Header.Set("Content-Type", "application/json")
	if strings.Contains(path, "/messages") {
		req.Header.Set("x-api-key", device.Key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+device.Key)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(w.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(w.t, err)
	return gatewayReply{Status: resp.StatusCode, Body: string(raw)}
}

// charges waits until the account has n usage entries and returns their sum in
// wallet units. Usage is recorded after the response, on a worker.
func (w *nativeWorld) charges(user int64, n int) int64 {
	w.t.Helper()
	require.Eventually(w.t, func() bool {
		return w.scalar(`SELECT count(*) FROM ob_wallet_entries WHERE user_id=$1 AND kind='usage'`, user) >= int64(n)
	}, 20*time.Second, 50*time.Millisecond)
	// Let a wrongly repeated charge show up before counting.
	time.Sleep(300 * time.Millisecond)
	require.EqualValues(w.t, n, w.scalar(`SELECT count(*) FROM ob_wallet_entries WHERE user_id=$1 AND kind='usage'`, user))
	return -w.scalar(`SELECT COALESCE(sum(available_paid_delta+available_grant_delta),0) FROM ob_wallet_entries WHERE user_id=$1 AND kind='usage'`, user)
}

func unitsFor(input, output int, rate float64) int64 {
	cost := (float64(input)*nativeInputPrice + float64(output)*nativeOutputPrice) * rate
	return int64(cost*walletUnits + 0.5)
}

func startNativeWorld(t *testing.T) *nativeWorld {
	t.Helper()
	ctx := context.Background()
	if exec.CommandContext(ctx, "docker", "info").Run() != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("docker is not available")
		}
		t.Skip("docker is not available")
	}
	pg, err := tcpostgres.Run(ctx, "postgres:18.1-alpine3.23", tcpostgres.WithDatabase("sub2api_test"),
		tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("postgres"), tcpostgres.BasicWaitStrategies())
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(ctx) })
	rd, err := tcredis.Run(ctx, "redis:8.4-alpine")
	require.NoError(t, err)
	t.Cleanup(func() { _ = rd.Terminate(ctx) })
	pgHost, err := pg.Host(ctx)
	require.NoError(t, err)
	pgPort, err := pg.MappedPort(ctx, "5432/tcp")
	require.NoError(t, err)
	rdHost, err := rd.Host(ctx)
	require.NoError(t, err)
	rdPort, err := rd.MappedPort(ctx, "6379/tcp")
	require.NoError(t, err)

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable", "TimeZone=UTC")
	require.NoError(t, err)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.Eventually(t, func() bool { return db.PingContext(ctx) == nil }, 30*time.Second, 250*time.Millisecond)
	require.NoError(t, repository.ApplyMigrations(ctx, db))

	supplier := &supplierStub{input: 1000, output: 500}
	upstream := httptest.NewServer(supplier)
	t.Cleanup(upstream.Close)
	w := &nativeWorld{t: t, db: db, supplier: supplier}

	// Routes, prices and suppliers go in before the server starts, so it reads
	// them like any configuration it finds at boot.
	credentials := fmt.Sprintf(`{"api_key":"supplier-fixture","base_url":%q}`, upstream.URL)
	w.exec(`INSERT INTO groups(id,name,platform,rate_multiplier,status,subscription_type) VALUES
 (9001,'native-claude','anthropic',$1,'active','standard'),(9002,'native-openai','openai',$2,'active','standard'),(9003,'native-chat','openai',$3,'active','standard')`,
		nativeClaudeRate, nativeOpenAIRate, nativeChatRate)
	w.exec(`INSERT INTO accounts(id,name,platform,type,credentials,status,schedulable,concurrency) VALUES
 (9101,'claude-supplier','anthropic','apikey',$1::jsonb,'active',true,20),(9102,'openai-supplier','openai','apikey',$1::jsonb,'active',true,20),
 (9103,'chat-supplier','openai','apikey',$1::jsonb,'active',true,20)`, credentials)
	// The third supplier is one that has no responses API. The gateway sends
	// it a chat completion as it came.
	w.exec(`UPDATE accounts SET extra='{"openai_responses_mode":"force_chat_completions"}' WHERE id=9103`)
	w.exec(`INSERT INTO account_groups(account_id,group_id,priority) VALUES (9101,9001,1),(9102,9002,1),(9103,9003,1)`)
	// An exclusive group with a supplier and a price level of its own, for the
	// accounts it is granted to. It serves the model the first group serves
	// everybody.
	w.exec(`INSERT INTO groups(id,name,platform,rate_multiplier,status,subscription_type,is_exclusive) VALUES
 (9004,'own-claude','anthropic',$1,'active','standard',true)`, nativeOwnRate)
	w.exec(`INSERT INTO accounts(id,name,platform,type,credentials,status,schedulable,concurrency) VALUES
 (9104,'own-supplier','anthropic','apikey',$1::jsonb,'active',true,20)`, fmt.Sprintf(`{"api_key":"own-fixture","base_url":%q}`, upstream.URL))
	w.exec(`INSERT INTO account_groups(account_id,group_id,priority) VALUES (9104,9004,1)`)
	// Three groups with two suppliers each. The order they are asked in is
	// the priority of the supplier account, the lower number first. The one
	// asked first was entered last, so nothing but the priority orders them.
	w.first, w.second = &supplierStub{input: 1000, output: 500}, &supplierStub{input: 1000, output: 500}
	firstUpstream, secondUpstream := httptest.NewServer(w.first), httptest.NewServer(w.second)
	t.Cleanup(firstUpstream.Close)
	t.Cleanup(secondUpstream.Close)
	w.exec(`INSERT INTO groups(id,name,platform,rate_multiplier,status,subscription_type) VALUES
 (9005,'paired-claude','anthropic',$1,'active','standard'),(9006,'paired-openai','openai',$1,'active','standard'),(9007,'paired-chat','openai',$1,'active','standard')`,
		nativePairedRate)
	w.exec(`INSERT INTO accounts(id,name,platform,type,credentials,status,schedulable,concurrency,priority) VALUES
 (9105,'claude-second','anthropic','apikey',$2::jsonb,'active',true,20,2),(9106,'claude-first','anthropic','apikey',$1::jsonb,'active',true,20,1),
 (9107,'openai-second','openai','apikey',$2::jsonb,'active',true,20,2),(9108,'openai-first','openai','apikey',$1::jsonb,'active',true,20,1),
 (9109,'chat-second','openai','apikey',$2::jsonb,'active',true,20,2),(9110,'chat-first','openai','apikey',$1::jsonb,'active',true,20,1)`,
		fmt.Sprintf(`{"api_key":"first-fixture","base_url":%q}`, firstUpstream.URL), fmt.Sprintf(`{"api_key":"second-fixture","base_url":%q}`, secondUpstream.URL))
	w.exec(`UPDATE accounts SET extra='{"openai_responses_mode":"force_chat_completions"}' WHERE id IN (9109,9110)`)
	w.exec(`INSERT INTO account_groups(account_id,group_id,priority) VALUES (9105,9005,1),(9106,9005,1),(9107,9006,1),(9108,9006,1),(9109,9007,1),(9110,9007,1)`)
	w.exec(`INSERT INTO channels(id,name,status) VALUES (9201,'native-fixture','active')`)
	w.exec(`INSERT INTO channel_groups(channel_id,group_id) VALUES (9201,9001),(9201,9002),(9201,9003),(9201,9004),(9201,9005),(9201,9006),(9201,9007)`)
	w.exec(`INSERT INTO channel_model_pricing(channel_id,platform,models,billing_mode,input_price,output_price,cache_write_price,cache_read_price) VALUES
 (9201,'anthropic',$1::jsonb,'token',$3,$4,$3,$3),(9201,'openai',$2::jsonb,'token',$3,$4,$3,$3)`,
		`["`+nativeClaudeModel+`"]`, `["`+nativeOpenAIModel+`","`+nativeChatModel+`","`+nativePairedOpenAIModel+`","`+nativePairedChatModel+`"]`, nativeInputPrice, nativeOutputPrice)
	w.exec(`INSERT INTO channel_model_pricing(channel_id,platform,models,billing_mode,input_price,output_price,cache_write_price,cache_read_price) VALUES
 (9201,'anthropic',$1::jsonb,'token',$2,$3,$2,$4)`, `["`+nativePairedClaudeModel+`"]`, nativeInputPrice, nativeOutputPrice, nativePairedCacheReadPrice)
	w.exec(`INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version) VALUES
 ($1,'messages','{claude_code}',1,1,1,true,1),($2,'responses','{codex_cli,workbuddy}',1,1,1,true,1),($3,'messages','{claude_code}',1,1,1,true,1),
 ($4,'chat/completions','{workbuddy}',1,1,1,true,1),($5,'chat/completions','{workbuddy}',1,1,1,true,1),
 ($6,'messages','{claude_code}',1,1,1,true,1),($7,'responses','{codex_cli}',1,1,1,true,1),($8,'chat/completions','{workbuddy}',1,1,1,true,1)`,
		nativeClaudeModel, nativeOpenAIModel, nativeUnpricedModel, nativeChatModel, nativeUnroutedChatModel,
		nativePairedClaudeModel, nativePairedOpenAIModel, nativePairedChatModel)
	w.exec(`INSERT INTO ob_native_routes(model_id,group_id) VALUES ($1,9001),($2,9002),($3,9001),($4,9003),($5,9005),($6,9006),($7,9007)`,
		nativeClaudeModel, nativeOpenAIModel, nativeUnpricedModel, nativeChatModel, nativePairedClaudeModel, nativePairedOpenAIModel, nativePairedChatModel)
	w.exec(`INSERT INTO ob_native_exclusive_routes(model_id,group_id) VALUES ($1,9004)`, nativeClaudeModel)
	w.exec(`INSERT INTO ob_payment_channels(method,issuer,merchant_ref,provider_instance_id,enabled) VALUES ('alipay_qr','issuer','merchant',1,true)`)
	w.exec(`INSERT INTO ob_products(id,amount_fen,paid_units,enabled) VALUES ('fixture',1000,1000000000,true)`)

	dir := t.TempDir()
	fallback, err := filepath.Abs("../../resources/model-pricing/model_prices_and_context_window.json")
	require.NoError(t, err)
	// The lists an installation starts with are open. The ones below add
	// what an operator keeps out again when a feature costs more than the
	// price covers: fields, a price level, tool types and a context edit.
	refuse := strings.Join(append(config.DefaultNativeGate().Messages.Refuse, "mcp_servers", "fallbacks", nativeBrake), ", ")
	// The price file comes from disk: the remote addresses point nowhere.
	settings := fmt.Sprintf(`
server:
  host: 127.0.0.1
  port: 18080
  mode: release
database:
  host: %s
  port: %d
  user: postgres
  password: postgres
  dbname: sub2api_test
  sslmode: disable
redis:
  host: %s
  port: %d
jwt:
  secret: "fixture-only-0123456789abcdef0123456789abcdef0123456789abcdef"
pricing:
  remote_url: "http://127.0.0.1:1/none.json"
  hash_url: "http://127.0.0.1:1/none.sha256"
  data_dir: %q
  fallback_file: %q
onebridge:
  enabled: true
  gateway_origin: "https://gateway.invalid"
  binding_replay_key: "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
  native_gate:
    messages:
      refuse: [%s]
      only: ["speed=standard"]
      refuse_tools: [code_execution, web_fetch]
      refuse_context_edits: [compact]
    responses:
      only: ["service_tier=auto", "service_tier=default"]
      refuse_tools: [web_search, image_generation, code_interpreter]
    chat:
      refuse: [web_search_options]
`, pgHost, pgPort.Int(), rdHost, rdPort.Int(), dir, fallback, refuse)
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(settings), 0o600))
	t.Setenv("CONFIG_FILE", path)
	t.Setenv("DATA_DIR", dir)

	app, err := initializeApplication(handler.BuildInfo{Version: "test"})
	require.NoError(t, err)
	t.Cleanup(app.Cleanup)
	gateway := httptest.NewServer(app.Server.Handler)
	t.Cleanup(gateway.Close)
	w.gateway = gateway.URL

	w.store, err = clientbridge.New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)
	return w
}

func TestOneBridgeNativeGateway(t *testing.T) {
	w := startNativeWorld(t)
	messages := func(maxTokens int, stream bool) string {
		return fmt.Sprintf(`{"model":%q,"max_tokens":%d,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, nativeClaudeModel, maxTokens, stream)
	}

	t.Run("a request is charged to the wallet, grant first", func(t *testing.T) {
		user, device := w.account("claude_code", 3*walletUnits, 5*walletUnits)
		w.supplier.usage(1000, 500)
		before := len(w.supplier.seen())

		reply := w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Contains(t, reply.Body, `"text":"ok"`)

		want := unitsFor(1000, 500, nativeClaudeRate)
		require.EqualValues(t, 1_750_000, want)
		require.Equal(t, want, w.charges(user, 1))
		paid, grant := w.wallet(user)
		require.EqualValues(t, 3*walletUnits, paid)
		require.Equal(t, 5*walletUnits-want, grant)

		// The supplier saw its own credential and never the device key.
		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		require.Equal(t, "supplier-fixture", seen[before].Auth)
		require.NotContains(t, string(seen[before].Body), device.Key)

		// Usage is attributed to the binding's own api_keys row, and the
		// amount in usage_logs is the amount the wallet lost.
		var key, group, account int64
		var actual float64
		var model string
		require.NoError(t, w.db.QueryRow(`SELECT l.api_key_id,l.group_id,l.account_id,l.actual_cost,l.model FROM usage_logs l WHERE l.user_id=$1`, user).
			Scan(&key, &group, &account, &actual, &model))
		require.Equal(t, w.scalar(`SELECT api_key_id FROM ob_device_bindings WHERE id=$1`, device.ID), key)
		require.EqualValues(t, 9001, group)
		require.EqualValues(t, 9101, account)
		require.Equal(t, nativeClaudeModel, model)
		require.InDelta(t, float64(want)/walletUnits, actual, 1e-9)

		// Nothing was held, and the gateway's own balance column is untouched.
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_reservations WHERE user_id=$1`, user))
		require.Zero(t, w.scalar(`SELECT (balance*100000000)::bigint FROM users WHERE id=$1`, user))
	})

	t.Run("a streamed request is charged the same", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 5*walletUnits)
		w.supplier.usage(2000, 300)
		reply := w.send("/v1/messages", device, messages(1024, true))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Contains(t, reply.Body, "message_stop")
		require.Equal(t, unitsFor(2000, 300, nativeClaudeRate), w.charges(user, 1))
	})

	t.Run("usage beyond the balance leaves a debt and stops the next request", func(t *testing.T) {
		user, device := w.account("claude_code", 12*walletUnits/10, 0)
		w.paying(user)
		w.supplier.usage(0, 100_000)
		reply := w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)

		want := unitsFor(0, 100_000, nativeClaudeRate)
		require.EqualValues(t, 250_000_000, want)
		require.Equal(t, want, w.charges(user, 1))
		paid, grant := w.wallet(user)
		require.Equal(t, 12*walletUnits/10-want, paid)
		require.Negative(t, paid)
		require.Zero(t, grant)

		before := len(w.supplier.seen())
		reply = w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusPaymentRequired, reply.Status, reply.Body)
		require.Equal(t, "insufficient_budget", reply.reason())
		// The tool shows the message as it comes, so it says what is owed.
		require.Equal(t, "余额不足：当前欠费 ¥1.30，开始请求需要余额不低于 ¥1.00，请充值后重试。", gjson.Get(reply.Body, "error.message").String())
		require.Len(t, w.supplier.seen(), before)
	})

	// The max_tokens an account that has never paid is served with, at the default.
	const unpaidOutput = 16000
	last := func() []byte {
		seen := w.supplier.seen()
		require.NotEmpty(t, seen)
		return seen[len(seen)-1].Body
	}

	t.Run("an account that never paid cannot start what it cannot cover", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 28*walletUnits/10)
		before := len(w.supplier.seen())
		// Two megabytes count as 500k input tokens, CNY 2.50 at this rate, and
		// the output limit of an account that never paid adds CNY 0.40. The
		// reservation estimate stops counting input at 200k tokens and would
		// have put this request at CNY 1.40, inside the balance.
		large := fmt.Sprintf(`{"model":%q,"max_tokens":128000,"messages":[{"role":"user","content":%q}]}`, nativeClaudeModel, strings.Repeat("a", 2_000_000))
		reply := w.send("/v1/messages", device, large)
		require.Equal(t, http.StatusPaymentRequired, reply.Status, reply.Body)
		require.Equal(t, "insufficient_budget", reply.reason())
		// The message states the estimate that refused the request, rounded up
		// to the fen, beside the balance.
		require.Contains(t, gjson.Get(reply.Body, "error.message").String(), "按最高花费估算约 ¥2.91，当前余额 ¥2.80。")
		require.Len(t, w.supplier.seen(), before)
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_wallet_entries WHERE user_id=$1 AND kind='usage'`, user))

		// A request it can cover goes through.
		w.supplier.usage(10, 10)
		reply = w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, unitsFor(10, 10, nativeClaudeRate), w.charges(user, 1))

		// So does the large one, once the account has paid.
		w.paying(user)
		reply = w.send("/v1/messages", device, large)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, 2*unitsFor(10, 10, nativeClaudeRate), w.charges(user, 2))
	})

	t.Run("an account that never paid is served with a lowered output limit", func(t *testing.T) {
		w.supplier.usage(10, 10)
		// Claude Code asks for the most its model produces on every request.
		// At CNY 3.20 that is more than this account holds; at the lowered
		// limit it is CNY 0.40.
		user, device := w.account("claude_code", 0, 2*walletUnits)
		reply := w.send("/v1/messages", device, messages(128000, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.EqualValues(t, unpaidOutput, gjson.GetBytes(last(), "max_tokens").Int())
		// A smaller limit of the client's own is left alone.
		reply = w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.EqualValues(t, 1024, gjson.GetBytes(last(), "max_tokens").Int())
		// What is set aside for a request is given back once it is charged.
		require.Equal(t, 2*unitsFor(10, 10, nativeClaudeRate), w.charges(user, 2))

		// Once it has paid, the request is sent on as the client wrote it.
		w.paying(user)
		reply = w.send("/v1/messages", device, messages(128000, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.EqualValues(t, 128000, gjson.GetBytes(last(), "max_tokens").Int())
		require.Equal(t, 3*unitsFor(10, 10, nativeClaudeRate), w.charges(user, 3))
	})

	t.Run("a request without an output limit is taken at the most it may produce", func(t *testing.T) {
		// Codex sends no output limit at all, and none is written for it.
		user, device := w.account("codex_cli", 0, 12*walletUnits/10)
		before := len(w.supplier.seen())
		// 2.4 MB count as 600k input tokens, CNY 0.60 at this rate. With no
		// limit of its own the request may produce 128k output tokens, CNY 0.64
		// more. At the 8192 tokens the reservation assumes it would have come
		// to CNY 0.64 in all and been let through.
		input := strings.Repeat("a", 2_400_000)
		reply := w.send("/v1/responses", device, fmt.Sprintf(`{"model":%q,"input":%q}`, nativeOpenAIModel, input))
		require.Equal(t, http.StatusPaymentRequired, reply.Status, reply.Body)
		require.Equal(t, "insufficient_budget", reply.reason())
		require.Contains(t, gjson.Get(reply.Body, "error.message").String(), "按最高花费估算约 ¥1.25，当前余额 ¥1.20。")
		require.Len(t, w.supplier.seen(), before)
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_wallet_entries WHERE user_id=$1 AND kind='usage'`, user))

		// With a limit the balance covers, the same input goes through.
		w.supplier.usage(10, 10)
		reply = w.send("/v1/responses", device, fmt.Sprintf(`{"model":%q,"input":%q,"max_output_tokens":1024}`, nativeOpenAIModel, input))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, unitsFor(10, 10, nativeOpenAIRate), w.charges(user, 1))

		// A small request reaches the supplier as Codex wrote it, without a limit.
		reply = w.send("/v1/responses", device, fmt.Sprintf(`{"model":%q,"input":"hi"}`, nativeOpenAIModel))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.False(t, gjson.GetBytes(last(), "max_output_tokens").Exists())
		require.Equal(t, 2*unitsFor(10, 10, nativeOpenAIRate), w.charges(user, 2))
	})

	t.Run("what an account that never paid has in flight counts against its balance", func(t *testing.T) {
		user, device := w.account("claude_code", 0, walletUnits)
		w.supplier.usage(10, 10)
		release := w.supplier.hold()
		released := false
		t.Cleanup(func() {
			if !released {
				release()
			}
		})
		// 400 KB count as 100k input tokens, CNY 0.50, and the lowered limit
		// adds CNY 0.40. One such request fits in CNY 1, and that much is set
		// aside for it while it runs.
		body := fmt.Sprintf(`{"model":%q,"max_tokens":128000,"messages":[{"role":"user","content":%q}]}`, nativeClaudeModel, strings.Repeat("a", 400_000))
		first := make(chan gatewayReply, 1)
		go func() { first <- w.send("/v1/messages", device, body) }()
		require.Eventually(t, func() bool { return w.supplier.held() == 1 }, 20*time.Second, 20*time.Millisecond)
		// A second does not fit beside it, and it is refused while the first runs.
		second := w.send("/v1/messages", device, body)
		require.Equal(t, http.StatusForbidden, second.Status, second.Body)
		require.Contains(t, second.Body, "insufficient balance")
		require.Equal(t, 1, w.supplier.held())

		release()
		released = true
		reply := <-first
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, unitsFor(10, 10, nativeClaudeRate), w.charges(user, 1))
	})

	t.Run("the key row of a binding does not sign in", func(t *testing.T) {
		user, device := w.account("claude_code", 5*walletUnits, 0)
		w.paying(user)
		w.supplier.usage(10, 10)
		reply := w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, unitsFor(10, 10, nativeClaudeRate), w.charges(user, 1))

		var secret string
		require.NoError(t, w.db.QueryRow(`SELECT k.key FROM api_keys k JOIN ob_device_bindings b ON b.api_key_id=k.id WHERE b.id=$1`, device.ID).Scan(&secret))
		require.True(t, strings.HasPrefix(secret, "ob-managed-"))
		before := len(w.supplier.seen())
		for _, path := range []string{"/v1/messages", "/v1/responses"} {
			reply = w.send(path, clientbridge.BoundDevice{Key: secret}, messages(1024, false))
			require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, reply.Status, reply.Body)
		}
		require.Len(t, w.supplier.seen(), before)
		require.Equal(t, unitsFor(10, 10, nativeClaudeRate), w.charges(user, 1))
	})

	t.Run("a charge that fails is tried again and lands once", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 5*walletUnits)
		w.exec(`CREATE SEQUENCE native_fixture_failures`)
		w.exec(`CREATE FUNCTION native_fixture_fail() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN IF nextval('native_fixture_failures') <= 2 THEN RAISE EXCEPTION 'fixture: ledger unavailable'; END IF; RETURN NEW; END $$`)
		w.exec(`CREATE TRIGGER native_fixture_fail BEFORE INSERT ON ob_wallet_entries FOR EACH ROW WHEN (NEW.kind='usage') EXECUTE FUNCTION native_fixture_fail()`)
		t.Cleanup(func() {
			w.exec(`DROP TRIGGER native_fixture_fail ON ob_wallet_entries`)
			w.exec(`DROP FUNCTION native_fixture_fail()`)
			w.exec(`DROP SEQUENCE native_fixture_failures`)
		})
		w.supplier.usage(1000, 500)
		reply := w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)

		want := unitsFor(1000, 500, nativeClaudeRate)
		require.Equal(t, want, w.charges(user, 1))
		require.EqualValues(t, 3, w.scalar(`SELECT last_value FROM native_fixture_failures`))
		// The request was not recorded as free.
		require.Equal(t, want, w.scalar(`SELECT (actual_cost*100000000)::bigint FROM usage_logs WHERE user_id=$1`, user))
	})

	t.Run("an account nobody entered anywhere is served like any other", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 5*walletUnits)
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_native_accounts WHERE user_id=$1`, user))
		w.supplier.usage(1000, 500)
		before := len(w.supplier.seen())
		reply := w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Len(t, w.supplier.seen(), before+1)
		require.Equal(t, unitsFor(1000, 500, nativeClaudeRate), w.charges(user, 1))
		// Nothing was held for it.
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_reservations WHERE user_id=$1`, user))
	})

	t.Run("an account granted an exclusive group is served by its supplier at its price", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 5*walletUnits)
		other, outsider := w.account("claude_code", 0, 5*walletUnits)
		// The grant is the one an operator makes on the user page of the
		// admin console.
		w.exec(`INSERT INTO user_allowed_groups(user_id,group_id) VALUES ($1,9004)`, user)
		w.supplier.usage(1000, 500)
		served := func(user int64, n int) (group, account int64) {
			t.Helper()
			require.NoError(t, w.db.QueryRow(`SELECT group_id,account_id FROM usage_logs WHERE user_id=$1 ORDER BY id DESC LIMIT 1`, user).Scan(&group, &account))
			require.EqualValues(t, n, w.scalar(`SELECT count(*) FROM usage_logs WHERE user_id=$1`, user))
			return group, account
		}

		before := len(w.supplier.seen())
		reply := w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		own := unitsFor(1000, 500, nativeOwnRate)
		require.Equal(t, own, w.charges(user, 1))
		group, account := served(user, 1)
		require.EqualValues(t, 9004, group)
		require.EqualValues(t, 9104, account)
		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		require.Equal(t, "own-fixture", seen[before].Auth)

		// Every other account is served the model from the retail group, by
		// the supplier of that group, at the price the catalog states.
		reply = w.send("/v1/messages", outsider, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		retail := unitsFor(1000, 500, nativeClaudeRate)
		require.NotEqual(t, own, retail)
		require.Equal(t, retail, w.charges(other, 1))
		group, account = served(other, 1)
		require.EqualValues(t, 9001, group)
		require.EqualValues(t, 9101, account)
		require.Equal(t, "supplier-fixture", w.supplier.seen()[before+1].Auth)

		// Withdrawing the grant puts the account back on the retail group with
		// the next request.
		w.exec(`DELETE FROM user_allowed_groups WHERE user_id=$1 AND group_id=9004`, user)
		reply = w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, own+retail, w.charges(user, 2))
		group, account = served(user, 2)
		require.EqualValues(t, 9001, group)
		require.EqualValues(t, 9101, account)
	})

	t.Run("a group with two suppliers asks the first and falls back on the second", func(t *testing.T) {
		// A conversation is what the gateway keeps with one supplier. It
		// tells one from another by the text of a Messages request and by
		// the session header of the other two protocols.
		price := unitsFor(1000, 500, nativePairedRate)
		readPrice := nativePairedCacheReadPrice
		priceFromCache := int64((1000*readPrice+500*nativeOutputPrice)*nativePairedRate*walletUnits + 0.5)
		require.Less(t, priceFromCache, price)
		cases := []struct {
			tool, path    string
			group         int64
			first, second int64
			// What the request costs that takes a conversation from the
			// supplier it had to the other one.
			moved int64
			talk  func(conversation string) (body string, headers []string)
		}{
			// On the Messages protocol the input of that one request is
			// charged as read from the cache: the cache the conversation
			// had built stayed with the supplier it left.
			{"claude_code", "/v1/messages", 9005, 9106, 9105, priceFromCache, func(conversation string) (string, []string) {
				return fmt.Sprintf(`{"model":%q,"max_tokens":1024,"messages":[{"role":"user","content":%q}]}`, nativePairedClaudeModel, conversation), nil
			}},
			{"codex_cli", "/v1/responses", 9006, 9108, 9107, price, func(conversation string) (string, []string) {
				return fmt.Sprintf(`{"model":%q,"input":"hi","max_output_tokens":1024}`, nativePairedOpenAIModel), []string{"session_id", conversation}
			}},
			{"workbuddy", "/v1/chat/completions", 9007, 9110, 9109, price, func(conversation string) (string, []string) {
				return fmt.Sprintf(`{"model":%q,"max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`, nativePairedChatModel), []string{"session_id", conversation}
			}},
		}
		for _, c := range cases {
			t.Run(c.tool, func(t *testing.T) {
				user, device := w.account(c.tool, 0, 5*walletUnits)
				w.first.usage(1000, 500)
				w.second.usage(1000, 500)
				asked := func() [2]int { return [2]int{len(w.first.seen()), len(w.second.seen())} }
				sent, charged := 0, int64(0)
				// say sends a request of the conversation and returns the
				// supplier account that answered it and what it cost.
				say := func(conversation string) (account, units int64) {
					t.Helper()
					body, headers := c.talk(conversation + " of " + c.tool)
					reply := w.send(c.path, device, body, headers...)
					require.Equal(t, http.StatusOK, reply.Status, reply.Body)
					sent++
					total := w.charges(user, sent)
					units, charged = total-charged, total
					var group int64
					require.NoError(t, w.db.QueryRow(`SELECT group_id,account_id FROM usage_logs WHERE user_id=$1 ORDER BY id DESC LIMIT 1`, user).Scan(&group, &account))
					require.Equal(t, c.group, group)
					return account, units
				}

				// While the first supplier answers, the second is never asked.
				start := asked()
				for range 3 {
					account, units := say("one")
					require.Equal(t, c.first, account)
					require.Equal(t, price, units)
				}
				require.Equal(t, [2]int{start[0] + 3, start[1]}, asked())

				// The first supplier is down. It is asked, the answer comes
				// from the second, and the account pays for one request at
				// the price of the group.
				w.first.failing(http.StatusServiceUnavailable)
				account, units := say("two")
				require.Equal(t, c.second, account)
				require.Equal(t, price, units)
				require.Equal(t, [2]int{start[0] + 4, start[1] + 1}, asked())

				// The first supplier is back. A new conversation goes to it
				// at once; the one that started on the second stays there.
				w.first.failing(0)
				account, units = say("three")
				require.Equal(t, c.first, account)
				require.Equal(t, price, units)
				account, units = say("two")
				require.Equal(t, c.second, account)
				require.Equal(t, price, units)
				require.Equal(t, [2]int{start[0] + 5, start[1] + 2}, asked())

				// A conversation that had the first supplier and loses it
				// moves to the second with the request that found it down.
				w.first.failing(http.StatusServiceUnavailable)
				account, units = say("one")
				require.Equal(t, c.second, account)
				require.Equal(t, c.moved, units)

				// With both down the client gets an error and pays nothing.
				// The status is not the one the gateway waits out: when every
				// supplier of a group answers 503, the Messages protocol asks
				// them again every two seconds until its switches run out.
				w.first.failing(http.StatusBadGateway)
				w.second.failing(http.StatusBadGateway)
				body, headers := c.talk("four of " + c.tool)
				reply := w.send(c.path, device, body, headers...)
				require.GreaterOrEqual(t, reply.Status, http.StatusInternalServerError, reply.Body)
				w.first.failing(0)
				w.second.failing(0)
				require.Equal(t, charged, w.charges(user, sent))
			})
		}
	})

	t.Run("codex is served on the responses protocol", func(t *testing.T) {
		user, device := w.account("codex_cli", 0, 5*walletUnits)
		w.supplier.usage(4000, 200)
		before := len(w.supplier.seen())
		body := fmt.Sprintf(`{"model":%q,"input":"hi","max_output_tokens":1024,"store":true,"client_metadata":{"session":"s1"}}`, nativeOpenAIModel)
		reply := w.send("/v1/responses", device, body)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)

		require.Equal(t, unitsFor(4000, 200, nativeOpenAIRate), w.charges(user, 1))
		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		require.Equal(t, "Bearer supplier-fixture", seen[before].Auth)
		var sent map[string]any
		require.NoError(t, json.Unmarshal(seen[before].Body, &sent))
		require.Equal(t, false, sent["store"])
		require.NotContains(t, sent, "client_metadata")
		require.EqualValues(t, 9002, w.scalar(`SELECT group_id FROM usage_logs WHERE user_id=$1`, user))
	})

	t.Run("workbuddy is served on chat completions and charged from the usage", func(t *testing.T) {
		user, device := w.account("workbuddy", 0, 5*walletUnits)
		w.supplier.usage(1000, 500)
		before := len(w.supplier.seen())
		chat := func(model string, stream bool, rest string) string {
			return fmt.Sprintf(`{"model":%q,"stream":%t,"messages":[{"role":"user","content":"hi"}]%s}`, model, stream, rest)
		}

		// The supplier of this model speaks chat completions, and the request
		// goes to it as it came, except that it is not stored there.
		reply := w.send("/v1/chat/completions", device, chat(nativeChatModel, false, `,"max_tokens":1024,"store":true`))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, "ok", gjson.Get(reply.Body, "choices.0.message.content").String())
		require.EqualValues(t, 1000, gjson.Get(reply.Body, "usage.prompt_tokens").Int())
		want := unitsFor(1000, 500, nativeChatRate)
		require.EqualValues(t, 1_050_000, want)
		require.Equal(t, want, w.charges(user, 1))
		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		require.Equal(t, "/v1/chat/completions", seen[before].Path)
		require.Equal(t, "Bearer supplier-fixture", seen[before].Auth)
		require.NotContains(t, string(seen[before].Body), device.Key)
		require.EqualValues(t, 1024, gjson.GetBytes(seen[before].Body, "max_tokens").Int())
		require.Equal(t, "false", gjson.GetBytes(seen[before].Body, "store").Raw)

		// A supplier states the usage of a stream only when it is asked to.
		// WorkBuddy did not ask. The gateway does, and charges the same.
		reply = w.send("/v1/chat/completions", device, chat(nativeChatModel, true, ``))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Contains(t, reply.Body, `"content":"ok"`)
		require.Contains(t, reply.Body, "data: [DONE]")
		// The usage reaches the client with the rest of the stream.
		require.Contains(t, reply.Body, `"usage":{"prompt_tokens":1000`)
		require.Equal(t, 2*want, w.charges(user, 2))
		seen = w.supplier.seen()
		streamed := seen[len(seen)-1].Body
		require.True(t, gjson.GetBytes(streamed, "stream_options.include_usage").Bool(), string(streamed))
		// Nothing else was written into a request that named no limit and
		// did not ask to be stored.
		require.False(t, gjson.GetBytes(streamed, "store").Exists())
		require.False(t, gjson.GetBytes(streamed, "max_tokens").Exists())
		require.False(t, gjson.GetBytes(streamed, "max_completion_tokens").Exists())

		// The usage is recorded under the binding's key, on the group of the
		// model, and the reports list it under the tool.
		require.EqualValues(t, 2, w.scalar(`SELECT count(*) FROM usage_logs WHERE user_id=$1 AND group_id=9003 AND account_id=9103
 AND inbound_endpoint='/v1/chat/completions' AND input_tokens=1000 AND output_tokens=500`, user))
		require.EqualValues(t, 2, w.scalar(`SELECT count(*) FROM ob_native_usage WHERE user_id=$1 AND tool='workbuddy' AND model=$2
 AND input_tokens=1000 AND output_tokens=500 AND charged_units=$3`, user, nativeChatModel, want))

		// A model offered to Codex as well comes from a supplier that speaks
		// the responses protocol. The gateway converts the request and the
		// answer, and the charge is that of the model's own group.
		w.supplier.usage(4000, 200)
		reply = w.send("/v1/chat/completions", device, chat(nativeOpenAIModel, false, `,"max_completion_tokens":2048`))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, "chat.completion", gjson.Get(reply.Body, "object").String(), reply.Body)
		require.Equal(t, "ok", gjson.Get(reply.Body, "choices.0.message.content").String(), reply.Body)
		require.EqualValues(t, 4000, gjson.Get(reply.Body, "usage.prompt_tokens").Int(), reply.Body)
		require.Equal(t, 2*want+unitsFor(4000, 200, nativeOpenAIRate), w.charges(user, 3))
		seen = w.supplier.seen()
		converted := seen[len(seen)-1]
		require.Equal(t, "/v1/responses", converted.Path)
		require.Equal(t, "false", gjson.GetBytes(converted.Body, "store").Raw)
		require.EqualValues(t, 2048, gjson.GetBytes(converted.Body, "max_output_tokens").Int())
		require.EqualValues(t, 3, w.scalar(`SELECT count(*) FROM ob_native_usage WHERE user_id=$1 AND tool='workbuddy'`, user))
		require.EqualValues(t, 1, w.scalar(`SELECT count(*) FROM ob_native_usage WHERE user_id=$1 AND model=$2 AND input_tokens=4000`, user, nativeOpenAIModel))

		// What the lists of the chat protocol keep out does not reach a
		// supplier, and nothing was held for any of this.
		reached := len(w.supplier.seen())
		reply = w.send("/v1/chat/completions", device, chat(nativeChatModel, false, `,"web_search_options":{}`))
		require.Equal(t, http.StatusUnprocessableEntity, reply.Status, reply.Body)
		require.Equal(t, "unsupported_feature", reply.reason())
		require.Len(t, w.supplier.seen(), reached)
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_reservations WHERE user_id=$1`, user))
		require.Equal(t, 2*want+unitsFor(4000, 200, nativeOpenAIRate), w.charges(user, 3))
	})

	t.Run("a workbuddy model that is not listed is refused", func(t *testing.T) {
		user, device := w.account("workbuddy", 0, 5*walletUnits)
		before := len(w.supplier.seen())
		// Nothing else serves the model, and the supplier is not asked.
		reply := w.send("/v1/chat/completions", device, fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, nativeUnroutedChatModel))
		require.Equal(t, http.StatusServiceUnavailable, reply.Status, reply.Body)
		require.Len(t, w.supplier.seen(), before)
		require.Zero(t, w.scalar(`SELECT count(*) FROM usage_logs WHERE user_id=$1`, user))
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_wallet_entries WHERE user_id=$1 AND kind='usage'`, user))
	})

	t.Run("a console key serves every protocol from one identity", func(t *testing.T) {
		user, _ := w.account("claude_code", 0, 5*walletUnits)
		device, created, err := w.store.IssueAPIKey(context.Background(), user, uuid.NewString(), "Development")
		require.NoError(t, err)
		require.True(t, created)
		w.supplier.usage(1000, 500)
		reply := w.send("/v1/messages", device, messages(1024, false))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		reply = w.send("/v1/responses", device, fmt.Sprintf(`{"model":%q,"input":"hi"}`, nativeOpenAIModel))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		reply = w.send("/v1/chat/completions", device, fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, nativeChatModel))
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)

		require.Equal(t, unitsFor(1000, 500, nativeClaudeRate)+unitsFor(1000, 500, nativeOpenAIRate)+unitsFor(1000, 500, nativeChatRate), w.charges(user, 3))
		require.EqualValues(t, 1, w.scalar(`SELECT count(DISTINCT api_key_id) FROM usage_logs WHERE user_id=$1`, user))
		require.EqualValues(t, 3, w.scalar(`SELECT count(DISTINCT group_id) FROM usage_logs WHERE user_id=$1`, user))
		// The key is tied to no tool, so the reports list each request under
		// the tool that speaks its protocol.
		for _, tool := range []string{"claude_code", "codex_cli", "workbuddy"} {
			require.EqualValues(t, 1, w.scalar(`SELECT count(*) FROM ob_native_usage WHERE user_id=$1 AND tool=$2`, user, tool), tool)
		}
		var name, status string
		require.NoError(t, w.db.QueryRow(`SELECT k.name,k.status FROM api_keys k JOIN ob_device_bindings b ON b.api_key_id=k.id WHERE b.id=$1`, device.ID).Scan(&name, &status))
		require.Equal(t, "OneBridge universal", name)
		require.Equal(t, "disabled", status)
	})

	t.Run("a model nobody priced is not served", func(t *testing.T) {
		user, device := w.account("claude_code", 5*walletUnits, 0)
		w.paying(user)
		before := len(w.supplier.seen())
		reply := w.send("/v1/messages", device, fmt.Sprintf(`{"model":%q,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, nativeUnpricedModel))
		require.Equal(t, http.StatusServiceUnavailable, reply.Status, reply.Body)
		require.Equal(t, "service_unavailable", reply.reason())
		require.Len(t, w.supplier.seen(), before)
	})

	t.Run("requests in parallel are each charged once", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 5*walletUnits)
		// An account that has paid runs all of them at once.
		w.paying(user)
		w.supplier.usage(1000, 500)
		const parallel = 8
		replies := make(chan gatewayReply, parallel)
		for range parallel {
			go func() { replies <- w.send("/v1/messages", device, messages(1024, false)) }()
		}
		for range parallel {
			reply := <-replies
			require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		}
		want := parallel * unitsFor(1000, 500, nativeClaudeRate)
		require.Equal(t, want, w.charges(user, parallel))
		_, grant := w.wallet(user)
		require.Equal(t, 5*walletUnits-want, grant)
		require.EqualValues(t, parallel, w.scalar(`SELECT count(DISTINCT request_id) FROM usage_logs WHERE user_id=$1`, user))
		require.Equal(t, want, w.scalar(`SELECT (sum(actual_cost)*100000000)::bigint FROM usage_logs WHERE user_id=$1`, user))
	})

	// atOnce sends the same small request several times at once while the
	// supplier keeps every one open, and checks how many reached it.
	atOnce := func(t *testing.T, user int64, device clientbridge.BoundDevice, sent, want int) {
		t.Helper()
		w.supplier.usage(10, 10)
		release := w.supplier.hold()
		released := false
		t.Cleanup(func() {
			if !released {
				release()
			}
		})
		replies := make(chan gatewayReply, sent)
		for range sent {
			go func() { replies <- w.send("/v1/messages", device, messages(16, false)) }()
		}
		require.Eventually(t, func() bool { return w.supplier.held() == want }, 20*time.Second, 20*time.Millisecond)
		// The others stay queued at the gateway.
		time.Sleep(time.Second)
		require.Equal(t, want, w.supplier.held())
		require.Empty(t, replies)

		release()
		released = true
		for range sent {
			reply := <-replies
			require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		}
		require.Equal(t, int64(sent)*unitsFor(10, 10, nativeClaudeRate), w.charges(user, sent))
	}

	t.Run("an account that has paid runs ten requests at once and the rest wait", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 5*walletUnits)
		w.paying(user)
		atOnce(t, user, device, 12, 10)
	})

	t.Run("an account that never paid runs two requests at once and the rest wait", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 5*walletUnits)
		atOnce(t, user, device, 5, 2)
	})

	// untouched checks that a request left nothing behind: no call to the
	// supplier, no charge, no usage row and nothing set aside.
	untouched := func(t *testing.T, user int64, calls int) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		require.Len(t, w.supplier.seen(), calls)
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_wallet_entries WHERE user_id=$1 AND kind='usage'`, user))
		require.Zero(t, w.scalar(`SELECT count(*) FROM usage_logs WHERE user_id=$1`, user))
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_reservations WHERE user_id=$1`, user))
	}

	// The two bodies below have the shape Claude Code 2.1.358 and Codex
	// 0.180.0 send by default, with the text taken out.
	const claudeCodeBetas = "claude-code-20250219,interleaved-thinking-2025-05-14,context-management-2025-06-27,advanced-tool-use-2025-11-20,effort-2025-11-24"
	claudeCode := fmt.Sprintf(`{"model":%q,"max_tokens":128000,"stream":true,
 "thinking":{"type":"adaptive","display":"omitted"},"output_config":{"effort":"medium"},
 "context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"all"}]},
 "metadata":{"user_id":"synthetic"},
 "system":[{"type":"text","text":"a"},{"type":"text","text":"b","cache_control":{"type":"ephemeral"}}],
 "tools":[{"name":"Bash","description":"d","input_schema":{"type":"object","properties":{"command":{"type":"string"}}}},
  {"name":"DeferredToolPlaceholder","description":"d","input_schema":{"type":"object"},"defer_loading":true}],
 "messages":[{"role":"user","content":[{"type":"text","text":"hi"}]},
  {"role":"system","content":[{"type":"text","text":"reminder","cache_control":{"type":"ephemeral"}}]}]}`, nativeClaudeModel)
	codex := fmt.Sprintf(`{"model":%q,"stream":true,"store":false,"parallel_tool_calls":false,"tool_choice":"auto",
 "include":["reasoning.encrypted_content"],"reasoning":{"effort":"low","context":"all_turns"},"text":{"verbosity":"low"},
 "prompt_cache_key":"01a2ad90-8bf0-70c1-b7d8-8e49189520e1",
 "client_metadata":{"originator":"codex_exec","session_id":"s","x-codex-installation-id":"installation-fixture"},
 "input":[{"type":"additional_tools","id":"at_1","role":"developer","tools":[
   {"type":"namespace","name":"functions","description":"","tools":[
     {"type":"custom","name":"exec","description":"d","format":{"type":"grammar","syntax":"lark","definition":"start: /.+/"}},
     {"type":"function","name":"wait","description":"d","strict":false,"parameters":{"type":"object","properties":{"cell_id":{"type":"string"}}}}]}]},
  {"type":"message","role":"developer","content":[{"type":"input_text","text":"rules"}]},
  {"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`, nativeOpenAIModel)

	t.Run("what claude code sends by default is served as it comes", func(t *testing.T) {
		user, device := w.account("claude_code", 5*walletUnits, 0)
		w.paying(user)
		w.supplier.usage(1200, 80)
		before := len(w.supplier.seen())
		reply := w.send("/v1/messages?beta=true", device, claudeCode, "anthropic-beta", claudeCodeBetas)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Contains(t, reply.Body, "message_stop")
		require.Equal(t, unitsFor(1200, 80, nativeClaudeRate), w.charges(user, 1))

		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		sent := seen[before]
		for _, field := range []string{"context_management", "thinking", "output_config", "tools", "messages", "system", "max_tokens"} {
			require.JSONEq(t, gjson.Get(claudeCode, field).Raw, gjson.GetBytes(sent.Body, field).Raw, field)
		}
		for _, beta := range strings.Split(claudeCodeBetas, ",") {
			require.Contains(t, sent.Beta, beta)
		}
	})

	t.Run("what codex sends by default is served without its client metadata", func(t *testing.T) {
		user, device := w.account("codex_cli", 0, 5*walletUnits)
		w.supplier.usage(900, 40)
		before := len(w.supplier.seen())
		reply := w.send("/v1/responses", device, codex)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, unitsFor(900, 40, nativeOpenAIRate), w.charges(user, 1))

		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		sent := seen[before].Body
		require.False(t, gjson.GetBytes(sent, "client_metadata").Exists())
		require.NotContains(t, string(sent), "installation-fixture")
		require.False(t, gjson.GetBytes(sent, "store").Bool())
		// The native gateway adjusts some fields to the model, text among them.
		for _, field := range []string{"input", "reasoning", "include", "prompt_cache_key"} {
			require.JSONEq(t, gjson.Get(codex, field).Raw, gjson.GetBytes(sent, field).Raw, field)
		}
	})

	t.Run("what the lists keep out does not reach the supplier", func(t *testing.T) {
		claudeUser, claude := w.account("claude_code", 5*walletUnits, 0)
		w.paying(claudeUser)
		codexUser, codexDevice := w.account("codex_cli", 5*walletUnits, 0)
		w.paying(codexUser)
		before := len(w.supplier.seen())
		with := func(body, field, value string) string {
			t.Helper()
			out, err := sjson.SetRaw(body, field, value)
			require.NoError(t, err)
			return out
		}
		for _, tc := range []struct {
			path    string
			device  clientbridge.BoundDevice
			body    string
			message string
		}{
			{"/v1/messages?beta=true", claude, with(claudeCode, "tools.-1", `{"type":"code_execution_20260521","name":"code_execution"}`), "tool type code_execution_20260521 is not available"},
			{"/v1/messages?beta=true", claude, with(claudeCode, "messages.1.content.-1", `{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"web_fetch_20260318","name":"web_fetch"}}}`), "tool type web_fetch_20260318 is not available"},
			{"/v1/messages?beta=true", claude, with(claudeCode, "context_management.edits.-1", `{"type":"compact_20260112"}`), "context edit compact_20260112 is not available"},
			{"/v1/messages?beta=true", claude, with(claudeCode, "mcp_servers", `[{"type":"url","url":"https://mcp.invalid","name":"m"}]`), "field mcp_servers is not available"},
			{"/v1/messages?beta=true", claude, with(claudeCode, "speed", `"fast"`), "speed fast is not available"},
			{"/v1/messages?beta=true", claude, with(claudeCode, "fallbacks", `"default"`), "field fallbacks is not available"},
			{"/v1/messages?beta=true", claude, with(claudeCode, nativeBrake, `{"type":"image"}`), "field " + nativeBrake + " is not available"},
			{"/v1/responses", codexDevice, with(codex, "input.0.tools.-1", `{"type":"image_generation"}`), "tool type image_generation is not available"},
			{"/v1/responses", codexDevice, with(codex, "input.0.tools.0.tools.-1", `{"type":"web_search"}`), "tool type web_search is not available"},
			{"/v1/responses", codexDevice, with(codex, "tools", `[{"type":"code_interpreter","container":{"type":"auto"}}]`), "tool type code_interpreter is not available"},
			{"/v1/responses", codexDevice, with(codex, "previous_response_id", `"resp_1"`), "field previous_response_id is not available"},
			{"/v1/responses", codexDevice, with(codex, "service_tier", `"priority"`), "service_tier priority is not available"},
			{"/v1/responses", codexDevice, with(codex, "background", `true`), "field background is not available"},
			{"/v1/responses/compact", codexDevice, with(codex, "input.0.tools.-1", `{"type":"web_search"}`), "tool type web_search is not available"},
		} {
			reply := w.send(tc.path, tc.device, tc.body)
			require.Equal(t, http.StatusUnprocessableEntity, reply.Status, reply.Body)
			require.Equal(t, "unsupported_feature", reply.reason(), reply.Body)
			require.Equal(t, tc.message, gjson.Get(reply.Body, "error.message").String(), reply.Body)
		}
		// A key in other letters may be read as the feature by a supplier that
		// ignores the case, so the request is refused for reading two ways.
		for _, tc := range []struct {
			path   string
			device clientbridge.BoundDevice
			body   string
		}{
			{"/v1/messages?beta=true", claude, with(claudeCode, "Speed", `"fast"`)},
			{"/v1/messages?beta=true", claude, with(claudeCode, "tools.0.Type", `"web_search_20260318"`)},
			{"/v1/responses", codexDevice, with(codex, "Tools", `[{"type":"web_search"}]`)},
		} {
			reply := w.send(tc.path, tc.device, tc.body)
			require.Equal(t, http.StatusUnprocessableEntity, reply.Status, reply.Body)
			require.Equal(t, "ambiguous_request", reply.reason(), reply.Body)
		}
		untouched(t, claudeUser, before)
		untouched(t, codexUser, before)
	})

	t.Run("what no list names is served to any account and charged from the usage of the supplier", func(t *testing.T) {
		user, device := w.account("claude_code", 5*walletUnits, 0)
		w.paying(user)
		w.supplier.usage(1500, 60)
		w.supplier.searching(true)
		defer w.supplier.searching(false)
		before := len(w.supplier.seen())
		// Claude Code with the web search of the supplier, and a field and a
		// tool type the gate has never heard of.
		searching, err := sjson.SetRaw(claudeCode, "tools.-1", `{"type":"web_search_20260318","name":"web_search"}`)
		require.NoError(t, err)
		searching, err = sjson.SetRaw(searching, "tools.-1", `{"type":"fixture_tool_20270101","name":"fixture"}`)
		require.NoError(t, err)
		searching, err = sjson.SetRaw(searching, "inference_geo", `"us"`)
		require.NoError(t, err)
		reply := w.send("/v1/messages?beta=true", device, searching, "anthropic-beta", claudeCodeBetas)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Contains(t, reply.Body, `"web_search_tool_result"`)
		require.Contains(t, reply.Body, `"server_tool_use":`+supplierSearches)
		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		require.Equal(t, "web_search_20260318", gjson.GetBytes(seen[before].Body, "tools.#(name==\"web_search\").type").String())
		require.Equal(t, "fixture_tool_20270101", gjson.GetBytes(seen[before].Body, "tools.#(name==\"fixture\").type").String())
		require.Equal(t, "us", gjson.GetBytes(seen[before].Body, "inference_geo").String())
		// The wallet is charged for the tokens the supplier reports. What the
		// searches cost is on the supplier's bill, and the price covers it.
		require.Equal(t, unitsFor(1500, 60, nativeClaudeRate), w.charges(user, 1))
		// A row for every request is kept for the accounts marked ungated,
		// and this is not one.
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_native_ungated_requests WHERE user_id=$1`, user))
		// What the response used beside its tokens is kept for any account,
		// under the ID the usage record of the gateway names the request by.
		require.Eventually(t, func() bool {
			return w.scalar(`SELECT count(*) FROM ob_native_extras WHERE user_id=$1`, user) == 1
		}, 10*time.Second, 50*time.Millisecond)
		require.EqualValues(t, 2, w.scalar(`SELECT searches FROM ob_native_extras WHERE user_id=$1`, user))
		require.Zero(t, w.scalar(`SELECT code_runs+other_tools+side_input_tokens+side_output_tokens FROM ob_native_extras WHERE user_id=$1`, user))
		require.EqualValues(t, 1, w.scalar(`SELECT count(*) FROM ob_native_extras x JOIN usage_logs u ON u.request_id='client:'||x.request_id AND u.user_id=x.user_id
            WHERE x.user_id=$1 AND x.protocol='messages' AND x.model=$2`, user, nativeClaudeModel))
		// The operator reads it by the day, beside what was charged and what
		// the gateway recorded as the cost.
		raw, err := w.store.ConsoleOperations(context.Background())
		require.NoError(t, err)
		today := gjson.GetBytes(raw, "reconciliation.0")
		require.True(t, today.Get("requests").Int() >= 1, today.Raw)
		require.True(t, today.Get("searches").Int() >= 2, today.Raw)
		require.True(t, today.Get("extra_requests").Int() >= 1, today.Raw)
	})

	t.Run("an ungated account is served what the gate refuses, and what the supplier reports is kept", func(t *testing.T) {
		claudeUser, claude := w.account("claude_code", 5*walletUnits, 0)
		w.paying(claudeUser)
		codexUser, codexDevice := w.account("codex_cli", 5*walletUnits, 0)
		w.paying(codexUser)
		w.exec(`INSERT INTO ob_native_accounts(user_id,ungated) VALUES ($1,true),($2,true)`, claudeUser, codexUser)
		w.supplier.usage(1500, 60)
		w.supplier.searching(true)
		defer w.supplier.searching(false)
		type kept struct {
			protocol, model, reported string
			refused                   sql.NullString
			status                    int
		}
		rows := func(user int64, n int) []kept {
			t.Helper()
			require.Eventually(t, func() bool {
				return w.scalar(`SELECT count(*) FROM ob_native_ungated_requests WHERE user_id=$1`, user) >= int64(n)
			}, 10*time.Second, 50*time.Millisecond)
			found, err := w.db.Query(`SELECT protocol,model,reported,refused,status FROM ob_native_ungated_requests WHERE user_id=$1 ORDER BY id`, user)
			require.NoError(t, err)
			defer func() { _ = found.Close() }()
			var out []kept
			for found.Next() {
				var k kept
				require.NoError(t, found.Scan(&k.protocol, &k.model, &k.reported, &k.refused, &k.status))
				out = append(out, k)
			}
			require.NoError(t, found.Err())
			require.Len(t, out, n)
			return out
		}

		// Claude Code with the web search of the supplier, as a stream and not,
		// and with a field the operator keeps out.
		before := len(w.supplier.seen())
		searching, err := sjson.SetRaw(claudeCode, "tools.-1", `{"type":"web_search_20260318","name":"web_search"}`)
		require.NoError(t, err)
		searching, err = sjson.SetRaw(searching, nativeBrake, `{"type":"image"}`)
		require.NoError(t, err)
		reply := w.send("/v1/messages?beta=true", claude, searching, "anthropic-beta", claudeCodeBetas)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		// The client gets the searches the supplier ran, as the supplier wrote them.
		require.Contains(t, reply.Body, `"web_search_tool_result"`)
		require.Contains(t, reply.Body, `"server_tool_use":`+supplierSearches)
		// What the gateway sets aside for a request is held until its charge
		// is posted, and this balance does not cover two requests at once.
		require.Equal(t, unitsFor(1500, 60, nativeClaudeRate), w.charges(claudeUser, 1))
		whole, err := sjson.Set(searching, "stream", false)
		require.NoError(t, err)
		reply = w.send("/v1/messages?beta=true", claude, whole, "anthropic-beta", claudeCodeBetas)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.JSONEq(t, supplierSearches, gjson.Get(reply.Body, "usage.server_tool_use").Raw)
		seen := w.supplier.seen()
		require.Len(t, seen, before+2)
		for _, sent := range seen[before:] {
			require.Equal(t, "web_search_20260318", gjson.GetBytes(sent.Body, "tools.#(name==\"web_search\").type").String())
		}
		// The wallet is charged for the tokens, as for any request. The
		// searches are on the supplier's bill and in the rows kept here.
		require.Equal(t, 2*unitsFor(1500, 60, nativeClaudeRate), w.charges(claudeUser, 2))
		for i, k := range rows(claudeUser, 2) {
			require.Equal(t, "messages", k.protocol)
			require.Equal(t, nativeClaudeModel, k.model)
			require.Equal(t, "field "+nativeBrake+" is not available", k.refused.String)
			require.Equal(t, http.StatusOK, k.status)
			require.Equal(t, i == 0, gjson.Get(k.reported, "stream").Bool(), k.reported)
			require.JSONEq(t, supplierSearches, gjson.Get(k.reported, "usage.server_tool_use").Raw, k.reported)
			require.JSONEq(t, supplierIterations, gjson.Get(k.reported, "usage.iterations").Raw, k.reported)
			require.EqualValues(t, 60, gjson.Get(k.reported, "usage.output_tokens").Int(), k.reported)
			require.JSONEq(t, `{"server_tool_use":1,"web_search_tool_result":1,"text":1}`, gjson.Get(k.reported, "parts").Raw, k.reported)
		}

		// Codex with a tool the supplier hosts.
		before = len(w.supplier.seen())
		hosted, err := sjson.SetRaw(codex, "tools", `[{"type":"web_search"}]`)
		require.NoError(t, err)
		reply = w.send("/v1/responses", codexDevice, hosted)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Contains(t, reply.Body, `"web_search_call"`)
		seen = w.supplier.seen()
		require.Len(t, seen, before+1)
		require.Equal(t, "web_search", gjson.GetBytes(seen[before].Body, "tools.0.type").String())
		// What the gateway writes itself holds for this account too.
		require.False(t, gjson.GetBytes(seen[before].Body, "store").Bool())
		require.False(t, gjson.GetBytes(seen[before].Body, "client_metadata").Exists())
		require.Equal(t, unitsFor(1500, 60, nativeOpenAIRate), w.charges(codexUser, 1))
		k := rows(codexUser, 1)[0]
		require.Equal(t, "responses", k.protocol)
		require.Equal(t, "tool type web_search is not available", k.refused.String)
		require.EqualValues(t, 1, gjson.Get(k.reported, "parts.web_search_call").Int(), k.reported)
		require.EqualValues(t, 1500, gjson.Get(k.reported, "usage.input_tokens").Int(), k.reported)

		// A request that reads two ways is refused for this account as well.
		ambiguous, err := sjson.SetRaw(searching, "Stream", "false")
		require.NoError(t, err)
		reply = w.send("/v1/messages?beta=true", claude, ambiguous)
		require.Equal(t, http.StatusUnprocessableEntity, reply.Status, reply.Body)
		require.Equal(t, "ambiguous_request", reply.reason(), reply.Body)
		// And nothing is kept for an account without the mark.
		other, plain := w.account("claude_code", 5*walletUnits, 0)
		w.paying(other)
		reply = w.send("/v1/messages?beta=true", plain, claudeCode, "anthropic-beta", claudeCodeBetas)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		w.charges(other, 1)
		require.Zero(t, w.scalar(`SELECT count(*) FROM ob_native_ungated_requests WHERE user_id=$1`, other))
		require.Len(t, rows(claudeUser, 2), 2)
		// What the searches came to is kept for the ungated accounts as for
		// any other: the supplier of this test searches for whoever asks.
		for user, searches := range map[int64]int64{claudeUser: 4, codexUser: 1, other: 2} {
			require.Eventually(t, func() bool {
				return w.scalar(`SELECT coalesce(sum(searches),0) FROM ob_native_extras WHERE user_id=$1`, user) == searches
			}, 10*time.Second, 50*time.Millisecond)
		}
	})

	t.Run("counting tokens is passed on and costs nothing", func(t *testing.T) {
		user, device := w.account("claude_code", 0, 2*walletUnits)
		w.supplier.usage(4321, 0)
		before := len(w.supplier.seen())
		// The count is of the request as the client would send it, so the
		// output limit is not lowered here and a tool is not looked at.
		body, err := sjson.SetRaw(claudeCode, "tools.-1", `{"type":"web_search_20260318","name":"web_search"}`)
		require.NoError(t, err)
		body, err = sjson.Delete(body, "stream")
		require.NoError(t, err)
		reply := w.send("/v1/messages/count_tokens?beta=true", device, body, "anthropic-beta", claudeCodeBetas)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.JSONEq(t, `{"input_tokens":4321}`, reply.Body)

		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		require.Equal(t, "/v1/messages/count_tokens", seen[before].Path)
		require.Equal(t, "supplier-fixture", seen[before].Auth)
		require.Equal(t, "web_search_20260318", gjson.GetBytes(seen[before].Body, "tools.2.type").String())
		untouched(t, user, before+1)
		paid, grant := w.wallet(user)
		require.Zero(t, paid)
		require.EqualValues(t, 2*walletUnits, grant)

		// A model the path does not list has nowhere to count.
		unlisted := strings.Replace(body, nativeClaudeModel, "unlisted-model", 1)
		require.NotEqual(t, body, unlisted)
		reply = w.send("/v1/messages/count_tokens?beta=true", device, unlisted)
		require.Equal(t, http.StatusServiceUnavailable, reply.Status, reply.Body)
		require.Equal(t, "service_unavailable", reply.reason())
		require.Equal(t, "error", gjson.Get(reply.Body, "type").String())
		untouched(t, user, before+1)
	})

	t.Run("a compaction codex asks for is charged like a request", func(t *testing.T) {
		user, device := w.account("codex_cli", 0, 5*walletUnits)
		w.supplier.usage(3000, 150)
		before := len(w.supplier.seen())
		body, err := sjson.Delete(codex, "stream")
		require.NoError(t, err)
		body, err = sjson.Set(body, "instructions", "summarize")
		require.NoError(t, err)
		reply := w.send("/v1/responses/compact", device, body)
		require.Equal(t, http.StatusOK, reply.Status, reply.Body)
		require.Equal(t, "response.compaction", gjson.Get(reply.Body, "object").String(), reply.Body)
		require.Equal(t, unitsFor(3000, 150, nativeOpenAIRate), w.charges(user, 1))

		seen := w.supplier.seen()
		require.Len(t, seen, before+1)
		require.True(t, strings.HasSuffix(seen[before].Path, "/responses/compact"), seen[before].Path)
		require.False(t, gjson.GetBytes(seen[before].Body, "client_metadata").Exists())
		require.NotContains(t, string(seen[before].Body), "installation-fixture")
		require.JSONEq(t, gjson.Get(codex, "input").Raw, gjson.GetBytes(seen[before].Body, "input").Raw)
		require.EqualValues(t, 9002, w.scalar(`SELECT group_id FROM usage_logs WHERE user_id=$1`, user))
	})
}
