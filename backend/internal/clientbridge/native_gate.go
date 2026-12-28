package clientbridge

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// The native gateway charges from the token counts in the usage the supplier
// reports, at the price of the model the request names. Some requests cost
// more than that covers:
//
//   - tools the supplier runs, some for a fee per use;
//   - calls to a model on the side, whose usage is reported apart from the
//     totals the gateway reads;
//   - price levels of their own.
//
// The gate lets them through all the same: the retail price is set to cover
// them, and the supplier's bill is read against what was charged. The gate is
// the brake for the day one of them costs more than that. What it refuses is
// listed in configuration, so an entry is added without a release and taken
// out again when the gateway has learned to charge for it.
//
// A feature is kept out by naming it: a field in Refuse, a value by leaving it
// out of Only, a tool type in RefuseTools, a context edit in
// RefuseContextEdits. What no list names goes through, a new field or a new
// tool type of a client included. Tools and ContextEdits are the other way
// round and name what is let through, for an operator who would rather keep
// out every type the gateway does not know.
//
// The lists an installation starts with refuse only conversation state kept
// at the supplier, which this path has none of.
//
// There is a set of lists for each protocol a tool speaks: messages for Claude
// Code, responses for Codex, and chat, the chat completions of WorkBuddy.
//
// The gate and the supplier have to read a request the same way, and the
// supplier is unknown: it may be another gateway. So every object is read as a
// map, which matches a key exactly, and a key that would be read differently
// by a program that ignores the case of its letters is refused. Decoding into
// a Go struct does that: it takes "Tools" for tools.

// GateRules lists what the gate does with the requests of one protocol.
type GateRules struct {
	// Refuse names the fields that are refused when a request sets them. A name
	// is a path of keys from the top of the request, such as mcp_servers or
	// output_config.format. A field that holds null or false is not set.
	Refuse []string
	// Only names the values a field may hold, as path=value. A field that has
	// an entry is refused when it holds a value without one.
	Only []string
	// Tools are the tool types let through, and "*" lets every type through.
	// On the messages protocol a name also covers its dated versions, as bash
	// covers bash_20250124. On the responses protocol shell and tool_search
	// are let through where the client runs them, and shell@supplier and
	// tool_search@supplier let them through where the supplier does.
	Tools []string
	// RefuseTools are the tool types refused whatever Tools lets through, by
	// the same naming. shell@supplier and tool_search@supplier refuse the two
	// where the supplier runs them and leave them to the client.
	RefuseTools []string
	// ContextEdits are the context edits of a messages request let through,
	// by the same naming as Tools.
	ContextEdits []string
	// RefuseContextEdits are the context edits refused whatever ContextEdits
	// lets through.
	RefuseContextEdits []string
}

// Gate is the feature gate of the native path.
type Gate struct {
	messages, responses, chat gateRules
}

type gateRules struct {
	refuse      [][]string
	only        []gateValues
	tools       []string
	refuseTools []string
	edits       []string
	refuseEdits []string
}

type gateValues struct {
	path   []string
	values []string
}

// NewGate reads the lists. Their form is checked where the configuration is
// loaded.
func NewGate(messages, responses, chat GateRules) *Gate {
	read := func(in GateRules) gateRules {
		out := gateRules{tools: in.Tools, refuseTools: in.RefuseTools, edits: in.ContextEdits, refuseEdits: in.RefuseContextEdits}
		for _, name := range in.Refuse {
			out.refuse = append(out.refuse, strings.Split(name, "."))
		}
	entries:
		for _, entry := range in.Only {
			name, value, _ := strings.Cut(entry, "=")
			for i := range out.only {
				if strings.Join(out.only[i].path, ".") == name {
					out.only[i].values = append(out.only[i].values, value)
					continue entries
				}
			}
			out.only = append(out.only, gateValues{path: strings.Split(name, "."), values: []string{value}})
		}
		return out
	}
	return &Gate{messages: read(messages), responses: read(responses), chat: read(chat)}
}

func has(list []string, name string) bool {
	for _, entry := range list {
		if entry == name {
			return true
		}
	}
	return false
}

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

// at returns the value a path of keys leads to, or nothing when the request
// does not hold it. Top-level keys were checked by plain, and each object on
// the way is checked for the next key written in other letters.
func at(obj map[string]json.RawMessage, path []string) (json.RawMessage, error) {
	for i := 0; i < len(path)-1; i++ {
		next, ok, err := fields(obj[path[i]], path[i+1])
		if err != nil || !ok {
			return nil, err
		}
		obj = next
	}
	return obj[path[len(path)-1]], nil
}

// dated reports whether a list of what is let through covers kind. "*" covers
// every kind, and a family covers what named says it does.
func dated(kind string, families []string) bool {
	return has(families, "*") || named(kind, families)
}

// named reports whether kind is one of the families, alone or followed by the
// date of a version, as in bash_20250124. A prefix alone is not enough: a tool
// the supplier runs may be named after one the client runs.
func named(kind string, families []string) bool {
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

// check refuses a request that asks for what the lists do not let through.
func (g *Gate) check(protocol string, obj map[string]json.RawMessage) error {
	for key := range obj {
		if !plain(key) {
			return fault(422, "ambiguous_request")
		}
	}
	rules := g.responses
	switch protocol {
	case "messages":
		rules = g.messages
	case "chat":
		rules = g.chat
	}
	for _, path := range rules.refuse {
		value, err := at(obj, path)
		if err != nil {
			return err
		}
		if given(value) && string(value) != "false" {
			return refused("field " + strings.Join(path, "."))
		}
	}
	// A field that selects a price level may hold the values that leave the
	// price as it is.
	for _, only := range rules.only {
		raw, err := at(obj, only.path)
		if err != nil {
			return err
		}
		if !given(raw) {
			continue
		}
		value, ok := asString(raw)
		if !ok {
			return fault(422, "invalid_request")
		}
		if !has(only.values, value) {
			return refused(strings.Join(only.path, ".") + " " + label(value))
		}
	}
	switch protocol {
	case "messages":
		return rules.messages(obj)
	case "chat":
		return rules.chatTools(obj["tools"])
	}
	return rules.responses(obj)
}

func (r gateRules) messages(obj map[string]json.RawMessage) error {
	if err := r.contextEdits(obj["context_management"]); err != nil {
		return err
	}
	if given(obj["tools"]) {
		tools, ok := asArray(obj["tools"])
		if !ok {
			return fault(422, "invalid_tools")
		}
		for _, tool := range tools {
			if err := r.messagesTool(tool); err != nil {
				return err
			}
		}
	}
	return r.inlineTools(obj["messages"])
}

// thinkingBudget reads the fixed thinking budget of a messages request, or
// zero. It is needed for the output limit of an account that has never paid.
// Whether the thinking mode suits the model is the supplier's to say.
func thinkingBudget(raw json.RawMessage) (budget int64, err error) {
	config, ok, err := fields(raw, "budget_tokens")
	if err != nil {
		return 0, err
	}
	if ok && given(config["budget_tokens"]) {
		if json.Unmarshal(config["budget_tokens"], &budget) != nil || budget < 0 {
			return 0, fault(422, "invalid_thinking")
		}
	}
	return budget, nil
}

// Clearing tool results or thinking from the context is done before the model
// reads it. Compaction is the edit that costs more: the supplier calls a model
// for the summary and reports that call in usage.iterations, apart from the
// totals.
func (r gateRules) contextEdits(raw json.RawMessage) error {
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
		if named(kind, r.refuseEdits) || !dated(kind, r.edits) {
			return refused("context edit " + label(kind))
		}
	}
	return nil
}

// A tool without a type, or of the type custom, is one the client defines and
// runs. The types Anthropic defines run at either end.
func (r gateRules) messagesTool(raw json.RawMessage) error {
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
	if kind == "custom" || (dated(kind, r.tools) && !named(kind, r.refuseTools)) {
		return nil
	}
	return refused("tool type " + label(kind))
}

// A system message in the conversation can define a tool where it stands, in a
// tool_addition block, with all that an entry of tools can hold.
func (r gateRules) inlineTools(raw json.RawMessage) error {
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
				if err := r.messagesTool(tool["definition"]); err != nil {
					return err
				}
			case kind == "tool_reference" || has(r.tools, "*"):
				// A tool declared in tools, which was checked there.
			default:
				return refused("tool addition " + label(kind))
			}
		}
	}
	return nil
}

func (r gateRules) responses(obj map[string]json.RawMessage) error {
	if err := r.responsesTools(obj["tools"], 0); err != nil {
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
	// An input item can stand for one the supplier stored. That goes with
	// previous_response_id: where the one is refused, so is the other.
	stored := false
	for _, path := range r.refuse {
		stored = stored || (len(path) == 1 && path[0] == "previous_response_id")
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
		if role, _ := asString(item["role"]); stored && (kind == "item_reference" || (kind == "" && (role == "" || !given(item["content"])))) {
			return refused("stored input item")
		}
		// Codex declares its tools in an input item, and the result of a tool
		// search brings more of them.
		if err := r.responsesTools(item["tools"], 0); err != nil {
			return err
		}
	}
	return nil
}

func (r gateRules) responsesTools(raw json.RawMessage, depth int) error {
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
		if has(r.refuseTools, kind) || (!has(r.tools, kind) && !has(r.tools, "*")) {
			return refused("tool type " + label(kind))
		}
		// Two of the types run at either end. The shell runs at the client
		// only in a local environment, and otherwise in a container at the
		// supplier. The tool search is let through when it names the client or
		// names nobody, which is how Codex sends it.
		if kind == "shell" && !r.atSupplier("shell") {
			environment, _, err := fields(tool["environment"], "type")
			if err != nil {
				return err
			}
			if where, _ := asString(environment["type"]); where != "local" {
				return refused("a shell tool outside a local environment")
			}
		}
		if kind == "tool_search" && given(tool["execution"]) && !r.atSupplier("tool_search") {
			if where, _ := asString(tool["execution"]); where != "client" {
				return refused("a tool search run by the supplier")
			}
		}
		if err := r.responsesTools(tool["tools"], depth+1); err != nil {
			return err
		}
	}
	return nil
}

// The tools of a chat request are functions the client runs, each with its
// type. A supplier may know more types than that, and runs those itself.
func (r gateRules) chatTools(raw json.RawMessage) error {
	if !given(raw) {
		return nil
	}
	tools, ok := asArray(raw)
	if !ok {
		return fault(422, "invalid_tools")
	}
	for _, raw := range tools {
		tool, ok, err := fields(raw, "type")
		if err != nil {
			return err
		}
		if !ok {
			return fault(422, "invalid_tools")
		}
		kind, _ := asString(tool["type"])
		if has(r.refuseTools, kind) || (!has(r.tools, kind) && !has(r.tools, "*")) {
			return refused("tool type " + label(kind))
		}
	}
	return nil
}

// atSupplier reports whether a tool type of the responses protocol that runs
// at either end is let through where the supplier runs it.
func (r gateRules) atSupplier(kind string) bool {
	return (has(r.tools, kind+"@supplier") || has(r.tools, "*")) && !has(r.refuseTools, kind+"@supplier")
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
