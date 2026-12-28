package clientbridge

import (
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// defaultGate is the gate an installation starts with.
func defaultGate() *Gate {
	lists := config.DefaultNativeGate()
	return NewGate(GateRules(lists.Messages), GateRules(lists.Responses), GateRules(lists.Chat))
}

// strictGate keeps out everything the token totals do not cover. The tests of
// what the gate can refuse run against it.
func strictGate() *Gate {
	lists := config.StrictNativeGate()
	return NewGate(GateRules(lists.Messages), GateRules(lists.Responses), GateRules(lists.Chat))
}

func gateWith(t *testing.T, g *Gate, protocol, body string) (int64, error) {
	t.Helper()
	obj, err := decodeObject([]byte(body))
	require.NoError(t, err, body)
	if err := g.check(protocol, obj); err != nil || protocol != "messages" {
		return 0, err
	}
	return thinkingBudget(obj["thinking"])
}

func gate(t *testing.T, protocol, body string) (int64, error) {
	t.Helper()
	return gateWith(t, strictGate(), protocol, body)
}

// The shapes below are those Claude Code 2.1.358 and Codex 0.180.0 send by
// default, with the text taken out.
const (
	claudeCodeRequest = `{"model":"claude-opus-5-6","max_tokens":128000,"stream":true,
 "thinking":{"type":"adaptive","display":"omitted"},"output_config":{"effort":"medium"},
 "context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"all"}]},
 "metadata":{"user_id":"synthetic"},
 "system":[{"type":"text","text":"a"},{"type":"text","text":"b","cache_control":{"type":"ephemeral"}}],
 "tools":[{"name":"Bash","description":"d","input_schema":{"type":"object","properties":{"command":{"type":"string"}}}},
  {"name":"DeferredToolPlaceholder","description":"d","input_schema":{"type":"object"},"defer_loading":true}],
 "messages":[{"role":"user","content":[{"type":"text","text":"hi"}]},
  {"role":"system","content":[{"type":"text","text":"reminder","cache_control":{"type":"ephemeral"}}]}]}`
	codexRequest = `{"model":"gpt-6.3-astra","stream":true,"store":false,"parallel_tool_calls":false,"tool_choice":"auto",
 "include":["reasoning.encrypted_content"],"reasoning":{"effort":"low","context":"all_turns"},"text":{"verbosity":"low"},
 "prompt_cache_key":"01a2ad90-8bf0-70c1-b7d8-8e49189520e1",
 "client_metadata":{"originator":"codex_exec","session_id":"s","x-codex-installation-id":"i"},
 "input":[{"type":"additional_tools","id":"at_1","role":"developer","tools":[
   {"type":"namespace","name":"functions","description":"","tools":[
     {"type":"custom","name":"exec","description":"d","format":{"type":"grammar","syntax":"lark","definition":"g"}},
     {"type":"function","name":"wait","description":"d","strict":false,"parameters":{"type":"object","properties":{"cell_id":{"type":"string"}}}}]},
   {"type":"namespace","name":"clock","description":"d","tools":[{"type":"function","name":"sleep","parameters":{"type":"object"}}]}]},
  {"type":"message","role":"developer","content":[{"type":"input_text","text":"rules"}]},
  {"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
)

func TestNativeGateServesWhatTheToolsSendByDefault(t *testing.T) {
	thinking, err := gate(t, "messages", claudeCodeRequest)
	require.NoError(t, err)
	require.Zero(t, thinking)
	_, err = gate(t, "responses", codexRequest)
	require.NoError(t, err)
}

// What costs tokens and nothing else goes through, named here or not.
func TestNativeGateLetsTokenPricedFeaturesThrough(t *testing.T) {
	message := func(rest string) string {
		return `{"model":"m","max_tokens":8,"messages":[{"role":"user","content":"hi"}]` + rest + `}`
	}
	for _, body := range []string{
		message(``),
		// Images, documents and search results the client supplies.
		`{"model":"m","messages":[{"role":"user","content":[
		  {"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}},
		  {"type":"image","source":{"type":"url","url":"https://example.invalid/a.png"}},
		  {"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"AA=="}},
		  {"type":"search_result","source":"s","title":"t","content":[{"type":"text","text":"x"}]}]}]}`,
		// Tools the client runs, and the tool search the supplier runs for tokens.
		message(`,"tools":[{"type":"custom","name":"a","input_schema":{}},{"type":"bash_20250124","name":"bash"},
		  {"type":"text_editor_20250728","name":"str_replace_based_edit_tool"},{"type":"computer_20251124","name":"computer"},
		  {"type":"computer_toolset_20260801","name":"computer"},{"type":"browser_toolset_20260801","name":"browser"},
		  {"type":"memory_20250818","name":"memory"},{"type":"wait_20261101","name":"wait"},
		  {"type":"tool_search_tool_regex_20251119","name":"tool_search_tool_regex"},{"type":"tool_search_tool_regex","name":"tool_search_tool_regex"},
		  {"type":"tool_search_tool_bm25_20251119","name":"tool_search_tool_bm25"}]`),
		message(`,"context_management":{"edits":[{"type":"clear_tool_uses_20250919"},{"type":"clear_thinking_20251015"}]}`),
		message(`,"context_management":{}`),
		message(`,"speed":"standard","service_tier":"auto","inference_geo":"global"`),
		// A refusal credit and a resumed turn are charged in the usage totals.
		message(`,"fallback_credit_token":"t","resumption":{"type":"enabled"}`),
		message(`,"service_tier":"standard_only"`),
		// A field written as null is a field left out.
		message(`,"container":null,"mcp_servers":null,"inference_geo":null,"speed":null,"tools":null,"context_management":null`),
		// A field this gate has never heard of.
		message(`,"some_future_field":{"type":"web_search_20250305"},"output_config":{"effort":"max","format":{"type":"json_schema","schema":{}}}`),
		message(`,"thinking":{"type":"some_future_mode"}`),
		// A tool name or a tool input that reads like a refused type is content.
		`{"model":"m","tools":[{"name":"web_search_20250305","input_schema":{"type":"object","properties":{"type":{"const":"web_search_20250305"}}}}],
		  "messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"web_search_20250305","input":{"type":"web_search_20250305","mcp_servers":[]}}]},
		  {"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[{"type":"text","text":"x"}]}]}]}`,
		// Tools offered in the middle of a conversation, by name or in full.
		`{"model":"m","tools":[{"name":"a","input_schema":{},"defer_loading":true}],"messages":[{"role":"user","content":"hi"},
		  {"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_reference","name":"a"}},
		   {"type":"tool_removal","tool":{"type":"tool_reference","name":"a"}},
		   {"type":"tool_addition","tool":{"type":"tool_definition","definition":{"name":"b","input_schema":{}}}},
		   {"type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"bash_20250124","name":"bash"}}}]}]}`,
	} {
		_, err := gate(t, "messages", body)
		require.NoError(t, err, body)
	}
	response := func(rest string) string { return `{"model":"m","input":"hi"` + rest + `}` }
	for _, body := range []string{
		response(``),
		response(`,"tools":[{"type":"function","name":"a","parameters":{}},{"type":"custom","name":"b"},{"type":"local_shell"},
		  {"type":"shell","environment":{"type":"local"}},{"type":"apply_patch"},{"type":"tool_search"},{"type":"tool_search","execution":"client"},
		  {"type":"computer"},{"type":"computer_use_preview","display_width":1,"display_height":1,"environment":"mac"}]`),
		response(`,"service_tier":"auto","background":false,"max_output_tokens":64000,"truncation":"auto","prompt_cache_retention":"24h"`),
		response(`,"service_tier":"default","previous_response_id":null,"conversation":null,"tools":null`),
		response(`,"some_future_field":{"type":"web_search"},"prompt_cache_options":{"mode":"explicit","ttl":"12h"},"image":{"context_compression":"auto"}`),
		// Images and files that travel in the request.
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="},
		  {"type":"input_file","filename":"a.pdf","file_data":"data:application/pdf;base64,AA=="}]}]}`,
		// History, with the reasoning and the compaction the supplier sealed.
		`{"model":"m","input":[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"opaque"},
		  {"type":"compaction","encrypted_content":"opaque"},{"type":"compaction_trigger"},
		  {"type":"function_call","call_id":"c","name":"web_search","arguments":"{\"type\":\"web_search\"}"},
		  {"type":"function_call_output","call_id":"c","output":"done"},
		  {"type":"tool_search_output","call_id":"s","tools":[{"type":"function","name":"late","parameters":{}}]}]}`,
	} {
		_, err := gate(t, "responses", body)
		require.NoError(t, err, body)
	}
}

type gateCase struct{ protocol, body, detail string }

// costly lists requests for what the token totals do not cover, or for state
// kept at the supplier, each with what the strict lists say to it.
func costly() []gateCase {
	message := func(rest string) string {
		return `{"model":"m","max_tokens":8,"messages":[{"role":"user","content":"hi"}]` + rest + `}`
	}
	response := func(rest string) string { return `{"model":"m","input":"hi"` + rest + `}` }
	return []gateCase{
		{"messages", message(`,"container":"cnt_1"`), "field container is not available"},
		{"messages", message(`,"container":{"skills":[]}`), "field container is not available"},
		{"messages", message(`,"mcp_servers":[]`), "field mcp_servers is not available"},
		{"messages", message(`,"fallbacks":"default"`), "field fallbacks is not available"},
		{"messages", message(`,"fallbacks":[{"model":"claude-opus-4-8"}]`), "field fallbacks is not available"},
		{"messages", message(`,"mcp\u005fservers":[{"type":"url","url":"https://example.invalid","name":"a"}]`), "field mcp_servers is not available"},
		{"messages", message(`,"inference_geo":"us"`), "inference_geo us is not available"},
		{"messages", message(`,"compaction":{"type":"summarize"}`), "field compaction is not available"},
		{"messages", message(`,"diagnostics":{"cache":true}`), "field diagnostics is not available"},
		{"messages", message(`,"billing_policy":{"bill_to":"user_profile"}`), "field billing_policy is not available"},
		{"messages", message(`,"thread":{"id":"th_1"}`), "field thread is not available"},
		{"messages", message(`,"speed":"fast"`), "speed fast is not available"},
		{"messages", message(`,"service_tier":"priority"`), "service_tier priority is not available"},
		{"messages", message(`,"context_management":{"edits":[{"type":"clear_thinking_20251015"},{"type":"compact_20260112"}]}`), "context edit compact_20260112 is not available"},
		{"messages", message(`,"context_management":{"edits":[{"type":"some_future_edit"}]}`), "context edit some_future_edit is not available"},
		{"messages", message(`,"tools":[{"name":"a","input_schema":{}},{"type":"web_search_20250305","name":"web_search"}]`), "tool type web_search_20250305 is not available"},
		{"messages", message(`,"tools":[{"type":"web_search_20260318","name":"web_search"}]`), "tool type web_search_20260318 is not available"},
		{"messages", message(`,"tools":[{"type":"web_fetch_20260318","name":"web_fetch"}]`), "tool type web_fetch_20260318 is not available"},
		{"messages", message(`,"tools":[{"type":"code_execution_20260521","name":"code_execution"}]`), "tool type code_execution_20260521 is not available"},
		{"messages", message(`,"tools":[{"type":"advisor_20260301","name":"advisor","model":"claude-fable-5-2"}]`), "tool type advisor_20260301 is not available"},
		{"messages", message(`,"tools":[{"type":"mcp_toolset","mcp_server_name":"a"}]`), "tool type mcp_toolset is not available"},
		{"messages", message(`,"tools":[{"type":"some_future_tool_20270101","name":"a"}]`), "tool type some_future_tool_20270101 is not available"},
		{"messages", message(`,"tools":[{"type":"","name":"a"}]`), "tool type (none) is not available"},
		// An escaped key is the key it spells.
		{"messages", message(`,"tools":[{"t\u0079pe":"web\u005fsearch_20250305","name":"web_search"}]`), "tool type web_search_20250305 is not available"},
		// A type that only begins like one the client runs is not one of them.
		{"messages", message(`,"tools":[{"type":"bash_code_execution_20250825","name":"a"}]`), "tool type bash_code_execution_20250825 is not available"},
		{"messages", message(`,"tools":[{"type":"computer_hosted_20270101","name":"a"}]`), "tool type computer_hosted_20270101 is not available"},
		{"messages", message(`,"tools":[{"type":"memory_2025081","name":"a"}]`), "tool type memory_2025081 is not available"},
		{"messages", message(`,"tools":[{"type":"bash_2025012a","name":"a"}]`), "tool type bash_2025012a is not available"},
		{"messages", message(`,"tools":[{"type":"bash_20250124_x","name":"a"}]`), "tool type bash_20250124_x is not available"},
		{"messages", message(`,"tools":[{"type":"Bash_20250124","name":"a"}]`), "tool type Bash_20250124 is not available"},
		{"messages", message(`,"context_management":{"edits":[{"type":"clear_and_summarize_20270101"}]}`), "context edit clear_and_summarize_20270101 is not available"},
		{"messages", message(`,"context_management":{"edits":[{"type":"clear_"}]}`), "context edit clear_ is not available"},
		// A name from the request is quoted plainly and at a bounded length.
		{"messages", message(`,"tools":[{"type":"web search\n\"x\"","name":"a"}]`), "tool type web?search??x? is not available"},
		{"messages", message(`,"tools":[{"type":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","name":"a"}]`), "tool type aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa is not available"},
		// A tool defined in the middle of the conversation is a tool all the same.
		{"messages", `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"system","content":[{"type":"text","text":"x"},
		  {"type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"web_search_20260318","name":"web_search"}}}]}]}`, "tool type web_search_20260318 is not available"},
		{"messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_reference","name":"a","definition":{"type":"code_execution_20260521","name":"c"}}}]}]}`, "tool type code_execution_20260521 is not available"},
		{"messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"mcp_tool_reference","server_name":"s","name":"a"}}]}]}`, "tool addition mcp_tool_reference is not available"},
		{"messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"some_future_form"}}]}]}`, "tool addition some_future_form is not available"},

		{"responses", response(`,"previous_response_id":"resp_1"`), "field previous_response_id is not available"},
		{"responses", response(`,"conversation":"conv_1"`), "field conversation is not available"},
		{"responses", response(`,"prompt":{"id":"pmpt_1"}`), "field prompt is not available"},
		{"responses", response(`,"context_management":[{"type":"compaction","compact_threshold":1000}]`), "field context_management is not available"},
		{"responses", response(`,"background":true`), "field background is not available"},
		{"responses", response(`,"background":"true"`), "field background is not available"},
		{"responses", response(`,"background_options":{"completion_window":"8h"}`), "field background_options is not available"},
		{"responses", response(`,"moderation":{"model":"m"}`), "field moderation is not available"},
		{"responses", response(`,"service_tier":"priority"`), "service_tier priority is not available"},
		{"responses", response(`,"service_tier":"flex"`), "service_tier flex is not available"},
		{"responses", response(`,"tools":[{"type":"function","name":"a"},{"type":"web_search"}]`), "tool type web_search is not available"},
		{"responses", response(`,"tools":[{"type":"web_search_preview"}]`), "tool type web_search_preview is not available"},
		{"responses", response(`,"tools":[{"type":"file_search","vector_store_ids":["vs_1"]}]`), "tool type file_search is not available"},
		{"responses", response(`,"tools":[{"type":"code_interpreter","container":{"type":"auto"}}]`), "tool type code_interpreter is not available"},
		{"responses", response(`,"tools":[{"type":"image_generation"}]`), "tool type image_generation is not available"},
		{"responses", response(`,"tools":[{"type":"mcp","server_label":"a","server_url":"https://example.invalid"}]`), "tool type mcp is not available"},
		{"responses", response(`,"tools":[{"type":"video_read","execution":"client"}]`), "tool type video_read is not available"},
		{"responses", response(`,"tools":[{"type":"programmatic_tool_calling"}]`), "tool type programmatic_tool_calling is not available"},
		{"responses", response(`,"tools":[{"type":"clock"}]`), "tool type clock is not available"},
		{"responses", response(`,"tools":[{"type":"some_future_tool"}]`), "tool type some_future_tool is not available"},
		// A shell in a container and a tool search at the supplier are theirs to run.
		{"responses", response(`,"tools":[{"type":"shell"}]`), "a shell tool outside a local environment is not available"},
		{"responses", response(`,"tools":[{"type":"shell","environment":{"type":"container_auto"}}]`), "a shell tool outside a local environment is not available"},
		{"responses", response(`,"tools":[{"type":"shell","environment":{"type":"container_reference","container_id":"c"}}]`), "a shell tool outside a local environment is not available"},
		{"responses", response(`,"tools":[{"type":"shell","environment":"local"}]`), "a shell tool outside a local environment is not available"},
		{"responses", response(`,"tools":[{"type":"tool_search","execution":"server"}]`), "a tool search run by the supplier is not available"},
		{"responses", response(`,"tools":[{"type":"tool_search","execution":["client"]}]`), "a tool search run by the supplier is not available"},
		{"responses", response(`,"tools":[{"name":"a","parameters":{}}]`), "tool type (none) is not available"},
		{"responses", response(`,"tools":[{"type":"namespace","name":"n","tools":[{"type":"function","name":"a"},{"type":"namespace","name":"o","tools":[{"type":"web_search"}]}]}]`), "tool type web_search is not available"},
		// Codex declares tools in an input item. Those are tools too.
		{"responses", `{"model":"m","input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[{"type":"function","name":"a"}]},{"type":"image_generation"}]}]}`, "tool type image_generation is not available"},
		{"responses", `{"model":"m","input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"n","tools":[{"type":"web_search"}]}]}]}`, "tool type web_search is not available"},
		{"responses", `{"model":"m","input":[{"type":"tool_search_output","call_id":"s","tools":[{"type":"code_interpreter","container":{"type":"auto"}}]}]}`, "tool type code_interpreter is not available"},
		{"responses", `{"model":"m","input":[{"type":"some_future_item","tools":[{"type":"mcp","server_label":"a"}]}]}`, "tool type mcp is not available"},
		// History the supplier would have to look up.
		{"responses", `{"model":"m","input":[{"type":"item_reference","id":"msg_1"}]}`, "stored input item is not available"},
		{"responses", `{"model":"m","input":[{"id":"msg_1"}]}`, "stored input item is not available"},
		{"responses", `{"model":"m","input":[{"role":"user","content":"hi"},{"id":"rs_1","role":"assistant"}]}`, "stored input item is not available"},
	}
}

// With the strict lists, what the gateway would serve without charging for all
// of it is refused, and the error says which part of the request it was.
func TestNativeGateRefusesWhatIsNotCharged(t *testing.T) {
	for _, tc := range costly() {
		_, err := gate(t, tc.protocol, tc.body)
		var f *Fault
		require.True(t, errors.As(err, &f), tc.body)
		require.Equal(t, 422, f.Status, tc.body)
		require.Equal(t, "unsupported_feature", f.Reason, tc.body)
		require.Equal(t, tc.detail, f.Detail, tc.body)
	}
}

// The gate an installation starts with lets all of that through: what a
// feature costs beyond its tokens is the price's to cover, and the supplier
// says what it serves. State kept at the supplier is still refused, since this
// path keeps none there.
func TestNativeGateStartsOpen(t *testing.T) {
	stored := []string{"field thread is not available", "field previous_response_id is not available", "field conversation is not available",
		"field prompt is not available", "field background is not available", "field background_options is not available",
		"stored input item is not available"}
	var open, kept int
	for _, tc := range costly() {
		_, err := gateWith(t, defaultGate(), tc.protocol, tc.body)
		if !has(stored, tc.detail) {
			require.NoError(t, err, tc.body)
			open++
			continue
		}
		var f *Fault
		require.True(t, errors.As(err, &f), tc.body)
		require.Equal(t, 422, f.Status, tc.body)
		require.Equal(t, "unsupported_feature", f.Reason, tc.body)
		require.Equal(t, tc.detail, f.Detail, tc.body)
		kept++
	}
	require.Equal(t, 10, kept)
	require.Greater(t, open, 60)

	for protocol, body := range map[string]string{"messages": claudeCodeRequest, "responses": codexRequest} {
		_, err := gateWith(t, defaultGate(), protocol, body)
		require.NoError(t, err, body)
	}
	// A request that reads two ways, and one the gate cannot read, are refused
	// as before: the gateway writes into the body and has to read what the
	// supplier reads.
	for body, reason := range map[string]string{
		`{"model":"m","messages":[],"Speed":"fast"}`:                           "ambiguous_request",
		`{"model":"m","messages":[],"tools":[{"Type":"web_search_20260318"}]}`: "ambiguous_request",
		`{"model":"m","messages":[],"tools":{"type":"web_search_20260318"}}`:   "invalid_tools",
		`{"model":"m","messages":[],"context_management":"compact"}`:           "invalid_request",
		`{"model":"m","messages":[],"thinking":{"budget_tokens":"many"}}`:      "invalid_thinking",
	} {
		_, err := gateWith(t, defaultGate(), "messages", body)
		var f *Fault
		require.True(t, errors.As(err, &f), body)
		require.Equal(t, 422, f.Status, body)
		require.Equal(t, reason, f.Reason, body)
	}
}

// WorkBuddy speaks the chat completions protocol, which has lists of its own.
// The gate an installation starts with lets a chat request through whatever it
// asks for, and the lists keep out a field, a price level or a tool type that
// the operator names.
func TestNativeGateReadsChatCompletions(t *testing.T) {
	chat := func(rest string) string {
		return `{"model":"m","messages":[{"role":"user","content":"hi"}]` + rest + `}`
	}
	passes := func(g *Gate, body string) {
		t.Helper()
		_, err := gateWith(t, g, "chat", body)
		require.NoError(t, err, body)
	}
	fails := func(g *Gate, body, reason, detail string) {
		t.Helper()
		_, err := gateWith(t, g, "chat", body)
		var f *Fault
		require.True(t, errors.As(err, &f), body)
		require.Equal(t, 422, f.Status, body)
		require.Equal(t, reason, f.Reason, body)
		require.Equal(t, detail, f.Detail, body)
	}
	const refused = "unsupported_feature"

	for _, body := range []string{
		chat(``),
		chat(`,"stream":true,"stream_options":{"include_usage":true},"max_completion_tokens":4096,"temperature":0.2,"tool_choice":"auto","parallel_tool_calls":true,
		  "tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}}]`),
		// What costs more than its tokens goes through as well, a tool type
		// nobody has heard of included.
		chat(`,"web_search_options":{"search_context_size":"high"},"service_tier":"priority","audio":{"voice":"a","format":"wav"},"store":true,
		  "tools":[{"type":"some_future_tool"},{"function":{"name":"untyped"}}]`),
		// The lists of the other protocols say nothing of a chat request.
		chat(`,"previous_response_id":"resp_1","thread":{"id":"t"}`),
	} {
		passes(defaultGate(), body)
		// A request that names none of what the strict lists keep out passes
		// those too.
		if body == chat(``) {
			passes(strictGate(), body)
		}
	}

	strict := strictGate()
	passes(strict, chat(`,"service_tier":"default","web_search_options":null,
	  "tools":[{"type":"function","function":{"name":"a"}},{"type":"custom","custom":{"name":"b"}}]`))
	fails(strict, chat(`,"web_search_options":{}`), refused, "field web_search_options is not available")
	fails(strict, chat(`,"service_tier":"priority"`), refused, "service_tier priority is not available")
	fails(strict, chat(`,"tools":[{"type":"function","function":{"name":"a"}},{"type":"search"}]`), refused, "tool type search is not available")
	fails(strict, chat(`,"tools":[{"function":{"name":"a"}}]`), refused, "tool type (none) is not available")

	// One type is kept out by naming it, and the rest stays open.
	lists := config.DefaultNativeGate()
	braked := GateRules(lists.Chat)
	braked.Refuse, braked.RefuseTools = []string{"audio.voice"}, []string{"search"}
	g := NewGate(GateRules(lists.Messages), GateRules(lists.Responses), braked)
	passes(g, chat(`,"audio":{"format":"wav"},"tools":[{"type":"function","function":{"name":"a"}},{"type":"some_future_tool"}]`))
	fails(g, chat(`,"audio":{"voice":"a"}`), refused, "field audio.voice is not available")
	fails(g, chat(`,"tools":[{"type":"search"}]`), refused, "tool type search is not available")
	// With the lists empty no tool goes through.
	closed := NewGate(GateRules{}, GateRules{}, GateRules{})
	passes(closed, chat(`,"web_search_options":{}`))
	fails(closed, chat(`,"tools":[{"type":"function","function":{"name":"a"}}]`), refused, "tool type function is not available")

	// A request that reads two ways, and one the gate cannot read, are refused
	// whatever the lists say.
	for body, reason := range map[string]string{
		chat(`,"Tools":[]`):                      "ambiguous_request",
		chat(`,"tools":[{"Type":"function"}]`):   "ambiguous_request",
		chat(`,"tools":{"type":"function"}`):     "invalid_tools",
		chat(`,"tools":["function"]`):            "invalid_tools",
		chat(`,"audio":{"Voice":"a"}`):           "",
		chat(`,"service_tier":{"name":"flex"}`):  "",
		chat(`,"service_tier":["flex"],"n":2`):   "",
		chat(`,"messages_extra":{"Tools":[{}]}`): "",
	} {
		_, err := gateWith(t, defaultGate(), "chat", body)
		if reason == "" {
			require.NoError(t, err, body)
			continue
		}
		var f *Fault
		require.True(t, errors.As(err, &f), body)
		require.Equal(t, 422, f.Status, body)
		require.Equal(t, reason, f.Reason, body)
	}
	fails(g, chat(`,"audio":{"Voice":"a"}`), "ambiguous_request", "")
	fails(strict, chat(`,"service_tier":["flex"]`), "invalid_request", "")
}

// The supplier may be a gateway that reads "Tools" as tools, as a program does
// that decodes a request into a Go struct. A key the gate reads, written in
// other letters, would then be a feature the gate did not see. Such a request
// reads two ways and is refused.
func TestNativeGateRefusesKeysInOtherLetters(t *testing.T) {
	for _, tc := range []struct{ protocol, body string }{
		// At the top level every key is in lower-case letters, digits and
		// underscores, in both APIs and in both tools.
		{"messages", `{"model":"m","messages":[],"Tools":[{"type":"web_search_20250305","name":"web_search"}]}`},
		{"messages", `{"model":"m","messages":[],"MCP_SERVERS":[{"type":"url","url":"https://example.invalid","name":"a"}]}`},
		{"messages", `{"model":"m","messages":[],"Speed":"fast"}`},
		{"messages", `{"model":"m","messages":[],"MODEL":"other"}`},
		{"messages", `{"model":"m","messages":[],"Max_Tokens":128000}`},
		{"messages", `{"model":"m","messages":[],"tool\u017f":[{"type":"web_search_20250305","name":"web_search"}]}`},
		{"messages", `{"model":"m","messages":[],"\u212Aind":1}`},
		{"messages", `{"model":"m","messages":[],"":1}`},
		{"responses", `{"model":"m","input":"hi","Previous_Response_Id":"resp_1"}`},
		{"responses", `{"model":"m","input":"hi","Store":true}`},
		{"responses", `{"model":"m","input":"hi","TOOLS":[{"type":"web_search"}]}`},
		{"responses", `{"model":"m","input":"hi","Service_Tier":"priority"}`},
		// Inside the request, the keys the gate reads.
		{"messages", `{"model":"m","messages":[],"tools":[{"Type":"web_search_20250305","name":"web_search"}]}`},
		{"messages", `{"model":"m","messages":[],"tools":[{"type":"custom","TYPE":"web_search_20250305","name":"web_search"}]}`},
		{"messages", `{"model":"m","messages":[],"tools":[{"t\u0079pE":"web_search_20250305","name":"web_search"}]}`},
		{"messages", `{"model":"m","messages":[],"context_management":{"Edits":[{"type":"compact_20260112"}]}}`},
		{"messages", `{"model":"m","messages":[],"context_management":{"edits":[{"type":"clear_thinking_20251015","Type":"compact_20260112"}]}}`},
		{"messages", `{"model":"m","messages":[],"thinking":{"type":"enabled","Budget_Tokens":64000}}`},
		{"messages", `{"model":"m","messages":[{"role":"system","Content":[{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"web_search_20260318","name":"w"}}}]}]}`},
		{"messages", `{"model":"m","messages":[{"role":"system","content":[{"Type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"web_search_20260318","name":"w"}}}]}]}`},
		{"messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"text","text":"x","Tool":{"type":"tool_definition"}}]}]}`},
		{"messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_reference","name":"a","Definition":{"type":"web_search_20260318","name":"w"}}}]}]}`},
		{"messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"Type":"web_search_20260318","name":"w"}}}]}]}`},
		{"responses", `{"model":"m","input":"hi","tools":[{"Type":"web_search"}]}`},
		{"responses", `{"model":"m","input":"hi","tools":[{"type":"function","name":"a","Tools":[{"type":"web_search"}]}]}`},
		{"responses", `{"model":"m","input":"hi","tools":[{"type":"shell","environment":{"type":"local"},"Environment":{"type":"container_auto"}}]}`},
		{"responses", `{"model":"m","input":"hi","tools":[{"type":"shell","environment":{"type":"local","Type":"container_auto"}}]}`},
		{"responses", `{"model":"m","input":"hi","tools":[{"type":"tool_search","Execution":"server"}]}`},
		{"responses", `{"model":"m","input":[{"type":"message","role":"user","content":"hi","Type":"item_reference","id":"msg_1"}]}`},
		{"responses", `{"model":"m","input":[{"type":"message","role":"user","content":"hi","Tools":[{"type":"web_search"}]}]}`},
		{"responses", `{"model":"m","input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"n","tools":[{"TYPE":"image_generation"}]}]}]}`},
	} {
		_, err := gate(t, tc.protocol, tc.body)
		var f *Fault
		require.True(t, errors.As(err, &f), tc.body)
		require.Equal(t, 422, f.Status, tc.body)
		require.Equal(t, "ambiguous_request", f.Reason, tc.body)
	}

	// Where the keys are the client's own, they are left alone: the schema and
	// the input of a tool, the metadata of a request, the parameters of a
	// function.
	for _, tc := range []struct{ protocol, body string }{
		{"messages", `{"model":"m","metadata":{"User_ID":"u"},"tools":[{"name":"a","input_schema":{"type":"object","properties":{"Type":{"type":"string"},"Tools":{"type":"array"},"Content":{}}}}],
		  "messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"a","input":{"Type":"web_search_20250305","Tools":[],"Definition":{}}}]},
		  {"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"{\"Type\":1}"}]}]}`},
		{"responses", `{"model":"m","metadata":{"Trace-Id":"x"},"tools":[{"type":"function","name":"a","parameters":{"type":"object","properties":{"Type":{},"Environment":{},"Execution":{}}}}],
		  "input":[{"type":"function_call","call_id":"c","name":"a","arguments":"{\"Tools\":[]}"},{"type":"function_call_output","call_id":"c","output":"{\"Type\":\"web_search\"}"}],
		  "text":{"format":{"type":"json_schema","name":"n","schema":{"type":"object","properties":{"Role":{},"Content":{}}}}}}`},
	} {
		_, err := gate(t, tc.protocol, tc.body)
		require.NoError(t, err, tc.body)
	}
}

// A field the gate looks into has to have the shape it reads. One it cannot
// read is refused as malformed, not waved through.
func TestNativeGateRefusesWhatItCannotRead(t *testing.T) {
	for _, tc := range []struct{ protocol, body, reason string }{
		{"messages", `{"model":"m","tools":{"type":"web_search_20250305"}}`, "invalid_tools"},
		{"messages", `{"model":"m","tools":["web_search_20250305"]}`, "invalid_tools"},
		{"messages", `{"model":"m","tools":[{"type":["web_search_20250305"],"name":"a"}]}`, "invalid_tools"},
		{"messages", `{"model":"m","context_management":"compact"}`, "invalid_request"},
		{"messages", `{"model":"m","context_management":{"edits":{"type":"compact_20260112"}}}`, "invalid_request"},
		{"messages", `{"model":"m","context_management":{"edits":["compact_20260112"]}}`, "invalid_request"},
		{"messages", `{"model":"m","context_management":{"edits":[{"keep":"all"}]}}`, "invalid_request"},
		{"messages", `{"model":"m","speed":1}`, "invalid_request"},
		{"messages", `{"model":"m","inference_geo":{"region":"us"}}`, "invalid_request"},
		{"messages", `{"model":"m","service_tier":["priority"]}`, "invalid_request"},
		{"messages", `{"model":"m","thinking":{"type":"enabled","budget_tokens":"many"}}`, "invalid_thinking"},
		{"messages", `{"model":"m","thinking":{"type":"enabled","budget_tokens":-1}}`, "invalid_thinking"},
		{"messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":"web_search"}]}]}`, "invalid_tools"},
		{"responses", `{"model":"m","input":"hi","tools":{"type":"web_search"}}`, "invalid_tools"},
		{"responses", `{"model":"m","input":"hi","tools":["web_search"]}`, "invalid_tools"},
		{"responses", `{"model":"m","input":"hi","service_tier":1}`, "invalid_request"},
		{"responses", `{"model":"m","input":{"type":"item_reference"}}`, "invalid_request"},
		{"responses", `{"model":"m","input":["hi"]}`, "invalid_request"},
		{"responses", `{"model":"m","input":[{"type":"additional_tools","tools":{"type":"web_search"}}]}`, "invalid_tools"},
		{"responses", `{"model":"m","input":"hi","tools":[{"type":"namespace","tools":[{"type":"namespace","tools":[{"type":"namespace","tools":[{"type":"namespace","tools":[{"type":"namespace","tools":[{"type":"namespace","tools":[]}]}]}]}]}]}]}`, "invalid_tools"},
	} {
		_, err := gate(t, tc.protocol, tc.body)
		var f *Fault
		require.True(t, errors.As(err, &f), tc.body)
		require.Equal(t, 422, f.Status, tc.body)
		require.Equal(t, tc.reason, f.Reason, tc.body)
	}
}

// A fixed thinking budget is read for the output limit of an account that has
// never paid. The mode itself is the supplier's to judge.
func TestNativeGateReadsTheThinkingBudget(t *testing.T) {
	for body, want := range map[string]int64{
		`{"model":"m","thinking":{"type":"enabled","budget_tokens":8000}}`:  8000,
		`{"model":"m","thinking":{"type":"enabled","budget_tokens":100}}`:   100,
		`{"model":"m","thinking":{"type":"adaptive","budget_tokens":4000}}`: 4000,
		`{"model":"m","thinking":{"type":"adaptive"}}`:                      0,
		`{"model":"m","thinking":{"type":"disabled"}}`:                      0,
		`{"model":"m","thinking":{"type":"enabled","budget_tokens":null}}`:  0,
		`{"model":"m","thinking":"adaptive"}`:                               0,
		`{"model":"m"}`:                                                     0,
	} {
		got, err := gate(t, "messages", body)
		require.NoError(t, err, body)
		require.Equal(t, want, got, body)
	}
}

// Codex fills client_metadata with the ids of the installation and the
// session. It is taken out in whatever shape it comes, and nothing else moves.
func TestNativeGateDropsClientMetadata(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","client_metadata":{"session_id":"s","x-codex-installation-id":"i"},"input":"hi"}`,
		`{"model":"m","client_metadata":{"turn":1,"nested":{"a":[1,2]}},"input":"hi"}`,
		`{"model":"m","client_metadata":"text","input":"hi"}`,
		`{"model":"m","client_metadata":null,"input":"hi"}`,
		`{"model":"m","client\u005fmetadata":{"session_id":"s"},"input":"hi"}`,
	} {
		obj, err := decodeObject([]byte(body))
		require.NoError(t, err, body)
		clean, err := dropClientMetadata(obj, []byte(body))
		require.NoError(t, err, body)
		require.JSONEq(t, `{"model":"m","input":"hi"}`, string(clean), body)
		require.NotContains(t, obj, "client_metadata")
	}
	body := []byte(codexRequest)
	obj, err := decodeObject(body)
	require.NoError(t, err)
	clean, err := dropClientMetadata(obj, body)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(clean, "client_metadata").Exists())
	require.NotContains(t, string(clean), "x-codex-installation-id")
	require.Equal(t, gjson.GetBytes(body, "input").Raw, gjson.GetBytes(clean, "input").Raw)

	untouched := []byte(`{"model":"m","input":"hi"}`)
	obj, err = decodeObject(untouched)
	require.NoError(t, err)
	clean, err = dropClientMetadata(obj, untouched)
	require.NoError(t, err)
	require.Equal(t, string(untouched), string(clean))
}

// The lists are the operator's to change. An entry goes when the gateway has
// learned to charge for what it kept out, and one comes when a supplier starts
// to charge for something new.
func TestGateFollowsItsLists(t *testing.T) {
	changed := func(change func(messages, responses *GateRules)) *Gate {
		lists := config.StrictNativeGate()
		messages, responses := GateRules(lists.Messages), GateRules(lists.Responses)
		// The lists are shared, so a change is made to a copy.
		for _, list := range []*[]string{&messages.Refuse, &messages.Only, &messages.Tools, &messages.ContextEdits,
			&responses.Refuse, &responses.Only, &responses.Tools} {
			*list = append([]string(nil), *list...)
		}
		change(&messages, &responses)
		return NewGate(messages, responses, GateRules(lists.Chat))
	}
	without := func(list []string, gone ...string) []string {
		var kept []string
		for _, entry := range list {
			if !has(gone, entry) {
				kept = append(kept, entry)
			}
		}
		return kept
	}
	passes := func(g *Gate, protocol, body string) {
		t.Helper()
		_, err := gateWith(t, g, protocol, body)
		require.NoError(t, err, body)
	}
	fails := func(g *Gate, protocol, body, reason, detail string) {
		t.Helper()
		_, err := gateWith(t, g, protocol, body)
		var f *Fault
		require.True(t, errors.As(err, &f), body)
		require.Equal(t, 422, f.Status, body)
		require.Equal(t, reason, f.Reason, body)
		require.Equal(t, detail, f.Detail, body)
	}
	message := func(rest string) string { return `{"model":"m","max_tokens":8,"messages":[]` + rest + `}` }
	response := func(rest string) string { return `{"model":"m","input":"hi"` + rest + `}` }
	const refused = "unsupported_feature"

	// A tool the gateway has learned to charge for is let through under its
	// name, in every version or in one.
	g := changed(func(m, _ *GateRules) { m.Tools = append(m.Tools, "web_search") })
	passes(g, "messages", message(`,"tools":[{"type":"web_search_20260318","name":"web_search"},{"type":"web_search_20250305","name":"w"}]`))
	passes(g, "messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"web_search_20260318","name":"w"}}}]}]}`)
	fails(g, "messages", message(`,"tools":[{"type":"web_fetch_20260318","name":"web_fetch"}]`), refused, "tool type web_fetch_20260318 is not available")
	fails(g, "messages", message(`,"tools":[{"type":"web_search_tool_20260318","name":"w"}]`), refused, "tool type web_search_tool_20260318 is not available")
	g = changed(func(m, _ *GateRules) { m.Tools = append(m.Tools, "web_search_20260318") })
	passes(g, "messages", message(`,"tools":[{"type":"web_search_20260318","name":"web_search"}]`))
	fails(g, "messages", message(`,"tools":[{"type":"web_search_20250305","name":"web_search"}]`), refused, "tool type web_search_20250305 is not available")

	// Compaction, in a conversation and on demand.
	g = changed(func(m, _ *GateRules) {
		m.ContextEdits = append(m.ContextEdits, "compact")
		m.Refuse = without(m.Refuse, "compaction", "fallbacks")
	})
	passes(g, "messages", message(`,"context_management":{"edits":[{"type":"compact_20260112"},{"type":"clear_thinking_20251015"}]},"compaction":{"type":"summarize"}`))
	passes(g, "messages", message(`,"fallbacks":"default"`))
	fails(g, "messages", message(`,"context_management":{"edits":[{"type":"rewrite_20270101"}]}`), refused, "context edit rewrite_20270101 is not available")
	fails(g, "messages", message(`,"mcp_servers":[]`), refused, "field mcp_servers is not available")

	// A price level with a quote is one more value, and a field without an
	// entry may hold anything.
	g = changed(func(m, _ *GateRules) { m.Only = append(m.Only, "speed=fast") })
	passes(g, "messages", message(`,"speed":"fast"`))
	passes(g, "messages", message(`,"speed":"standard"`))
	fails(g, "messages", message(`,"speed":"faster"`), refused, "speed faster is not available")
	g = changed(func(m, r *GateRules) {
		m.Only = without(m.Only, "inference_geo=global")
		r.Only = nil
	})
	passes(g, "messages", message(`,"inference_geo":"us"`))
	fails(g, "messages", message(`,"speed":"fast"`), refused, "speed fast is not available")
	passes(g, "responses", response(`,"service_tier":"priority"`))

	// Something new that a supplier charges for is kept out by naming it,
	// wherever in the request it is set.
	g = changed(func(m, r *GateRules) {
		m.Refuse = append(m.Refuse, "resumption", "output_config.rendering")
		r.Refuse = append(r.Refuse, "reasoning.replay.store")
		r.Only = append(r.Only, "reasoning.mode=standard")
	})
	fails(g, "messages", message(`,"resumption":{"type":"enabled"}`), refused, "field resumption is not available")
	fails(g, "messages", message(`,"output_config":{"effort":"high","rendering":{"type":"image"}}`), refused, "field output_config.rendering is not available")
	passes(g, "messages", message(`,"output_config":{"effort":"high"}`))
	passes(g, "messages", message(`,"output_config":{"rendering":null}`))
	passes(g, "messages", message(`,"output_config":{"rendering":false}`))
	passes(g, "messages", message(`,"output_config":"rendering"`))
	passes(g, "messages", message(`,"rendering":{"type":"image"}`))
	fails(g, "messages", message(`,"output_config":{"Rendering":{"type":"image"}}`), "ambiguous_request", "")
	fails(g, "responses", response(`,"reasoning":{"replay":{"store":true}}`), refused, "field reasoning.replay.store is not available")
	fails(g, "responses", response(`,"reasoning":{"Replay":{"store":true}}`), "ambiguous_request", "")
	fails(g, "responses", response(`,"reasoning":{"replay":{"STORE":true}}`), "ambiguous_request", "")
	passes(g, "responses", response(`,"reasoning":{"replay":{"keep":true}}`))
	fails(g, "responses", response(`,"reasoning":{"mode":"deep"}`), refused, "reasoning.mode deep is not available")
	fails(g, "responses", response(`,"reasoning":{"mode":7}`), "invalid_request", "")
	passes(g, "responses", response(`,"reasoning":{"mode":"standard","effort":"high"}`))

	// On the responses protocol two types run at either end, and each is let
	// through at the supplier by an entry of its own.
	g = changed(func(_, r *GateRules) { r.Tools = append(r.Tools, "shell@supplier", "web_search") })
	passes(g, "responses", response(`,"tools":[{"type":"shell","environment":{"type":"container_auto"}},{"type":"shell"},{"type":"web_search"}]`))
	fails(g, "responses", response(`,"tools":[{"type":"tool_search","execution":"server"}]`), refused, "a tool search run by the supplier is not available")
	fails(g, "responses", response(`,"tools":[{"type":"file_search"}]`), refused, "tool type file_search is not available")
	g = changed(func(_, r *GateRules) { r.Tools = append(r.Tools, "tool_search@supplier") })
	passes(g, "responses", response(`,"tools":[{"type":"tool_search","execution":"server"}]`))
	fails(g, "responses", response(`,"tools":[{"type":"shell","environment":{"type":"container_auto"}}]`), refused, "a shell tool outside a local environment is not available")

	// Items the supplier stored go with previous_response_id.
	stored := `{"model":"m","previous_response_id":"resp_1","input":[{"type":"item_reference","id":"msg_1"},{"id":"rs_1"}]}`
	fails(strictGate(), "responses", `{"model":"m","input":[{"type":"item_reference","id":"msg_1"}]}`, refused, "stored input item is not available")
	passes(changed(func(_, r *GateRules) { r.Refuse = without(r.Refuse, "previous_response_id") }), "responses", stored)

	// From the lists an installation starts with, one feature is kept out by
	// naming it, and the rest stays open, a type nobody has heard of included.
	braked := func(change func(messages, responses *GateRules)) *Gate {
		lists := config.DefaultNativeGate()
		messages, responses := GateRules(lists.Messages), GateRules(lists.Responses)
		messages.Refuse = append([]string(nil), messages.Refuse...)
		responses.Refuse = append([]string(nil), responses.Refuse...)
		change(&messages, &responses)
		return NewGate(messages, responses, GateRules(lists.Chat))
	}
	g = braked(func(m, r *GateRules) {
		m.RefuseTools = []string{"web_search", "advisor_20260301"}
		m.RefuseContextEdits = []string{"compact"}
		m.Refuse = append(m.Refuse, "compaction")
		m.Only = []string{"speed=standard"}
		r.RefuseTools = []string{"web_search", "shell@supplier"}
	})
	fails(g, "messages", message(`,"tools":[{"name":"a","input_schema":{}},{"type":"web_search_20260318","name":"web_search"}]`), refused, "tool type web_search_20260318 is not available")
	fails(g, "messages", message(`,"tools":[{"type":"web_search","name":"w"}]`), refused, "tool type web_search is not available")
	fails(g, "messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_definition","definition":{"type":"web_search_20260318","name":"w"}}}]}]}`, refused, "tool type web_search_20260318 is not available")
	// A family is named for every version, or one version by its date.
	fails(g, "messages", message(`,"tools":[{"type":"advisor_20260301","name":"advisor","model":"m"}]`), refused, "tool type advisor_20260301 is not available")
	passes(g, "messages", message(`,"tools":[{"type":"advisor_20270101","name":"advisor","model":"m"}]`))
	// A type that only begins like a refused one is not one of them.
	passes(g, "messages", message(`,"tools":[{"type":"web_fetch_20260318","name":"web_fetch"},{"type":"code_execution_20260521","name":"c"},
	  {"type":"web_search_tool_20260318","name":"w"},{"type":"some_future_tool_20270101","name":"a"},{"type":"custom","name":"web_search"},{"name":"web_search","input_schema":{}}]`))
	fails(g, "messages", message(`,"context_management":{"edits":[{"type":"clear_thinking_20251015"},{"type":"compact_20260112"}]}`), refused, "context edit compact_20260112 is not available")
	passes(g, "messages", message(`,"context_management":{"edits":[{"type":"clear_thinking_20251015"},{"type":"some_future_edit"}]}`))
	fails(g, "messages", message(`,"compaction":{"type":"summarize"}`), refused, "field compaction is not available")
	fails(g, "messages", message(`,"speed":"fast"`), refused, "speed fast is not available")
	passes(g, "messages", message(`,"speed":"standard","service_tier":"priority","inference_geo":"us","mcp_servers":[{}],"fallbacks":"default","container":"c"`))
	fails(g, "responses", response(`,"tools":[{"type":"function","name":"a"},{"type":"web_search"}]`), refused, "tool type web_search is not available")
	fails(g, "responses", `{"model":"m","input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"n","tools":[{"type":"web_search"}]}]}]}`, refused, "tool type web_search is not available")
	fails(g, "responses", response(`,"tools":[{"type":"shell","environment":{"type":"container_auto"}}]`), refused, "a shell tool outside a local environment is not available")
	passes(g, "responses", response(`,"service_tier":"priority","tools":[{"type":"shell","environment":{"type":"local"}},{"type":"tool_search","execution":"server"},
	  {"type":"code_interpreter","container":{"type":"auto"}},{"type":"web_search_preview"},{"type":"some_future_tool"}]`))
	// A type named in both lists is refused.
	g = NewGate(GateRules{Tools: []string{"bash", "web_search"}, RefuseTools: []string{"web_search"}, ContextEdits: []string{"compact"}, RefuseContextEdits: []string{"compact"}},
		GateRules{Tools: []string{"function", "web_search", "tool_search", "tool_search@supplier"}, RefuseTools: []string{"web_search", "tool_search@supplier"}},
		GateRules{Tools: []string{"function", "search"}, RefuseTools: []string{"search"}})
	passes(g, "messages", message(`,"tools":[{"type":"bash_20250124","name":"bash"}]`))
	fails(g, "messages", message(`,"tools":[{"type":"web_search_20260318","name":"w"}]`), refused, "tool type web_search_20260318 is not available")
	fails(g, "messages", message(`,"context_management":{"edits":[{"type":"compact_20260112"}]}`), refused, "context edit compact_20260112 is not available")
	passes(g, "responses", response(`,"tools":[{"type":"function","name":"a"},{"type":"tool_search","execution":"client"}]`))
	fails(g, "responses", response(`,"tools":[{"type":"web_search"}]`), refused, "tool type web_search is not available")
	fails(g, "responses", response(`,"tools":[{"type":"tool_search","execution":"server"}]`), refused, "a tool search run by the supplier is not available")

	// With every list open nothing is refused for what it asks for. A request
	// that reads two ways still is.
	open := NewGate(GateRules{Tools: []string{"*"}, ContextEdits: []string{"*"}}, GateRules{Tools: []string{"*"}}, GateRules{Tools: []string{"*"}})
	passes(open, "messages", message(`,"container":"c","mcp_servers":[{}],"compaction":{},"thread":{},"speed":"fast","inference_geo":"us","service_tier":"priority",
	  "context_management":{"edits":[{"type":"compact_20260112"}]},"tools":[{"type":"web_search_20260318","name":"w"},{"type":"code_execution_20260521","name":"c"},{"type":"mcp_toolset","mcp_server_name":"m"}]`))
	passes(open, "messages", `{"model":"m","messages":[{"role":"system","content":[{"type":"tool_addition","tool":{"type":"mcp_tool_reference","server":"m","name":"a"}}]}]}`)
	passes(open, "responses", stored)
	passes(open, "responses", response(`,"background":true,"service_tier":"flex","conversation":"conv_1","tools":[{"type":"web_search"},{"type":"code_interpreter","container":{"type":"auto"}},
	  {"type":"shell","environment":{"type":"container_auto"}},{"type":"tool_search","execution":"server"},{"type":"namespace","name":"n","tools":[{"type":"image_generation"}]}]`))
	fails(open, "messages", message(`,"Speed":"fast"`), "ambiguous_request", "")
	// And with every list empty no typed tool and no context edit goes through.
	closed := NewGate(GateRules{}, GateRules{}, GateRules{})
	passes(closed, "messages", message(`,"tools":[{"name":"a","input_schema":{}},{"type":"custom","name":"b"}],"speed":"fast","container":"c"`))
	fails(closed, "messages", message(`,"tools":[{"type":"bash_20250124","name":"bash"}]`), refused, "tool type bash_20250124 is not available")
	fails(closed, "messages", message(`,"context_management":{"edits":[{"type":"clear_thinking_20251015"}]}`), refused, "context edit clear_thinking_20251015 is not available")
	fails(closed, "responses", response(`,"tools":[{"type":"function","name":"a"}]`), refused, "tool type function is not available")
}
