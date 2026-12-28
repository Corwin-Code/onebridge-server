//go:build integration

package clientbridge

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
)

const (
	nativeClaude = `{"model":"native-claude","messages":[{"role":"user","content":"hi"}],"max_tokens":1024}`
	nativeGPT    = `{"model":"native-gpt","input":"hi","client_metadata":{"session":"s1"},"store":true}`
)

// nativeFixture lists two models for the native path, one per protocol, each
// with its own retail group. The given accounts get a row in
// ob_native_accounts, which says nothing until it marks the account ungated:
// the path serves every account.
func nativeFixture(t *testing.T, s *Store, users ...int64) {
	t.Helper()
	_, err := s.db.Exec(`INSERT INTO groups(id,platform) VALUES (901,'anthropic'),(902,'openai');
 INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version) VALUES
 ('native-claude','messages','{claude_code}',1,0,2,true,1),('native-gpt','responses','{codex_cli}',1,0,2,true,1),('prepaid-only','messages','{claude_code}',1,0,2,true,1),
 ('native-both','messages / responses','{claude_code,codex_cli}',1,0,2,true,1);
 INSERT INTO ob_native_routes(model_id,group_id) VALUES ('native-claude',901),('native-gpt',902),('native-both',901)`)
	require.NoError(t, err)
	for _, user := range users {
		_, err = s.db.Exec(`INSERT INTO ob_native_accounts(user_id) VALUES ($1)`, user)
		require.NoError(t, err)
	}
}

func identity(user int64, d BoundDevice) DeviceIdentity {
	return DeviceIdentity{User: user, ID: d.ID, Tool: d.Tool}
}

const (
	minimumUnits = UnitsPerYuan
	unpaidOutput = 16000
)

var limits = NativeLimits{Minimum: minimumUnits, UnpaidOutput: unpaidOutput, Gate: strictGate()}

func TestNativeAdmissionRouting(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	seedFunds(t, s, 2, 0, 5*UnitsPerYuan)
	nativeFixture(t, s, 1)
	claude, codex := testDevice(t, s, 1, "claude_code"), testDevice(t, s, 1, "codex_cli")
	outsider := testDevice(t, s, 2, "claude_code")

	a, err := s.AdmitNative(ctx, identity(1, claude), "messages", []byte(nativeClaude), limits)
	require.NoError(t, err)
	require.NotNil(t, a)
	require.Equal(t, "native-claude", a.Model)
	require.EqualValues(t, 901, a.GroupID)
	require.EqualValues(t, 5*UnitsPerYuan, a.Balance)
	require.False(t, a.Paying)
	require.JSONEq(t, nativeClaude, string(a.Body))

	// Responses are never stored at the supplier, and the client's own
	// diagnostics are not sent on.
	b, err := s.AdmitNative(ctx, identity(1, codex), "responses", []byte(nativeGPT), limits)
	require.NoError(t, err)
	require.NotNil(t, b)
	require.EqualValues(t, 902, b.GroupID)
	require.JSONEq(t, `{"model":"native-gpt","input":"hi","store":false}`, string(b.Body))
	require.NotEqual(t, a.KeyID, b.KeyID)

	// A model offered to both tools is served to each on its own protocol,
	// from the one group the model is routed to.
	for _, tc := range []struct {
		d        BoundDevice
		protocol string
		body     string
	}{{claude, "messages", `{"model":"native-both","messages":[],"max_tokens":8}`}, {codex, "responses", `{"model":"native-both","input":"hi"}`}} {
		both, err := s.AdmitNative(ctx, identity(1, tc.d), tc.protocol, []byte(tc.body), limits)
		require.NoError(t, err)
		require.NotNil(t, both, tc.protocol)
		require.EqualValues(t, 901, both.GroupID)
	}

	// An account needs no row in ob_native_accounts to be served.
	other, err := s.AdmitNative(ctx, identity(2, outsider), "messages", []byte(nativeClaude), limits)
	require.NoError(t, err)
	require.NotNil(t, other)
	require.EqualValues(t, 901, other.GroupID)
	require.False(t, other.Ungated)
	_, err = s.AdmitNative(ctx, identity(2, outsider), "messages", []byte(`{not json`), limits)
	wantFault(t, err, "invalid_request")

	// The prepaid path keeps what is not a request of the two tools on their
	// own protocols.
	stays := func(name string, d DeviceIdentity, protocol, body string) {
		t.Helper()
		got, err := s.AdmitNative(ctx, d, protocol, []byte(body), limits)
		require.NoError(t, err, name)
		require.Nil(t, got, name)
	}
	stays("tool on the wrong protocol", identity(1, claude), "responses", nativeGPT)
	stays("workbuddy", DeviceIdentity{User: 1, ID: codex.ID, Tool: "workbuddy"}, "responses", nativeGPT)

	// A model the path does not list has nowhere else to go. It is refused,
	// and the hand-set prices of its catalog entry serve nobody.
	unlisted := func(name string, d DeviceIdentity, protocol, body string) {
		t.Helper()
		got, err := s.AdmitNative(ctx, d, protocol, []byte(body), limits)
		require.Nil(t, got, name)
		var f *Fault
		require.ErrorAs(t, err, &f, name)
		require.Equal(t, 503, f.Status, name)
		require.Equal(t, "route_unavailable", f.Reason, name)
	}
	unlisted("model without a native route", identity(1, claude), "messages", `{"model":"prepaid-only","messages":[],"max_tokens":8}`)
	unlisted("model not in the catalog", identity(1, claude), "messages", `{"model":"unknown","messages":[],"max_tokens":8}`)
	unlisted("model of the other tool", identity(1, claude), "messages", `{"model":"native-gpt","messages":[],"max_tokens":8}`)
	unlisted("model of the other tool", identity(1, codex), "responses", `{"model":"native-claude","input":"hi"}`)

	// Each condition alone takes the model off the path, and restoring it
	// brings the model back.
	for _, tc := range []struct{ name, change, restore string }{
		{"unpublished", `UPDATE public_pricing_catalog SET is_public=false WHERE model_id='native-claude'`, `UPDATE public_pricing_catalog SET is_public=true WHERE model_id='native-claude'`},
		{"retired", `UPDATE public_pricing_catalog SET deleted_at=now() WHERE model_id='native-claude'`, `UPDATE public_pricing_catalog SET deleted_at=NULL WHERE model_id='native-claude'`},
		{"tool not offered", `UPDATE public_pricing_catalog SET tools='{codex_cli}' WHERE model_id='native-claude'`, `UPDATE public_pricing_catalog SET tools='{claude_code}' WHERE model_id='native-claude'`},
		{"group disabled", `UPDATE groups SET status='inactive' WHERE id=901`, `UPDATE groups SET status='active' WHERE id=901`},
		{"group deleted", `UPDATE groups SET deleted_at=now() WHERE id=901`, `UPDATE groups SET deleted_at=NULL WHERE id=901`},
		{"subscription group", `UPDATE groups SET subscription_type='subscription' WHERE id=901`, `UPDATE groups SET subscription_type='standard' WHERE id=901`},
		{"route removed", `DELETE FROM ob_native_routes WHERE model_id='native-claude'`, `INSERT INTO ob_native_routes(model_id,group_id) VALUES ('native-claude',901)`},
	} {
		_, err = s.db.Exec(tc.change)
		require.NoError(t, err, tc.name)
		unlisted(tc.name, identity(1, claude), "messages", nativeClaude)
		_, err = s.db.Exec(tc.restore)
		require.NoError(t, err, tc.name)
		back, err := s.AdmitNative(ctx, identity(1, claude), "messages", []byte(nativeClaude), limits)
		require.NoError(t, err, tc.name)
		require.NotNil(t, back, tc.name)
		require.Equal(t, a.KeyID, back.KeyID, tc.name)
	}

	// A binding that is gone by now is not served.
	_, err = s.AdmitNative(ctx, DeviceIdentity{User: 1, ID: uuid.NewString(), Tool: "claude_code"}, "messages", []byte(nativeClaude), limits)
	wantFault(t, err, "invalid_device_key")
	_, err = s.AdmitNative(ctx, DeviceIdentity{User: 2, ID: claude.ID, Tool: "claude_code"}, "messages", []byte(nativeClaude), limits)
	wantFault(t, err, "invalid_device_key")
}

// WorkBuddy speaks chat completions. A model listed for the native path is
// served there to its devices, and one that is not listed yet stays on the
// prepaid path, so the models of the tool move over one at a time.
func TestNativeAdmissionServesWorkBuddy(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	nativeFixture(t, s)
	_, err := s.db.Exec(`INSERT INTO groups(id,platform) VALUES (903,'openai');
 INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version) VALUES
 ('native-chat','chat/completions','{workbuddy}',1,0,2,true,1),('prepaid-chat','chat/completions','{workbuddy}',1,0,2,true,1);
 UPDATE public_pricing_catalog SET tools='{codex_cli,workbuddy}' WHERE model_id='native-gpt';
 INSERT INTO ob_native_routes(model_id,group_id) VALUES ('native-chat',903)`)
	require.NoError(t, err)
	buddy, codex := testDevice(t, s, 1, "workbuddy"), testDevice(t, s, 1, "codex_cli")
	chat := func(model, rest string) string {
		return `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]` + rest + `}`
	}

	// The body goes on as it came. An account that has never paid keeps the
	// output limit it asked for, or none, as on the responses protocol.
	plain := chat("native-chat", `,"stream":true`)
	a, err := s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(plain), limits)
	require.NoError(t, err)
	require.NotNil(t, a)
	require.Equal(t, "native-chat", a.Model)
	require.EqualValues(t, 903, a.GroupID)
	require.EqualValues(t, 5*UnitsPerYuan, a.Balance)
	require.False(t, a.Paying)
	require.Equal(t, plain, string(a.Body))
	capped := chat("native-chat", `,"max_completion_tokens":64000,"max_tokens":64000`)
	a, err = s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(capped), limits)
	require.NoError(t, err)
	require.Equal(t, capped, string(a.Body))

	// A completion is not stored at the supplier. The field is written only
	// where the client sent it.
	a, err = s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(chat("native-chat", `,"store":true,"metadata":{"k":"v"}`)), limits)
	require.NoError(t, err)
	require.JSONEq(t, chat("native-chat", `,"store":false,"metadata":{"k":"v"}`), string(a.Body))

	// A model offered to Codex and to WorkBuddy is served to each on its own
	// protocol, from the one group the model is routed to.
	b, err := s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(chat("native-gpt", ``)), limits)
	require.NoError(t, err)
	require.NotNil(t, b)
	require.EqualValues(t, 902, b.GroupID)
	require.Equal(t, a.KeyID, b.KeyID)
	c, err := s.AdmitNative(ctx, identity(1, codex), "responses", []byte(nativeGPT), limits)
	require.NoError(t, err)
	require.NotNil(t, c)
	require.EqualValues(t, 902, c.GroupID)
	require.NotEqual(t, b.KeyID, c.KeyID)

	// The gate reads a chat request by the lists of its own protocol.
	_, err = s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(chat("native-chat", `,"web_search_options":{}`)), limits)
	wantFault(t, err, "unsupported_feature")
	_, err = s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(chat("native-chat", `,"Store":true`)), limits)
	wantFault(t, err, "ambiguous_request")
	_, err = s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(`{"messages":[]}`), limits)
	wantFault(t, err, "invalid_model")

	// The prepaid path keeps a model that is not listed here, and a request of
	// a tool on a protocol that is not its own.
	stays := func(name string, d DeviceIdentity, protocol, body string) {
		t.Helper()
		got, err := s.AdmitNative(ctx, d, protocol, []byte(body), limits)
		require.NoError(t, err, name)
		require.Nil(t, got, name)
	}
	stays("model without a native route", identity(1, buddy), "chat", chat("prepaid-chat", ``))
	stays("model not in the catalog", identity(1, buddy), "chat", chat("unknown", ``))
	stays("model of another tool", identity(1, buddy), "chat", chat("native-claude", ``))
	stays("workbuddy on responses", identity(1, buddy), "responses", nativeGPT)
	stays("codex on chat", identity(1, codex), "chat", plain)
	for _, tc := range []struct{ name, change, restore string }{
		{"tool not offered", `UPDATE public_pricing_catalog SET tools='{codex_cli}' WHERE model_id='native-chat'`, `UPDATE public_pricing_catalog SET tools='{workbuddy}' WHERE model_id='native-chat'`},
		{"group disabled", `UPDATE groups SET status='inactive' WHERE id=903`, `UPDATE groups SET status='active' WHERE id=903`},
		{"route removed", `DELETE FROM ob_native_routes WHERE model_id='native-chat'`, `INSERT INTO ob_native_routes(model_id,group_id) VALUES ('native-chat',903)`},
	} {
		_, err = s.db.Exec(tc.change)
		require.NoError(t, err, tc.name)
		stays(tc.name, identity(1, buddy), "chat", plain)
		_, err = s.db.Exec(tc.restore)
		require.NoError(t, err, tc.name)
		back, err := s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(plain), limits)
		require.NoError(t, err, tc.name)
		require.NotNil(t, back, tc.name)
	}

	// A debt stops the next request here as it does for the other tools.
	_, err = s.db.Exec(`UPDATE ob_wallets SET available_grant=$1 WHERE user_id=1`, minimumUnits-1)
	require.NoError(t, err)
	_, err = s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(plain), limits)
	wantFault(t, err, "insufficient_budget")
}

// An account that was granted an exclusive group listed for a model is served
// the model from that group. Every other account is served from the retail
// group, or not at all where the model has none. The grant and the mark are
// the gateway's own, so withdrawing either in the admin console is enough.
func TestNativeAdmissionServesExclusiveGroups(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	seedFunds(t, s, 2, 0, 5*UnitsPerYuan)
	nativeFixture(t, s)
	_, err := s.db.Exec(`INSERT INTO groups(id,platform,is_exclusive) VALUES (911,'openai',true),(912,'openai',true),(913,'anthropic',false);
 INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version) VALUES
 ('own-only','responses','{codex_cli,workbuddy}',1,0,2,true,1);
 INSERT INTO ob_native_exclusive_routes(model_id,group_id) VALUES ('native-gpt',911),('own-only',911);
 INSERT INTO user_allowed_groups(group_id,user_id) VALUES (911,1)`)
	require.NoError(t, err)
	mine, theirs := testDevice(t, s, 1, "codex_cli"), testDevice(t, s, 2, "codex_cli")
	const ownOnly = `{"model":"own-only","input":"hi"}`
	group := func(name string, user int64, d BoundDevice, body string) int64 {
		t.Helper()
		got, err := s.AdmitNative(ctx, identity(user, d), "responses", []byte(body), limits)
		require.NoError(t, err, name)
		require.NotNil(t, got, name)
		return got.GroupID
	}
	refused := func(name string, user int64, d BoundDevice, body string) {
		t.Helper()
		got, err := s.AdmitNative(ctx, identity(user, d), "responses", []byte(body), limits)
		require.Nil(t, got, name)
		var f *Fault
		require.ErrorAs(t, err, &f, name)
		require.Equal(t, 503, f.Status, name)
		require.Equal(t, "route_unavailable", f.Reason, name)
	}
	routes := func(user int64) map[string]int64 {
		t.Helper()
		got, err := s.NativeRoutes(ctx, user)
		require.NoError(t, err)
		return got
	}
	retail := map[string]int64{"native-claude": 901, "native-gpt": 902, "native-both": 901}

	require.EqualValues(t, 911, group("own group", 1, mine, nativeGPT))
	require.EqualValues(t, 902, group("retail group", 2, theirs, nativeGPT))
	// A model with no retail group is served to the accounts of its exclusive
	// groups alone.
	require.EqualValues(t, 911, group("model of the group alone", 1, mine, ownOnly))
	refused("model of a group the account was not granted", 2, theirs, ownOnly)
	// The reads list for an account what admission serves it, and for nobody
	// in particular what every account is served.
	require.Equal(t, map[string]int64{"native-claude": 901, "native-gpt": 911, "native-both": 901, "own-only": 911}, routes(1))
	require.Equal(t, retail, routes(2))
	require.Equal(t, retail, routes(0))

	// WorkBuddy is served from the group on its own protocol. An account
	// without the grant is left to the prepaid path, as for any model that is
	// not listed for it.
	buddy, other := testDevice(t, s, 1, "workbuddy"), testDevice(t, s, 2, "workbuddy")
	const chat = `{"model":"own-only","messages":[{"role":"user","content":"hi"}]}`
	a, err := s.AdmitNative(ctx, identity(1, buddy), "chat", []byte(chat), limits)
	require.NoError(t, err)
	require.NotNil(t, a)
	require.EqualValues(t, 911, a.GroupID)
	a, err = s.AdmitNative(ctx, identity(2, other), "chat", []byte(chat), limits)
	require.NoError(t, err)
	require.Nil(t, a)

	// Each condition alone takes the account off the group: it is served from
	// the retail group again, and the model that has none is refused.
	// Restoring the condition brings the group back.
	for _, tc := range []struct{ name, change, restore string }{
		{"grant withdrawn", `DELETE FROM user_allowed_groups WHERE group_id=911 AND user_id=1`, `INSERT INTO user_allowed_groups(group_id,user_id) VALUES (911,1)`},
		{"group opened to everybody", `UPDATE groups SET is_exclusive=false WHERE id=911`, `UPDATE groups SET is_exclusive=true WHERE id=911`},
		{"group disabled", `UPDATE groups SET status='inactive' WHERE id=911`, `UPDATE groups SET status='active' WHERE id=911`},
		{"group deleted", `UPDATE groups SET deleted_at=now() WHERE id=911`, `UPDATE groups SET deleted_at=NULL WHERE id=911`},
		{"subscription group", `UPDATE groups SET subscription_type='subscription' WHERE id=911`, `UPDATE groups SET subscription_type='standard' WHERE id=911`},
		{"routes removed", `DELETE FROM ob_native_exclusive_routes WHERE group_id=911`, `INSERT INTO ob_native_exclusive_routes(model_id,group_id) VALUES ('native-gpt',911),('own-only',911)`},
	} {
		_, err = s.db.Exec(tc.change)
		require.NoError(t, err, tc.name)
		require.EqualValues(t, 902, group(tc.name, 1, mine, nativeGPT), tc.name)
		refused(tc.name, 1, mine, ownOnly)
		require.Equal(t, retail, routes(1), tc.name)
		_, err = s.db.Exec(tc.restore)
		require.NoError(t, err, tc.name)
		require.EqualValues(t, 911, group(tc.name, 1, mine, nativeGPT), tc.name)
		require.EqualValues(t, 911, group(tc.name, 1, mine, ownOnly), tc.name)
	}
	// The model is still one of the catalog, offered to the tool.
	for _, tc := range []struct{ name, change, restore string }{
		{"unpublished", `UPDATE public_pricing_catalog SET is_public=false WHERE model_id='own-only'`, `UPDATE public_pricing_catalog SET is_public=true WHERE model_id='own-only'`},
		{"tool not offered", `UPDATE public_pricing_catalog SET tools='{workbuddy}' WHERE model_id='own-only'`, `UPDATE public_pricing_catalog SET tools='{codex_cli,workbuddy}' WHERE model_id='own-only'`},
	} {
		_, err = s.db.Exec(tc.change)
		require.NoError(t, err, tc.name)
		refused(tc.name, 1, mine, ownOnly)
		_, err = s.db.Exec(tc.restore)
		require.NoError(t, err, tc.name)
	}

	// A grant counts for the models its group is listed for and no others.
	_, err = s.db.Exec(`INSERT INTO user_allowed_groups(group_id,user_id) VALUES (912,2)`)
	require.NoError(t, err)
	require.EqualValues(t, 902, group("group not listed for the model", 2, theirs, nativeGPT))
	refused("group not listed for the model", 2, theirs, ownOnly)
	_, err = s.db.Exec(`INSERT INTO ob_native_exclusive_routes(model_id,group_id) VALUES ('native-gpt',912)`)
	require.NoError(t, err)
	require.EqualValues(t, 912, group("group listed for the model", 2, theirs, nativeGPT))
	require.EqualValues(t, 911, group("the group of another account", 1, mine, nativeGPT))
	// An account granted two groups for one model is always served from the
	// same one.
	_, err = s.db.Exec(`INSERT INTO user_allowed_groups(group_id,user_id) VALUES (911,2)`)
	require.NoError(t, err)
	for range 3 {
		require.EqualValues(t, 911, group("two groups for one model", 2, theirs, nativeGPT))
	}
	require.EqualValues(t, 911, routes(2)["native-gpt"])

	// A group that is not exclusive serves nobody from this list, granted or
	// not: opening a group to everybody is said in ob_native_routes.
	_, err = s.db.Exec(`INSERT INTO ob_native_exclusive_routes(model_id,group_id) VALUES ('native-claude',913);
 INSERT INTO user_allowed_groups(group_id,user_id) VALUES (913,1)`)
	require.NoError(t, err)
	claude := testDevice(t, s, 1, "claude_code")
	b, err := s.AdmitNative(ctx, identity(1, claude), "messages", []byte(nativeClaude), limits)
	require.NoError(t, err)
	require.NotNil(t, b)
	require.EqualValues(t, 901, b.GroupID)
}

// The request is held to the rules of the prepaid path, with the same faults.
// The native path has a gate of its own. A body it cannot read is refused as
// before, and so is what the gateway would not charge for. The rest of what
// the prepaid path turns away is served.
// An account marked ungated is served what the gate holds against a request,
// and the admission says what that was. The rest of the path applies to it as
// to any account.
func TestNativeAdmissionLetsAnUngatedAccountThrough(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	seedFunds(t, s, 2, 0, 5*UnitsPerYuan)
	seedFunds(t, s, 3, 0, minimumUnits-1)
	nativeFixture(t, s, 1, 2, 3)
	onebridgefixture.PublishFixture(t, s.db, "fixture")
	_, err := s.db.Exec(`UPDATE ob_native_accounts SET ungated=true WHERE user_id IN (1,3)`)
	require.NoError(t, err)
	claude, codex := testDevice(t, s, 1, "claude_code"), testDevice(t, s, 1, "codex_cli")

	const searching = `{"model":"native-claude","messages":[],"max_tokens":128000,"tools":[{"type":"web_search_20260318","name":"web_search"}]}`
	for _, tc := range []struct {
		d              BoundDevice
		protocol, body string
		refused        string
	}{
		{claude, "messages", searching, "tool type web_search_20260318 is not available"},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"mcp_servers":[{"type":"url","url":"https://mcp.invalid"}],"speed":"fast"}`, "field mcp_servers is not available"},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"compaction":{"type":"summarize"}}`, "field compaction is not available"},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"inference_geo":"us"}`, "inference_geo us is not available"},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"context_management":{"edits":[{"type":"compact_20260112"}]}}`, "context edit compact_20260112 is not available"},
		// What the gate cannot read is the supplier's to refuse.
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"speed":7}`, "invalid_request"},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"thinking":{"type":"enabled","budget_tokens":"many"}}`, "invalid_thinking"},
		// A request the gate has nothing against is marked all the same.
		{claude, "messages", nativeClaude, ""},
		{codex, "responses", `{"model":"native-gpt","input":[{"type":"item_reference","id":"msg_1"}],"previous_response_id":"resp_1","tools":[{"type":"web_search"},{"type":"code_interpreter","container":{"type":"auto"}}]}`, "field previous_response_id is not available"},
		{codex, "responses", `{"model":"native-gpt","input":"hi","service_tier":"priority"}`, "service_tier priority is not available"},
		{codex, "responses", nativeGPT, ""},
	} {
		got, err := s.AdmitNative(ctx, identity(1, tc.d), tc.protocol, []byte(tc.body), limits)
		require.NoError(t, err, tc.body)
		require.NotNil(t, got, tc.body)
		require.True(t, got.Ungated, tc.body)
		require.Equal(t, tc.refused, got.Refused, tc.body)
	}

	// The account has never paid, so its output limit is lowered as for any
	// other, and what it asked for besides goes on unchanged.
	got, err := s.AdmitNative(ctx, identity(1, claude), "messages", []byte(searching), limits)
	require.NoError(t, err)
	require.False(t, got.Paying)
	require.JSONEq(t, `{"model":"native-claude","messages":[],"max_tokens":16000,"tools":[{"type":"web_search_20260318","name":"web_search"}]}`, string(got.Body))
	// Nothing is stored at the supplier and the client's own labels stay here.
	got, err = s.AdmitNative(ctx, identity(1, codex), "responses",
		[]byte(`{"model":"native-gpt","input":"hi","store":true,"client_metadata":{"session":"s1"},"background":true}`), limits)
	require.NoError(t, err)
	require.Equal(t, "field background is not available", got.Refused)
	require.JSONEq(t, `{"model":"native-gpt","input":"hi","store":false,"background":true}`, string(got.Body))
	// Counting tokens is judged by no gate, for this account as for others.
	got, err = s.AdmitNative(ctx, identity(1, claude), "messages", []byte(searching), NativeLimits{Minimum: minimumUnits, UnpaidOutput: unpaidOutput, Counting: true, Gate: strictGate()})
	require.NoError(t, err)
	require.True(t, got.Ungated)
	require.Empty(t, got.Refused)
	require.Equal(t, searching, string(got.Body))

	// A request that reads two ways is refused, with or without something the
	// gate would let through for this account.
	for _, body := range []string{
		`{"model":"native-claude","messages":[],"max_tokens":8,"Max_Tokens":128000}`,
		`{"model":"native-claude","messages":[],"max_tokens":8,"mcp_servers":[],"Stream":true}`,
		`{"model":"native-claude","messages":[],"max_tokens":8,"tools":[{"name":"a","type":"custom","Type":"web_search_20260318"}]}`,
		`{"model":"native-claude","model":"native-gpt","messages":[],"max_tokens":8}`,
	} {
		got, err := s.AdmitNative(ctx, identity(1, claude), "messages", []byte(body), limits)
		require.Nil(t, got, body)
		wantFault(t, err, "ambiguous_request")
	}
	got, err = s.AdmitNative(ctx, identity(1, codex), "responses", []byte(`{"model":"native-gpt","input":"hi","Store":true}`), limits)
	require.Nil(t, got)
	wantFault(t, err, "ambiguous_request")

	// The minimum balance holds.
	got, err = s.AdmitNative(ctx, identity(3, testDevice(t, s, 3, "claude_code")), "messages", []byte(searching), limits)
	require.Nil(t, got)
	wantFault(t, err, "insufficient_budget")
	// And an account without the mark is judged by the gate.
	got, err = s.AdmitNative(ctx, identity(2, testDevice(t, s, 2, "claude_code")), "messages", []byte(searching), limits)
	require.Nil(t, got)
	wantFault(t, err, "unsupported_feature")
	got, err = s.AdmitNative(ctx, identity(2, testDevice(t, s, 2, "codex_cli")), "responses", []byte(nativeGPT), limits)
	require.NoError(t, err)
	require.False(t, got.Ungated)

	// A gate has to be given: without one the path would refuse nothing.
	_, err = s.AdmitNative(ctx, identity(1, claude), "messages", []byte(nativeClaude), NativeLimits{Minimum: minimumUnits})
	require.ErrorContains(t, err, "no gate")
}

// What the supplier said of an ungated request is kept as it came.
func TestRecordUngated(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	const reported = `{"stream":true,"usage":{"input_tokens":10,"output_tokens":20,"server_tool_use":{"web_search_requests":2}},"parts":{"server_tool_use":2,"text":1}}`
	require.NoError(t, s.RecordUngated(ctx, UngatedRequest{User: 1, Protocol: "messages", Model: "native-claude",
		Refused: "tool type web_search_20260318 is not available", Status: 200, Reported: []byte(reported)}))
	require.NoError(t, s.RecordUngated(ctx, UngatedRequest{User: 1, Protocol: "responses", Model: "native-gpt", Status: 502, Reported: []byte(`{}`)}))

	rows, err := s.db.Query(`SELECT protocol,model,refused,status,reported,created_at>now()-interval '1 minute' FROM ob_native_ungated_requests WHERE user_id=1 ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	type row struct {
		protocol, model string
		refused         sql.NullString
		status          int
		reported        []byte
		recent          bool
	}
	var got []row
	for rows.Next() {
		var r row
		require.NoError(t, rows.Scan(&r.protocol, &r.model, &r.refused, &r.status, &r.reported, &r.recent))
		got = append(got, r)
	}
	require.NoError(t, rows.Err())
	require.Len(t, got, 2)
	require.Equal(t, "messages", got[0].protocol)
	require.Equal(t, "native-claude", got[0].model)
	require.Equal(t, "tool type web_search_20260318 is not available", got[0].refused.String)
	require.Equal(t, 200, got[0].status)
	require.JSONEq(t, reported, string(got[0].reported))
	require.True(t, got[0].recent)
	// A request the gate had nothing against has no refusal.
	require.False(t, got[1].refused.Valid)
	require.Equal(t, 502, got[1].status)

	// The searches of a day are read straight from what was kept.
	var searches int
	require.NoError(t, s.db.QueryRow(`SELECT COALESCE(sum((reported#>>'{usage,server_tool_use,web_search_requests}')::int),0) FROM ob_native_ungated_requests`).Scan(&searches))
	require.Equal(t, 2, searches)

	// A row belongs to a wallet, and to one of the protocols the path speaks.
	require.Error(t, s.RecordUngated(ctx, UngatedRequest{User: 404, Protocol: "messages", Model: "m", Status: 200, Reported: []byte(`{}`)}))
	require.Error(t, s.RecordUngated(ctx, UngatedRequest{User: 1, Protocol: "embeddings", Model: "m", Status: 200, Reported: []byte(`{}`)}))
	require.NoError(t, s.RecordUngated(ctx, UngatedRequest{User: 1, Protocol: "chat", Model: "m", Status: 200, Reported: []byte(`{}`)}))
}

func TestNativeAdmissionAppliesItsOwnGate(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	nativeFixture(t, s, 1)
	onebridgefixture.PublishFixture(t, s.db, "fixture")
	claude, codex := testDevice(t, s, 1, "claude_code"), testDevice(t, s, 1, "codex_cli")
	refused := func(d BoundDevice, protocol, body string) *Fault {
		t.Helper()
		got, err := s.AdmitNative(ctx, identity(1, d), protocol, []byte(body), limits)
		require.Nil(t, got, body)
		var f *Fault
		require.ErrorAs(t, err, &f, body)
		require.Equal(t, 422, f.Status, body)
		return f
	}
	for body, reason := range map[string]string{
		`{not json`: "invalid_request",
		`{"model":"native-claude","model":"other","messages":[],"max_tokens":8}`:                                      "ambiguous_request",
		`{"model":"native-claude","messages":[],"tools":[{"name":"a","type":"custom","type":"web_search_20250305"}]}`: "ambiguous_request",
		`{"messages":[],"max_tokens":8}`:                                        "invalid_model",
		`{"model":"native-claude","stream":"yes","messages":[],"max_tokens":8}`: "invalid_request",
	} {
		require.Equal(t, reason, refused(claude, "messages", body).Reason, body)
	}
	for _, tc := range []struct {
		d              BoundDevice
		protocol, body string
		detail         string
	}{
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"mcp_servers":[]}`, "field mcp_servers is not available"},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"tools":[{"type":"web_search_20250305","name":"web_search"}]}`, "tool type web_search_20250305 is not available"},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"context_management":{"edits":[{"type":"compact_20260112"}]}}`, "context edit compact_20260112 is not available"},
		{codex, "responses", `{"model":"native-gpt","input":"hi","previous_response_id":"resp_1"}`, "field previous_response_id is not available"},
		{codex, "responses", `{"model":"native-gpt","input":"hi","tools":[{"type":"web_search"}]}`, "tool type web_search is not available"},
		{codex, "responses", `{"model":"native-gpt","input":[{"type":"additional_tools","role":"developer","tools":[{"type":"image_generation"}]}]}`, "tool type image_generation is not available"},
	} {
		f := refused(tc.d, tc.protocol, tc.body)
		require.Equal(t, "unsupported_feature", f.Reason, tc.body)
		require.Equal(t, tc.detail, f.Detail, tc.body)
	}
	// A model the path does not list is refused for its route, whatever the
	// request asks for besides.
	for _, body := range []string{
		`{"model":"prepaid-only","messages":[],"max_tokens":8,"tools":[{"type":"web_search_20250305","name":"web_search"}]}`,
		`{"model":"prepaid-only","messages":[],"max_tokens":8,"mcp_servers":[]}`,
	} {
		got, err := s.AdmitNative(ctx, identity(1, claude), "messages", []byte(body), limits)
		require.Nil(t, got, body)
		wantFault(t, err, "route_unavailable")
	}
	// Nothing was written for a refused request.
	var keys int
	require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM ob_device_bindings WHERE api_key_id IS NOT NULL OR last_used_at IS NOT NULL`).Scan(&keys))
	require.Zero(t, keys)

	// These are served here. The prepaid path, which Codex keeps on a private
	// route, has no rule for them, and never serves Claude Code.
	for _, tc := range []struct {
		d              BoundDevice
		protocol, body string
	}{
		{claude, "messages", `{"model":"native-claude","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AA=="}}]}],"max_tokens":8}`},
		{claude, "messages", `{"model":"native-claude","messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"AA=="}}]}],"max_tokens":8}`},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"all"}]}}`},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"tools":[{"type":"tool_search_tool_regex_20251119","name":"tool_search_tool_regex"},{"name":"a","input_schema":{},"defer_loading":true}]}`},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"thinking":{"type":"some_future_mode"}}`},
		{claude, "messages", `{"model":"native-claude","messages":[],"max_tokens":8,"some_future_field":true}`},
		{codex, "responses", `{"model":"native-gpt","input":"hi","client_metadata":{"a":1}}`},
		{codex, "responses", `{"model":"native-gpt","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`},
		{codex, "responses", `{"model":"native-gpt","input":"hi","tools":[{"type":"custom","name":"apply_patch"}]}`},
		{codex, "responses", `{"model":"native-gpt","input":"hi","some_future_field":true}`},
	} {
		got, err := s.AdmitNative(ctx, identity(1, tc.d), tc.protocol, []byte(tc.body), limits)
		require.NoError(t, err, tc.body)
		require.NotNil(t, got, tc.body)
		_, err = s.PrepareNative(ctx, identity(1, tc.d), []byte(tc.body))
		if tc.d.Tool == "codex_cli" {
			wantFault(t, err, "unsupported_budget_profile")
		} else {
			wantFault(t, err, "wrong_device_tool")
		}
	}

	// What the two tools send by default is served as it comes, apart from
	// the rewrites this path makes.
	body, err := sjson.Set(claudeCodeRequest, "model", "native-claude")
	require.NoError(t, err)
	got, err := s.AdmitNative(ctx, identity(1, claude), "messages", []byte(body), limits)
	require.NoError(t, err)
	want, err := sjson.Set(body, "max_tokens", unpaidOutput)
	require.NoError(t, err)
	require.JSONEq(t, want, string(got.Body))

	body, err = sjson.Set(codexRequest, "model", "native-gpt")
	require.NoError(t, err)
	got, err = s.AdmitNative(ctx, identity(1, codex), "responses", []byte(body), limits)
	require.NoError(t, err)
	want, err = sjson.Delete(body, "client_metadata")
	require.NoError(t, err)
	require.JSONEq(t, want, string(got.Body))
	require.Equal(t, gjson.Get(body, "input").Raw, gjson.GetBytes(got.Body, "input").Raw)
}

// A count_tokens request is admitted by the rules of a messages request and
// handed on as it came: nothing is generated, so there is no output to limit
// and no feature to charge for.
func TestNativeAdmissionCountsTokens(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	seedFunds(t, s, 2, 0, 5*UnitsPerYuan)
	nativeFixture(t, s, 1)
	onebridgefixture.PublishFixture(t, s.db, "fixture")
	claude, codex := testDevice(t, s, 1, "claude_code"), testDevice(t, s, 1, "codex_cli")
	counting := NativeLimits{Minimum: minimumUnits, UnpaidOutput: unpaidOutput, Counting: true, Gate: strictGate()}

	body := `{"model":"native-claude","max_tokens":128000,"tools":[{"type":"web_search_20250305","name":"web_search"}],"messages":[{"role":"user","content":"hi"}]}`
	got, err := s.AdmitNative(ctx, identity(1, claude), "messages", []byte(body), counting)
	require.NoError(t, err)
	require.Equal(t, body, string(got.Body))
	require.Equal(t, "native-claude", got.Model)
	require.EqualValues(t, 901, got.GroupID)
	require.NotZero(t, got.KeyID)
	require.False(t, got.Paying)

	// The same body is a request the gate refuses when it is to be answered.
	_, err = s.AdmitNative(ctx, identity(1, claude), "messages", []byte(body), limits)
	wantFault(t, err, "unsupported_feature")

	// A body that reads two ways is not handed on either.
	_, err = s.AdmitNative(ctx, identity(1, claude), "messages", []byte(`{"model":"native-claude","model":"other","messages":[]}`), counting)
	wantFault(t, err, "ambiguous_request")
	_, err = s.AdmitNative(ctx, identity(1, claude), "messages", []byte(`{"messages":[]}`), counting)
	wantFault(t, err, "invalid_model")

	// It is admitted where a messages request would be: for any account, on
	// a model the path lists, and from Claude Code alone.
	got, err = s.AdmitNative(ctx, identity(2, testDevice(t, s, 2, "claude_code")), "messages", []byte(`{"model":"native-claude","messages":[]}`), counting)
	require.NoError(t, err)
	require.NotNil(t, got)
	_, err = s.AdmitNative(ctx, identity(1, claude), "messages", []byte(`{"model":"prepaid-only","messages":[]}`), counting)
	wantFault(t, err, "route_unavailable")
	got, err = s.AdmitNative(ctx, identity(1, codex), "messages", []byte(`{"model":"native-both","messages":[]}`), counting)
	require.NoError(t, err)
	require.Nil(t, got)

	// An account that cannot start a request cannot count one.
	_, err = s.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_grant_delta) VALUES (1,'usage:1:most','usage',$1)`, -4*UnitsPerYuan-1)
	require.NoError(t, err)
	_, err = s.AdmitNative(ctx, identity(1, claude), "messages", []byte(body), counting)
	wantFault(t, err, "insufficient_budget")
}

// The balance that admits a request is paid plus grant. A debt counts against
// the grant, and nothing is held for the request.
func TestNativeAdmissionBalance(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 2*UnitsPerYuan, 3*UnitsPerYuan)
	nativeFixture(t, s, 1)
	d := identity(1, testDevice(t, s, 1, "claude_code"))
	spend := func(paid, grant int64) {
		t.Helper()
		_, err := s.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta,available_grant_delta) VALUES (1,$1,'usage',$2,$3)`,
			"usage:"+uuid.NewString(), -paid, -grant)
		require.NoError(t, err)
	}
	admit := func() (*NativeAdmission, error) {
		return s.AdmitNative(ctx, d, "messages", []byte(nativeClaude), limits)
	}

	a, err := admit()
	require.NoError(t, err)
	require.EqualValues(t, 5*UnitsPerYuan, a.Balance)
	var holds int
	require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM ob_reservations`).Scan(&holds))
	require.Zero(t, holds)

	spend(0, 3*UnitsPerYuan) // grant gone, ¥2.00 paid
	spend(UnitsPerYuan, 0)   // exactly the minimum
	a, err = admit()
	require.NoError(t, err)
	require.EqualValues(t, UnitsPerYuan, a.Balance)
	units, err := s.WalletBalance(ctx, 1)
	require.NoError(t, err)
	require.EqualValues(t, UnitsPerYuan, units)

	spend(1, 0) // one unit under
	_, err = admit()
	wantFault(t, err, "insufficient_budget")
	var f *Fault
	require.ErrorAs(t, err, &f)
	require.Equal(t, 402, f.Status)

	spend(4*UnitsPerYuan, 0) // deep in debt
	units, err = s.WalletBalance(ctx, 1)
	require.NoError(t, err)
	require.EqualValues(t, -3*UnitsPerYuan-1, units)
	_, err = admit()
	wantFault(t, err, "insufficient_budget")

	// A grant does not lift an account out of a larger debt.
	require.NoError(t, s.transaction(ctx, func(tx *sql.Tx) error { _, e := credit(ctx, tx, 1, "trial", "late-grant", 0, 3*UnitsPerYuan); return e }))
	_, err = admit()
	wantFault(t, err, "insufficient_budget")
	require.NoError(t, s.transaction(ctx, func(tx *sql.Tx) error { _, e := credit(ctx, tx, 1, "topup", "refill", 2*UnitsPerYuan, 0); return e }))
	a, err = admit()
	require.NoError(t, err)
	require.EqualValues(t, 2*UnitsPerYuan-1, a.Balance)

	// The account page has no negative amount to show.
	spend(9*UnitsPerYuan, 0)
	summary, err := s.Summary(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "0", summary.Available)
}

// An account counts as paying while it has paid in more than was refunded.
func TestNativeAdmissionPaying(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 10*UnitsPerYuan, 5*UnitsPerYuan)
	nativeFixture(t, s, 1)
	d := identity(1, testDevice(t, s, 1, "claude_code"))
	paying := func() bool {
		t.Helper()
		a, err := s.AdmitNative(ctx, d, "messages", []byte(nativeClaude), limits)
		require.NoError(t, err)
		require.NotNil(t, a)
		return a.Paying
	}
	_, err := s.db.Exec(`INSERT INTO ob_payment_channels(method,issuer,merchant_ref,provider_instance_id,enabled) VALUES ('alipay_qr','issuer','merchant',1,true);
 INSERT INTO ob_products(id,amount_fen,paid_units,enabled) VALUES ('p10',1000,1000000000,true)`)
	require.NoError(t, err)
	order := func(id string, user int64, state string) {
		t.Helper()
		_, err := s.db.Exec(`INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,amount_fen,paid_units,grant_units,state,expires_at)
 VALUES ($1,$2,$1,'p10','alipay_qr','issuer','merchant',1,1000,1000000000,0,$3,now()+interval '1 hour')`, id, user, state)
		require.NoError(t, err)
	}
	refund := func(order string, fen int64, state string) {
		t.Helper()
		_, err := s.db.Exec(`INSERT INTO ob_refunds(id,order_id,amount_fen,paid_units,state) VALUES ($1,$2,$3,0,$4)`, uuid.NewString(), order, fen, state)
		require.NoError(t, err)
	}

	// An opening balance, a grant or an unpaid order is not a payment.
	require.False(t, paying())
	order("waiting", 1, "waiting_confirmation")
	order("expired", 1, "expired")
	order("pending", 1, "paid_pending_credit")
	order("other-account", 2, "credited")
	require.False(t, paying())

	order("first", 1, "credited")
	require.True(t, paying())
	refund("first", 400, "succeeded")
	require.True(t, paying())
	refund("first", 600, "failed")
	require.True(t, paying())
	// A refund on its way out already counts.
	refund("first", 600, "reserved")
	require.False(t, paying())
	order("second", 1, "partially_refunded")
	require.True(t, paying())
	refund("second", 1000, "succeeded")
	require.False(t, paying())
}

// An account that has never paid is served with a lowered max_tokens. Once it
// has paid, its requests go on as the client wrote them. Responses keep the
// limit of the client, or none, either way.
func TestNativeAdmissionLimitsUnpaidOutput(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	nativeFixture(t, s, 1)
	claude, codex := identity(1, testDevice(t, s, 1, "claude_code")), identity(1, testDevice(t, s, 1, "codex_cli"))
	const messages, responses = `{"model":"native-claude",%s"messages":[{"role":"user","content":"hi"}]}`, `{"model":"native-gpt",%s"input":"hi"}`
	cases := []struct {
		name   string
		d      DeviceIdentity
		format string
		limit  string // as the client wrote it, with its trailing comma
		want   string // the limit an account that never paid is served with
	}{
		{"the most the model produces, as Claude Code asks", claude, messages, `"max_tokens":128000,`, "16000"},
		{"one over", claude, messages, `"max_tokens":16001,`, "16000"},
		{"at the limit", claude, messages, `"max_tokens":16000,`, "16000"},
		{"under the limit", claude, messages, `"max_tokens":4096,`, "4096"},
		{"zero", claude, messages, `"max_tokens":0,`, "16000"},
		{"not a number", claude, messages, `"max_tokens":"128000",`, "16000"},
		{"past any integer", claude, messages, `"max_tokens":1e30,`, "16000"},
		// The supplier reads this name as max_tokens, so it is lowered too.
		{"an escaped field name", claude, messages, `"max\u005ftokens":128000,`, "16000"},
		{"adaptive thinking", claude, messages, `"thinking":{"type":"adaptive"},"max_tokens":128000,`, "16000"},
		{"a thinking budget that fits", claude, messages, `"thinking":{"type":"enabled","budget_tokens":8000},"max_tokens":64000,`, "16000"},
		{"none, as Codex sends", codex, responses, ``, ""},
		{"over, on responses", codex, responses, `"max_output_tokens":64000,`, "64000"},
		{"under, on responses", codex, responses, `"max_output_tokens":512,`, "512"},
	}
	admit := func(d DeviceIdentity, body string) (*NativeAdmission, error) {
		protocol := "messages"
		if d.Tool == "codex_cli" {
			protocol = "responses"
		}
		return s.AdmitNative(ctx, d, protocol, []byte(body), limits)
	}
	field := func(d DeviceIdentity) string {
		if d.Tool == "codex_cli" {
			return "max_output_tokens"
		}
		return "max_tokens"
	}
	for _, tc := range cases {
		a, err := admit(tc.d, fmt.Sprintf(tc.format, tc.limit))
		require.NoError(t, err, tc.name)
		require.NotNil(t, a, tc.name)
		require.False(t, a.Paying, tc.name)
		require.Equal(t, tc.want, gjson.GetBytes(a.Body, field(tc.d)).Raw, tc.name)
	}
	// The limit is changed where it stands. Everything else, the order of the
	// fields included, reaches the supplier as the client sent it.
	a, err := admit(claude, fmt.Sprintf(messages, `"max_tokens":128000,`))
	require.NoError(t, err)
	require.Equal(t, fmt.Sprintf(messages, `"max_tokens":16000,`), string(a.Body))

	// A fixed thinking budget has to stay under max_tokens, so a request whose
	// budget the lowered limit cannot hold is refused here.
	const budgeted = `"thinking":{"type":"enabled","budget_tokens":16000},"max_tokens":64000,`
	got, err := admit(claude, fmt.Sprintf(messages, budgeted))
	require.Nil(t, got)
	wantFault(t, err, "unsupported_budget_profile")

	_, err = s.db.Exec(`INSERT INTO ob_payment_channels(method,issuer,merchant_ref,provider_instance_id,enabled) VALUES ('alipay_qr','issuer','merchant',1,true);
 INSERT INTO ob_products(id,amount_fen,paid_units,enabled) VALUES ('p10',1000,1000000000,true);
 INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,amount_fen,paid_units,grant_units,state,expires_at)
 VALUES ('first',1,'first','p10','alipay_qr','issuer','merchant',1,1000,1000000000,0,'credited',now()+interval '1 hour')`)
	require.NoError(t, err)
	for _, tc := range append(cases, struct {
		name   string
		d      DeviceIdentity
		format string
		limit  string
		want   string
	}{"a thinking budget over the limit of the unpaid", claude, messages, budgeted, ""}) {
		body := fmt.Sprintf(tc.format, tc.limit)
		a, err := admit(tc.d, body)
		require.NoError(t, err, tc.name)
		require.NotNil(t, a, tc.name)
		require.True(t, a.Paying, tc.name)
		require.Equal(t, gjson.Get(body, field(tc.d)).Raw, gjson.GetBytes(a.Body, field(tc.d)).Raw, tc.name)
	}
}

// Each binding gets one api_keys row, created once however many first requests
// race, and the row is not a credential.
func TestNativeKeyPerBinding(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	nativeFixture(t, s, 1)
	first, second := testDevice(t, s, 1, "claude_code"), testDevice(t, s, 1, "claude_code")

	const racers = 16
	ids := make(chan int64, racers)
	errs := make(chan error, racers)
	var wg sync.WaitGroup
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := s.AdmitNative(ctx, identity(1, first), "messages", []byte(nativeClaude), limits)
			if err != nil {
				errs <- err
				return
			}
			ids <- a.KeyID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var key int64
	for id := range ids {
		if key == 0 {
			key = id
		}
		require.Equal(t, key, id)
	}
	other, err := s.AdmitNative(ctx, identity(1, second), "messages", []byte(nativeClaude), limits)
	require.NoError(t, err)
	require.NotEqual(t, key, other.KeyID)

	var rows int
	var status, secret string
	var owner int64
	var group *int64
	require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM api_keys WHERE user_id=1`).Scan(&rows))
	require.Equal(t, 2, rows)
	require.NoError(t, s.db.QueryRow(`SELECT k.user_id,k.status,k.key,k.group_id FROM api_keys k JOIN ob_device_bindings b ON b.api_key_id=k.id WHERE b.id=$1`, first.ID).
		Scan(&owner, &status, &secret, &group))
	require.EqualValues(t, 1, owner)
	require.Equal(t, "disabled", status)
	require.Nil(t, group)
	require.Len(t, secret, len("ob-managed-")+48)
	require.NotContains(t, first.Key, secret[len("ob-managed-"):])
	// Still no gateway key the account could have made for itself.
	_, err = s.db.Exec(`INSERT INTO api_keys(user_id,key,name,status) VALUES (1,'sk-self','mine','active')`)
	require.Error(t, err)

	// A revoked binding gets no key and no admission of its own.
	revoked := testDevice(t, s, 1, "codex_cli")
	_, err = s.db.Exec(`UPDATE ob_device_bindings SET state='revoked',revoked_at=now() WHERE id=$1`, revoked.ID)
	require.NoError(t, err)
	_, err = s.nativeKey(ctx, identity(1, revoked))
	wantFault(t, err, "invalid_device_key")
	_, err = s.nativeKey(ctx, DeviceIdentity{User: 2, ID: first.ID, Tool: "claude_code"})
	wantFault(t, err, "invalid_device_key")

	// The device list shows the use.
	var used *time.Time
	require.NoError(t, s.db.QueryRow(`SELECT last_used_at FROM ob_device_bindings WHERE id=$1`, first.ID).Scan(&used))
	require.NotNil(t, used)
	require.WithinDuration(t, time.Now(), *used, time.Minute)
}

// A binding with a private route for the model keeps that route and its budget.
func TestNativeAdmissionLeavesPrivateRoutes(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	codex, _, budget := stagePair(t, s)
	seedFunds(t, s, 1, 10*UnitsPerYuan, 0)
	require.NoError(t, ArmPilot(ctx, s.db, budget))
	_, err := s.db.Exec(`INSERT INTO groups(id,platform) VALUES (902,'openai') ON CONFLICT DO NOTHING;
 UPDATE public_pricing_catalog SET tools=array_append(tools,'codex_cli') WHERE model_id='sample-1' AND NOT 'codex_cli'=ANY(tools);
 INSERT INTO ob_native_routes(model_id,group_id) VALUES ('sample-1',902)`)
	require.NoError(t, err)
	body := []byte(`{"model":"sample-1","input":"hello","max_output_tokens":64}`)

	private, err := s.AdmitNative(ctx, DeviceIdentity{User: codex.User, ID: codex.Binding, Tool: codex.Tool}, "responses", body, limits)
	require.NoError(t, err)
	require.Nil(t, private)
	// The prepaid path still serves it from the private route.
	n, err := preparePilot(s, codex)
	require.NoError(t, err)
	require.Equal(t, codex.Binding, n.Rules.PilotBinding)

	// Another binding of the same account has no private route and goes native.
	plain := testDevice(t, s, 1, "codex_cli")
	native, err := s.AdmitNative(ctx, identity(1, plain), "responses", body, limits)
	require.NoError(t, err)
	require.NotNil(t, native)
	require.EqualValues(t, 902, native.GroupID)
	require.False(t, gjson.GetBytes(native.Body, "store").Bool())

	// A private route that has been stopped is no route. Its binding is served
	// like any other from then on.
	require.NoError(t, DisablePrivateRoute(ctx, s.db, budget.Lanes[0].Base))
	stopped, err := s.AdmitNative(ctx, DeviceIdentity{User: codex.User, ID: codex.Binding, Tool: codex.Tool}, "responses", body, limits)
	require.NoError(t, err)
	require.NotNil(t, stopped)
	require.EqualValues(t, 902, stopped.GroupID)
}

// A prepaid request that settles above its hold takes the rest from what is
// spendable. A debt left by native usage is not spendable, and settling
// against it must not hand the account a credit.
func TestNativeDebtIsNotSpentByPrepaidSettlement(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	onebridgefixture.PublishFixture(t, s.db, "fixture")
	seedFunds(t, s, 1, 2*UnitsPerYuan, 0)
	device := testDevice(t, s, 1, "claude_code")
	a := Admission{UserID: 1, BindingID: device.ID, RequestID: uuid.NewString(), TariffVersion: "v1", BodyHash: digest("body"),
		OutputCap: 4096, Hold: UnitsPerYuan, EvidenceDeadline: time.Now().Add(time.Hour)}
	id, err := s.Reserve(ctx, a)
	require.NoError(t, err)
	require.NoError(t, s.Dispatch(ctx, id, a.BodyHash, a.OutputCap))
	_, err = s.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta) VALUES (1,'usage:1:native','usage',$1)`, -3*UnitsPerYuan/2)
	require.NoError(t, err)

	require.NoError(t, s.Settle(ctx, id, &Receipt{Reference: "over", RetailUnits: 3 * UnitsPerYuan}))
	var paid, held, captured, extra int64
	require.NoError(t, s.db.QueryRow(`SELECT available_paid,held_paid FROM ob_wallets WHERE user_id=1`).Scan(&paid, &held))
	require.EqualValues(t, -UnitsPerYuan/2, paid)
	require.Zero(t, held)
	require.NoError(t, s.db.QueryRow(`SELECT captured_units,additional_units FROM ob_reservations WHERE id=$1`, id).Scan(&captured, &extra))
	require.EqualValues(t, UnitsPerYuan, captured)
	require.Zero(t, extra)

	// While in debt the account cannot hold funds for a prepaid request either.
	a.RequestID = uuid.NewString()
	_, err = s.Reserve(ctx, a)
	wantFault(t, err, "insufficient_budget")
}

// A prepaid request from an account in debt is told to top up. A debt is not a
// route that cannot be priced, which is what a negative balance used to mean.
func TestNativeDebtIsInsufficientBudgetOnThePrepaidPath(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	route, _, budget := stagePair(t, s)
	require.NoError(t, ArmPilot(ctx, s.db, budget))
	seedFunds(t, s, 1, 0, UnitsPerYuan)
	_, err := preparePilot(s, route)
	require.NoError(t, err)

	// The grant is spent and the paid balance is one unit in debt.
	_, err = s.db.Exec(`INSERT INTO ob_wallet_entries(user_id,operation_id,kind,available_paid_delta,available_grant_delta)
 VALUES (1,'usage:1:debt','usage',-1,(SELECT -available_grant FROM ob_wallets WHERE user_id=1))`)
	require.NoError(t, err)
	var paid, grant int64
	require.NoError(t, s.db.QueryRow(`SELECT available_paid,available_grant FROM ob_wallets WHERE user_id=1`).Scan(&paid, &grant))
	require.EqualValues(t, -1, paid)
	require.Zero(t, grant)
	_, err = preparePilot(s, route)
	wantFault(t, err, "insufficient_budget")
}

// Revoking a binding locks the account and then the binding. The first native
// request of a binding takes them in the same order, so the two cannot end up
// waiting for each other.
func TestNativeKeyLocksTheAccountFirst(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 0, 5*UnitsPerYuan)
	nativeFixture(t, s, 1)
	device := testDevice(t, s, 1, "claude_code")

	holder, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	require.NoError(t, lockUser(ctx, holder, 1))

	done := make(chan error, 1)
	go func() {
		_, err := s.nativeKey(ctx, identity(1, device))
		done <- err
	}()
	require.Eventually(t, func() bool {
		var waiting int
		_ = s.db.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE 'SELECT id FROM users WHERE id=$1 FOR KEY SHARE%'`).Scan(&waiting)
		return waiting == 1
	}, 10*time.Second, 20*time.Millisecond, "the key waits for the account")
	// While it waits it holds nothing a revoke would need.
	var id string
	require.NoError(t, holder.QueryRowContext(ctx, `SELECT id FROM ob_device_bindings WHERE id=$1 FOR UPDATE NOWAIT`, device.ID).Scan(&id))
	select {
	case err := <-done:
		t.Fatalf("the key did not wait for the account: %v", err)
	default:
	}
	require.NoError(t, holder.Commit())
	require.NoError(t, <-done)
	require.EqualValues(t, 1, func() (n int) {
		require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM api_keys WHERE user_id=1`).Scan(&n))
		return
	}())
}
