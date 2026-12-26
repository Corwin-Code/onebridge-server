//go:build integration

package handler

import (
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	wbBatch   = adminModels + "/workbuddy"
	wbProfile = "/api/v1/client/profile"
	wbInbox   = "/api/v1/client/notifications"
	wbChat    = "/v1/chat/completions"
)

type wbPrice struct {
	id, name, family, input, read, output string
	debit                                 int64
}

var wbPrices = []wbPrice{
	{"gemini-4-neon", "Gemini 4 Neon", "Gemini", "3.20", "0.32", "16.00", 524800},
	{"gemini-4-hydrogen", "Gemini 4 Hydrogen", "Gemini", "1.60", "0.16", "8.00", 262400},
	{"deepseek-v4-pro", "DeepSeek V4 Pro", "DeepSeek", "4.80", "0.48", "14.40", 595200},
	{"deepseek-v4.1-flash", "DeepSeek V4.1 Flash", "DeepSeek", "1.20", "0.12", "4.80", 172800},
}

func replayChatMigration(t *testing.T, f *catalogFixture) {
	t.Helper()
	raw, err := migrations.FS.ReadFile("271_onebridge_workbuddy_models.sql")
	require.NoError(t, err)
	_, err = f.db.Exec(string(raw))
	require.NoError(t, err)
}
func launchRequest(version int64) clientbridge.WorkBuddyPublication {
	return clientbridge.WorkBuddyPublication{Action: "publish", Expected: version, Gemini: 5, DeepSeek: 6}
}
func workBuddyCatalog(t *testing.T) *catalogFixture {
	t.Helper()
	f := newCatalogFixture(t)
	_, err := f.db.Exec(`INSERT INTO groups(id,platform) VALUES(5,'openai'),(6,'openai');
        INSERT INTO accounts(id,platform,credentials) VALUES
          (50,'openai','{"base_url":"https://gemini.invalid","api_key":"fixture"}'),
          (60,'openai','{"base_url":"https://deepseek.invalid","api_key":"fixture"}');
        INSERT INTO account_groups VALUES(50,5),(60,6)`)
	require.NoError(t, err)
	f.api.GET(publicModels+"/events", f.h.PublicModelEvents)
	session := func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Request.Header.Set("OneBridge-Contract", deviceContract)
	}
	f.api.GET(wbProfile, session, f.h.Profile)
	inbox := f.h.Notifications(NewAnnouncementHandler(service.NewAnnouncementService(surfaceNews{}, surfaceReads{read: map[int64]time.Time{}}, surfacePeople{}, surfaceMemberships{})))
	f.api.GET(wbInbox, session, inbox)
	f.api.POST(wbInbox+"/:id/read", session, inbox)
	var native []string
	for i, p := range []wbPrice{
		{"claude-fable-5-2", "Claude Fable 5.2", "Claude", "18.00", "1.80", "90.00", 0},
		{"claude-opus-5-5", "Claude Opus 5.5", "Claude", "9.00", "0.90", "45.00", 0},
		{"claude-sonnet-5-5", "Claude Sonnet 5.5", "Claude", "4.50", "0.45", "22.50", 0},
		{"claude-haiku-5-5", "Claude Haiku 5.5", "Claude", "0.30", "0.03", "1.50", 0},
		{"gpt-6.3-astra", "GPT 6.3 Astra", "GPT", "3.80", "0.38", "19.00", 0},
		{"gpt-6.2-sol", "GPT 6.2 Sol", "GPT", "1.00", "0.10", "5.00", 0},
	} {
		m := clientbridge.Model{ID: p.id, Name: p.name, Family: p.family, Status: "published", Sort: i + 1,
			Tools: []string{"claude_code"}, Input: p.input, Read: p.read, Output: p.output, Write: "0.00",
			Routes: []clientbridge.ModelRoute{{Group: 3, Priority: 1, Upstream: p.id, Enabled: true}}}
		if p.family == "GPT" {
			m.Tools = []string{"codex_cli", "workbuddy"}
			m.Routes = []clientbridge.ModelRoute{{Group: 1, Priority: 1, Upstream: p.id, Enabled: true}, {Group: 2, Priority: 2, Upstream: p.id, Enabled: true}}
		}
		f.request("POST", adminModels, clientbridge.ModelEdit{Model: m}, 200)
		native = append(native, p.id)
	}
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{}, 200)
	// Claude Code and Codex reach these six through the native gateway.
	f.serve(native...)
	return f
}

func TestModelCatalogWorkBuddyRelease(t *testing.T) {
	f := workBuddyCatalog(t)
	get := func(path, tag string) (gjson.Result, string) {
		w := f.request("GET", path, "", 200, tag)
		next := w.Header().Get("ETag")
		require.NotEmpty(t, next)
		require.NotEqual(t, tag, next)
		require.Empty(t, f.request("GET", path, "", 304, next).Body.String())
		return gjson.GetBytes(w.Body.Bytes(), "data"), next
	}
	baseline, tag := get(publicModels, "")
	_, profileTag := get(wbProfile, "")
	original := baseline.Get("items").Array()
	require.Len(t, original, 6)
	f.request("POST", wbBatch, map[string]any{"action": "publish", "gemini_group_id": 5, "deepseek_group_id": 6}, 409)
	replayChatMigration(t, f)
	replayChatMigration(t, f)
	f.request("GET", publicModels, "", 304, tag)
	require.EqualValues(t, 4, f.scalar("SELECT count(*) FROM public_pricing_catalog WHERE status='draft'"))
	bad := launchRequest(1)
	bad.DeepSeek = 4 // no account: both families must stay hidden
	f.request("POST", wbBatch, bad, 422)
	f.request("GET", publicModels, "", 304, tag)
	f.request("POST", wbBatch, launchRequest(1), 200)
	f.request("POST", wbBatch, launchRequest(1), 409)
	replayChatMigration(t, f)
	current, tag := get(publicModels, tag)
	profile, profileTag := get(wbProfile, profileTag)
	require.EqualValues(t, 2, current.Get("catalog_version").Int())
	items := current.Get("items").Array()
	require.Len(t, items, 10)
	for i, row := range original {
		require.JSONEq(t, row.Raw, items[i].Raw)
	}
	distinct := map[string]bool{}
	tools := map[string]int{}
	for _, r := range profile.Get("routes").Array() {
		distinct[r.Get("model").String()] = true
		tools[r.Get("tool").String()]++
	}
	require.Len(t, distinct, 10)
	require.Equal(t, map[string]int{"claude_code": 4, "codex_cli": 2, "workbuddy": 6}, tools)
	news := func() map[string]gjson.Result {
		result := map[string]gjson.Result{}
		for _, n := range gjson.GetBytes(f.request("GET", wbInbox, "", 200).Body.Bytes(), "data.items").Array() {
			if n.Get("category").String() == "model" {
				require.Equal(t, "新模型上线", n.Get("title").String())
				result[n.Get("content").String()] = n
			}
		}
		return result
	}
	notices := news()
	require.Len(t, notices, 10)
	for i, p := range wbPrices {
		row := items[6+i]
		require.True(t, distinct[p.id])
		require.Equal(t, p.id, row.Get("model_id").String())
		require.Equal(t, p.family, row.Get("family").String())
		require.Equal(t, "chat/completions", row.Get("protocol").String())
		require.JSONEq(t, `["workbuddy"]`, row.Get("tools").Raw)
		require.Equal(t, p.input, row.Get("input_price_cny").String())
		require.Equal(t, p.read, row.Get("cache_read_price_cny").String())
		require.Equal(t, p.output, row.Get("output_price_cny").String())
		n := notices[p.name]
		require.NotEmpty(t, n.Get("id").String())
		f.request("POST", wbInbox+"/"+n.Get("id").String()+"/read", "", 204)
		require.True(t, news()[p.name].Get("read").Bool())
		f.request("POST", "/v1/responses", fmt.Sprintf(`{"model":%q,"input":"hello"}`, p.id), 503)
		f.request("POST", "/v1/messages", fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}],"max_tokens":10}`, p.id), 503)
		f.exerciseDirectChat(p, i%2 != 0, "")
	}
	require.EqualValues(t, 4, f.scalar("SELECT count(*) FROM ob_wallet_entries WHERE kind='settle'"))
	require.EqualValues(t, 0, f.scalar("SELECT held_paid+held_grant FROM ob_wallets WHERE user_id=1"))
	f.request("POST", wbBatch, clientbridge.WorkBuddyPublication{Action: "withdraw", Expected: 1}, 409)
	_, err := f.db.Exec("UPDATE accounts SET schedulable=false WHERE id=50")
	require.NoError(t, err)
	f.request("POST", wbBatch, clientbridge.WorkBuddyPublication{Action: "withdraw", Expected: 2}, 200)
	_, err = f.db.Exec("UPDATE accounts SET schedulable=true WHERE id=50")
	require.NoError(t, err)
	replayChatMigration(t, f)
	restored, _ := get(publicModels, tag)
	originalProfile, _ := get(wbProfile, profileTag)
	require.JSONEq(t, baseline.Get("items").Raw, restored.Get("items").Raw)
	require.Len(t, originalProfile.Get("routes").Array(), 8)
	require.Len(t, news(), 6)
	for _, p := range wbPrices {
		f.request("POST", wbChat, fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}]}`, p.id), 503)
	}
	require.EqualValues(t, 4, f.scalar(`SELECT count(*) FROM ob_reservations r JOIN ob_tariff_versions t ON r.tariff_version=t.version WHERE state='settled' AND t.rules->>'catalog_version'='2'`))
	require.EqualValues(t, 3, f.scalar("SELECT count(*) FROM ob_catalog_publications"))
	f.request("POST", wbBatch, launchRequest(3), 200)
	require.Len(t, news(), 10)
	for _, p := range wbPrices {
		require.True(t, news()[p.name].Get("read").Bool())
	}
}

func TestModelCatalogWorkBuddyDraftConflict(t *testing.T) {
	f := workBuddyCatalog(t)
	replayChatMigration(t, f)
	price := wbPrices[0]
	edit := clientbridge.ModelEdit{Expected: 1, Model: clientbridge.Model{
		ID: price.id, Name: price.name, Family: price.family, Status: "draft", Tools: []string{"workbuddy"},
		Input: "4.00", Read: price.read, Output: price.output, Write: "0",
	}}
	f.request("PUT", adminModels+"/"+price.id, edit, 200)
	f.request("POST", wbBatch, launchRequest(1), 409)
	f.request("POST", adminModels+"/publish", clientbridge.ModelPublish{Expected: 1}, 200)
	replayChatMigration(t, f)
	f.request("POST", wbBatch, launchRequest(2), 409)
	item := gjson.GetBytes(f.request("GET", adminModels+"/"+price.id, "", 200).Body.Bytes(), "data")
	require.Equal(t, edit.Input, item.Get("input_price_cny").String())
	require.EqualValues(t, 6, f.scalar("SELECT count(*) FROM public_pricing_catalog WHERE status='published'"))
}

func TestModelCatalogWorkBuddyThinkingRequiresDirectChat(t *testing.T) {
	f := newCatalogFixture(t)
	_, err := f.db.Exec(`INSERT INTO ob_tariff_versions
		SELECT 'legacy-pro',group_id,'workbuddy',protocol,'deepseek-v4-pro',purchase_unit,
			source_quote,exchange_rate,multiplier,retail_bands,rules,effective_at
		FROM ob_tariff_versions WHERE version='c1'`)
	require.NoError(t, err)
	onebridgefixture.PublishFixture(t, f.db, "deepseek-v4-pro")
	f.request("POST", wbChat, `{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hello"}],"thinking":{"type":"enabled"}}`, 422)
	require.Zero(t, f.scalar("SELECT count(*) FROM ob_reservations"))
}

func TestModelCatalogWorkBuddyDeepSeekThinking(t *testing.T) {
	f := workBuddyCatalog(t)
	f.request("POST", wbBatch, launchRequest(1), 200)
	for _, body := range []string{
		`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hello"}],"thinking":{"type":"enabled","budget_tokens":8192}}`,
		`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hello"}],"thinking":{"type":"enabled"}}`,
	} {
		f.request("POST", wbChat, body, 422)
	}
	require.Zero(t, f.scalar("SELECT count(*) FROM ob_reservations"))
	require.Zero(t, f.scalar("SELECT count(*) FROM ob_route_attempts"))

	pro := wbPrices[2]
	require.Equal(t, "deepseek-v4-pro", pro.id)
	f.exerciseDirectChat(pro, true, "enabled")
	f.exerciseDirectChat(pro, false, "disabled")
	require.EqualValues(t, 2, f.scalar("SELECT count(*) FROM ob_wallet_entries WHERE kind='settle'"))
	require.EqualValues(t, 2, f.scalar("SELECT count(*) FROM ob_route_attempts WHERE outcome='completed'"))
	require.Zero(t, f.scalar("SELECT held_paid+held_grant FROM ob_wallets WHERE user_id=1"))
}

func (f *catalogFixture) exerciseDirectChat(p wbPrice, stream bool, thinking string) {
	t := f.t
	calls := 0
	f.h.http = nativeRoundTrip{send: func(req *http.Request) (*http.Response, error) {
		calls++
		host := map[string]string{"Gemini": "gemini.invalid", "DeepSeek": "deepseek.invalid"}[p.family]
		require.Equal(t, "https://"+host+wbChat, req.URL.String())
		b, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		obj := gjson.ParseBytes(b)
		require.Equal(t, p.id, obj.Get("model").String())
		if thinking == "" {
			require.False(t, obj.Get("thinking").Exists())
		} else {
			require.JSONEq(t, fmt.Sprintf(`{"type":%q}`, thinking), obj.Get("thinking").Raw)
			require.Equal(t, "lookup", obj.Get("tools.0.function.name").String())
		}
		require.Equal(t, "hello", obj.Get("messages.0.content").String())
		require.Equal(t, "shared", obj.Get("prompt_cache_key").String())
		require.False(t, obj.Get("input").Exists())
		require.False(t, obj.Get("max_completion_tokens").Exists())
		require.EqualValues(t, 256, obj.Get("max_tokens").Int())
		require.Equal(t, stream, obj.Get("stream_options.include_usage").Bool())
		ref := uuid.NewString()
		usage := `{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":400}}`
		if p.family == "DeepSeek" {
			usage = `{"prompt_tokens":1000,"completion_tokens":200,"prompt_cache_hit_tokens":400,"prompt_cache_miss_tokens":600}`
		}
		if !stream {
			return nativeReply("application/json", fmt.Sprintf(`{"object":"chat.completion","id":%q,"model":%q,"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"OK"}}],"usage":%s}`, ref, p.id, usage), 200), nil
		}
		chunk := func(fields string) string {
			return fmt.Sprintf(`data: {"object":"chat.completion.chunk","id":%q,"model":%q,%s}`+"\n\n", ref, p.id, fields)
		}
		var reasoning string
		if thinking == "enabled" {
			reasoning = chunk(`"choices":[{"delta":{"reasoning_content":"fixture"},"finish_reason":null}]`)
			// Reasoning tokens are already included in completion_tokens.
			usage, err = sjson.Set(usage, "completion_tokens_details.reasoning_tokens", 120)
			require.NoError(t, err)
		}
		return nativeReply("text/event-stream", reasoning+chunk(`"choices":[{"delta":{"content":"OK"},"finish_reason":null}]`)+
			chunk(`"choices":[{"delta":{},"finish_reason":"stop"}]`)+chunk(`"choices":[],"usage":`+usage)+"data: [DONE]\n\n", 200), nil
	}}
	body := fmt.Sprintf(`{"model":%q,"stream":%t,"messages":[{"role":"user","content":"hello"}],"max_completion_tokens":256,"prompt_cache_key":"shared"}`, p.id, stream)
	if thinking != "" {
		var err error
		body, err = sjson.Set(body, "thinking.type", thinking)
		require.NoError(t, err)
		body, err = sjson.SetRaw(body, "tools", `[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]`)
		require.NoError(t, err)
	}
	w := f.request("POST", wbChat, body, 200)
	require.Contains(t, w.Body.String(), "OK")
	if stream {
		require.Contains(t, w.Body.String(), "[DONE]")
		require.NotContains(t, w.Body.String(), "prompt_tokens")
		if thinking == "enabled" {
			require.Contains(t, w.Body.String(), "reasoning_content")
		}
	}
	require.Equal(t, 1, calls)
	require.Equal(t, p.debit, f.scalar("SELECT captured_units FROM ob_reservations WHERE request_id=$1 AND state='settled'", w.Header().Get("x-request-id")))
}
