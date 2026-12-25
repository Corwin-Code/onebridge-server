package clientbridge

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// The native gateway charges from the token counts in the usage the supplier
// reports, at the price of the model the request names. nativeGate refuses the
// requests that cost more than that covers:
//
//   - tools the supplier runs, some for a fee per use;
//   - calls to a model on the side, whose usage is reported apart from the
//     totals the gateway reads;
//   - price levels the supplier has not quoted;
//   - conversation state kept at the supplier.
//
// What is not named here is the native gateway's to accept or refuse, so a new
// field of a client goes through. The lists follow the two APIs as documented
// on 2026-12-25 and have to be read again when either adds a feature.
//
// The gate and the supplier have to read a request the same way, and the
// supplier is unknown: it may be another gateway. So every object is read as a
// map, which matches a key exactly, and a key that would be read differently
// by a program that ignores the case of its letters is refused. Decoding into
// a Go struct does that: it takes "Tools" for tools.

// refused is a request for something the native gateway does not serve.
func refused(what string) error {
	return &Fault{Status: 422, Reason: "unsupported_feature", Detail: what + " is not available"}
}

// label quotes a name from the request in an error message.
func label(s string) string {
	if s == "" {
		return "(none)"
	}
	b := []byte(s)
	if len(b) > 48 {
		b = b[:48]
	}
	for i, c := range b {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' && c != '.' {
			b[i] = '?'
		}
	}
	return string(b)
}

// given reports whether the request sets a field. An explicit null is how
// some clients write a field they leave out.
func given(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// The readers below report false for a value of another shape. A field the
// gate has to look into is refused when it cannot be read.
func asObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if !given(raw) || json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, false
	}
	return m, true
}

func asArray(raw json.RawMessage) ([]json.RawMessage, bool) {
	var a []json.RawMessage
	if !given(raw) || json.Unmarshal(raw, &a) != nil || a == nil {
		return nil, false
	}
	return a, true
}

func asString(raw json.RawMessage) (string, bool) {
	var s string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// plain reports whether a top-level key is written the way both APIs write
// all of theirs, in lower-case letters, digits and underscores. No two keys
// written like that are the same to a reader that ignores case.
func plain(key string) bool {
	for i := 0; i < len(key); i++ {
		if c := key[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return key != ""
}

// fields opens an object inside the request and names the keys the gate reads
// in it. ok is false for a value of another shape. A key that differs from one
// of the names only in the case of its letters is an error. The other keys of
// such an object are the client's to choose, as in the schema of a tool.
func fields(raw json.RawMessage, names ...string) (m map[string]json.RawMessage, ok bool, err error) {
	if m, ok = asObject(raw); !ok {
		return nil, false, nil
	}
	for key := range m {
		for _, name := range names {
			if key != name && strings.EqualFold(key, name) {
				return nil, false, fault(422, "ambiguous_request")
			}
		}
	}
	return m, true, nil
}

// dated reports whether kind is one of the families, alone or followed by the
// date of a version, as in bash_20250124. A prefix alone is not enough: a tool
// the supplier runs may be named after one the client runs.
func dated(kind string, families []string) bool {
	for _, family := range families {
		rest, ok := strings.CutPrefix(kind, family)
		if !ok {
			continue
		}
		if rest == "" {
			return true
		}
		if len(rest) != 9 || rest[0] != '_' {
			continue
		}
		digits := true
		for i := 1; i < len(rest); i++ {
			digits = digits && rest[i] >= '0' && rest[i] <= '9'
		}
		if digits {
			return true
		}
	}
	return false
}

// oneOf checks a field that selects a price level against the values that
// leave the price as it is.
func oneOf(name string, raw json.RawMessage, standard ...string) error {
	if !given(raw) {
		return nil
	}
	value, ok := asString(raw)
	if !ok {
		return fault(422, "invalid_request")
	}
	for _, s := range standard {
		if value == s {
			return nil
		}
	}
	return refused(name + " " + label(value))
}

// nativeGate checks the body of a request before the native gateway serves it.
// It returns the fixed thinking budget of a messages request, or zero.
func nativeGate(protocol string, obj map[string]json.RawMessage) (thinking int64, err error) {
	for key := range obj {
		if !plain(key) {
			return 0, fault(422, "ambiguous_request")
		}
	}
	if protocol == "messages" {
		return messagesGate(obj)
	}
	return 0, responsesGate(obj)
}

// messagesRefused are the top-level fields of a messages request that are
// refused whatever they hold.
var messagesRefused = []string{
	// The code execution container, charged by the hour, and the files and
	// skills loaded into it.
	"container",
	// The supplier connects to MCP servers and runs their tools.
	"mcp_servers",
	// A summary on demand. The whole request is a model call that the usage
	// totals report as zero tokens, with the real count in usage.iterations.
	"compaction",
	// A refused request is run again on another model. The totals cover the
	// attempt that answered, and the others are in usage.iterations.
	"fallbacks",
	// The conversation is kept at the supplier between requests.
	"thread",
	// Cache diagnostics keep a fingerprint of the request at the supplier, at
	// a cost the documentation does not state.
	"diagnostics",
	// Moves the charge to another organization.
	"billing_policy",
}

// messagesToolFamilies are the tools Anthropic defines that run at the client,
// and the tool search, which runs at the supplier for the price of its tokens.
// A tool of another type runs at the supplier: web search for a fee per
// search, code execution by the container hour, the advisor as a call to a
// second model. One this list does not know cannot be told from those.
var messagesToolFamilies = []string{"bash", "text_editor", "computer", "computer_toolset", "browser_toolset", "memory", "wait",
	"tool_search_tool_regex", "tool_search_tool_bm25"}

// messagesEditFamilies are the context edits that take content out before the
// model reads the conversation.
var messagesEditFamilies = []string{"clear_tool_uses", "clear_thinking"}

func messagesGate(obj map[string]json.RawMessage) (thinking int64, err error) {
	for _, name := range messagesRefused {
		if given(obj[name]) {
			return 0, refused("field " + name)
		}
	}
	// Fast output is charged at twice the price, and inference in a chosen
	// region at 1.1 times.
	if err = oneOf("speed", obj["speed"], "standard"); err != nil {
		return 0, err
	}
	if err = oneOf("inference_geo", obj["inference_geo"], "global"); err != nil {
		return 0, err
	}
	if err = oneOf("service_tier", obj["service_tier"], "auto", "standard_only"); err != nil {
		return 0, err
	}
	if err = messagesContext(obj["context_management"]); err != nil {
		return 0, err
	}
	if given(obj["tools"]) {
		tools, ok := asArray(obj["tools"])
		if !ok {
			return 0, fault(422, "invalid_tools")
		}
		for _, tool := range tools {
			if err = messagesTool(tool); err != nil {
				return 0, err
			}
		}
	}
	if err = messagesInlineTools(obj["messages"]); err != nil {
		return 0, err
	}
	// The budget is read for the output limit of an account that has never
	// paid. Whether the thinking mode suits the model is the supplier's to say.
	config, ok, err := fields(obj["thinking"], "budget_tokens")
	if err != nil {
		return 0, err
	}
	if ok && given(config["budget_tokens"]) {
		if json.Unmarshal(config["budget_tokens"], &thinking) != nil || thinking < 0 {
			return 0, fault(422, "invalid_thinking")
		}
	}
	return thinking, nil
}

// Clearing tool results or thinking from the context is done before the model
// reads it. Any other edit is taken for compaction: the supplier calls a model
// for the summary and reports that call in usage.iterations, apart from the
// totals.
func messagesContext(raw json.RawMessage) error {
	if !given(raw) {
		return nil
	}
	config, ok, err := fields(raw, "edits")
	if err != nil {
		return err
	}
	if !ok {
		return fault(422, "invalid_request")
	}
	if !given(config["edits"]) {
		return nil
	}
	edits, ok := asArray(config["edits"])
	if !ok {
		return fault(422, "invalid_request")
	}
	for _, raw := range edits {
		edit, _, err := fields(raw, "type")
		if err != nil {
			return err
		}
		kind, ok := asString(edit["type"])
		if !ok {
			return fault(422, "invalid_request")
		}
		if !dated(kind, messagesEditFamilies) {
			return refused("context edit " + label(kind))
		}
	}
	return nil
}

func messagesTool(raw json.RawMessage) error {
	tool, ok, err := fields(raw, "type")
	if err != nil {
		return err
	}
	if !ok {
		return fault(422, "invalid_tools")
	}
	if !given(tool["type"]) {
		return nil
	}
	kind, ok := asString(tool["type"])
	if !ok {
		return fault(422, "invalid_tools")
	}
	if kind == "custom" || dated(kind, messagesToolFamilies) {
		return nil
	}
	return refused("tool type " + label(kind))
}

// A system message in the conversation can define a tool where it stands, in a
// tool_addition block, with all that an entry of tools can hold.
func messagesInlineTools(raw json.RawMessage) error {
	messages, _ := asArray(raw)
	for _, raw := range messages {
		message, _, err := fields(raw, "content")
		if err != nil {
			return err
		}
		blocks, _ := asArray(message["content"])
		for _, raw := range blocks {
			block, _, err := fields(raw, "type", "tool")
			if err != nil {
				return err
			}
			if kind, _ := asString(block["type"]); kind != "tool_addition" {
				continue
			}
			tool, ok, err := fields(block["tool"], "type", "definition")
			if err != nil {
				return err
			}
			if !ok {
				return fault(422, "invalid_tools")
			}
			kind, _ := asString(tool["type"])
			switch {
			case given(tool["definition"]):
				if err := messagesTool(tool["definition"]); err != nil {
					return err
				}
			case kind == "tool_reference":
				// A tool declared in tools, which was checked there.
			default:
				return refused("tool addition " + label(kind))
			}
		}
	}
	return nil
}

// responsesRefused are the top-level fields of a responses request that are
// refused whatever they hold.
var responsesRefused = []string{
	// The conversation is kept at the supplier, and with store forced off there
	// is nothing of this account's to refer to.
	"previous_response_id", "conversation",
	// A stored prompt is a reference to an object at the supplier too.
	"prompt",
	// The supplier summarizes the conversation with a model call of its own.
	"context_management",
	// A model call on the side that judges the request, at a cost the
	// documentation does not state.
	"moderation",
	// Settings of a background response, which is refused below.
	"background_options",
}

// responsesTools are the tool types that run at the client, and namespace,
// which groups them. The rest are run by the supplier: web and file search,
// the code interpreter, image generation, remote MCP servers, video reading.
// A type this list does not know cannot be told from those.
var responsesTools = map[string]bool{
	"function": true, "custom": true, "namespace": true, "local_shell": true, "shell": true, "apply_patch": true,
	"tool_search": true, "computer_use_preview": true, "computer": true,
}

func responsesGate(obj map[string]json.RawMessage) error {
	for _, name := range responsesRefused {
		if given(obj[name]) {
			return refused("field " + name)
		}
	}
	// A background response is fetched later, by a request this gateway does
	// not have, and its usage comes with that.
	if given(obj["background"]) && string(obj["background"]) != "false" {
		return refused("field background")
	}
	if err := oneOf("service_tier", obj["service_tier"], "auto", "default"); err != nil {
		return err
	}
	if err := responsesToolList(obj["tools"], 0); err != nil {
		return err
	}
	if !given(obj["input"]) {
		return nil
	}
	if _, text := asString(obj["input"]); text {
		return nil
	}
	items, ok := asArray(obj["input"])
	if !ok {
		return fault(422, "invalid_request")
	}
	for _, raw := range items {
		item, ok, err := fields(raw, "type", "role", "content", "tools")
		if err != nil {
			return err
		}
		if !ok {
			return fault(422, "invalid_request")
		}
		kind, _ := asString(item["type"])
		// A reference may omit its type and leave only an id, so an item
		// without a type has to be a message that carries its own content.
		if role, _ := asString(item["role"]); kind == "item_reference" || (kind == "" && (role == "" || !given(item["content"]))) {
			return refused("stored input item")
		}
		// Codex declares its tools in an input item, and the result of a tool
		// search brings more of them.
		if err := responsesToolList(item["tools"], 0); err != nil {
			return err
		}
	}
	return nil
}

func responsesToolList(raw json.RawMessage, depth int) error {
	if !given(raw) {
		return nil
	}
	tools, ok := asArray(raw)
	if !ok || depth > 4 {
		return fault(422, "invalid_tools")
	}
	for _, raw := range tools {
		tool, ok, err := fields(raw, "type", "tools", "environment", "execution")
		if err != nil {
			return err
		}
		if !ok {
			return fault(422, "invalid_tools")
		}
		kind, _ := asString(tool["type"])
		if !responsesTools[kind] {
			return refused("tool type " + label(kind))
		}
		// Two of the types run at either end. The shell runs at the client
		// only in a local environment, and otherwise in a container at the
		// supplier. The tool search runs at the client when it says so or says
		// nothing, which is how Codex sends it.
		if kind == "shell" {
			environment, _, err := fields(tool["environment"], "type")
			if err != nil {
				return err
			}
			if where, _ := asString(environment["type"]); where != "local" {
				return refused("a shell tool outside a local environment")
			}
		}
		if kind == "tool_search" && given(tool["execution"]) {
			if where, _ := asString(tool["execution"]); where != "client" {
				return refused("a tool search run by the supplier")
			}
		}
		if err := responsesToolList(tool["tools"], depth+1); err != nil {
			return err
		}
	}
	return nil
}

// dropClientMetadata removes the client_metadata of a responses request. Codex
// fills it with the ids of the installation, the session and the thread, which
// the supplier has no use for.
func dropClientMetadata(obj map[string]json.RawMessage, raw []byte) ([]byte, error) {
	if _, ok := obj["client_metadata"]; !ok {
		return raw, nil
	}
	clean, err := sjson.DeleteBytes(raw, "client_metadata")
	if err != nil || gjson.GetBytes(clean, "client_metadata").Exists() {
		return nil, fault(422, "invalid_request")
	}
	delete(obj, "client_metadata")
	return clean, nil
}
