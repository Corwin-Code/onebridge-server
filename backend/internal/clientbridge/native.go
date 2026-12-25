package clientbridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type NativeRules struct {
	ChatCompletions bool   `json:"chat_completions,omitempty"`
	CatalogVersion  int64  `json:"catalog_version,omitempty"`
	PilotBinding    string `json:"pilot_binding,omitempty"`
	OutputPolicy
	AllowedBetas    []string `json:"allowed_anthropic_betas"`
	Bearer          bool     `json:"messages_bearer"`
	Origin          string   `json:"verified_origin"`
	AccountID       int64    `json:"verified_account_id"`
	InputOverhead   *int64   `json:"input_overhead_tokens"`
	InputPerByte    int64    `json:"input_tokens_per_wire_byte"`
	MaxInput        int64    `json:"max_input_tokens"`
	OpaqueAllowance int64    `json:"opaque_reasoning_tokens_per_item"`
	NoCache         bool     `json:"cache_disabled"`
}
type NativeRequest struct {
	ID, RequestID, Model, PublicModel, Protocol, Version string
	GroupID                                              int64
	Rules                                                NativeRules
	Body                                                 []byte
	Cap                                                  int64
	Stream, IncludeUsage                                 bool
	Tariff                                               Tariff
}

// Walk every object before re-encoding the top-level request. Conflicting nested
// keys can otherwise have different meanings to the admission and upstream decoders.
func uniqueKeys(d *json.Decoder, depth int) error {
	if depth > 128 {
		return fault(422, "unsupported_budget_profile")
	}
	token, e := d.Token()
	if e != nil {
		return fault(422, "invalid_request")
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	if delimiter != '{' && delimiter != '[' {
		return fault(422, "invalid_request")
	}
	keys := map[string]struct{}{}
	for d.More() {
		if delimiter == '{' {
			k, e := d.Token()
			if e != nil {
				return fault(422, "invalid_request")
			}
			name, ok := k.(string)
			if !ok {
				return fault(422, "invalid_request")
			}
			if _, exists := keys[name]; exists {
				return fault(422, "ambiguous_request")
			}
			keys[name] = struct{}{}
		}
		if e := uniqueKeys(d, depth+1); e != nil {
			return e
		}
	}
	_, e = d.Token()
	if e != nil {
		return fault(422, "invalid_request")
	}
	return nil
}
func decodeObject(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := uniqueKeys(d, 0); e != nil {
		return nil, e
	}
	var obj map[string]json.RawMessage
	if d.Decode(new(any)) != io.EOF || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, fault(422, "invalid_request")
	}
	return obj, nil
}

// Codex sends a string map of client diagnostics. Consume it locally so
// client identifiers never become supplier input or affect the token budget.
// decodeObject has already checked all keys (including nested duplicates).
func consumeClientMetadata(protocol string, obj map[string]json.RawMessage, raw []byte) ([]byte, error) {
	v, ok := obj["client_metadata"]
	if !ok {
		return raw, nil
	}
	var fields map[string]any
	if protocol != "responses" || json.Unmarshal(v, &fields) != nil || fields == nil {
		return nil, fault(422, "unsupported_budget_profile")
	}
	for _, value := range fields {
		if _, ok := value.(string); !ok {
			return nil, fault(422, "unsupported_budget_profile")
		}
	}
	clean, err := sjson.DeleteBytes(raw, "client_metadata")
	if err != nil || gjson.GetBytes(clean, "client_metadata").Exists() {
		return nil, fault(422, "invalid_request")
	}
	delete(obj, "client_metadata")
	return clean, nil
}

// Native tool traffic may include function definitions and explicit history.
// Inputs with external or server-side cost require a separately verified tariff.
// History the supplier would load by reference is such an input: the byte bound
// only covers what travels in the request.
func inspectValue(value any, opaque *int64) error {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if e := inspectValue(item, opaque); e != nil {
				return e
			}
		}
	case map[string]any:
		if typ, ok := v["type"].(string); ok {
			switch typ {
			case "image", "document", "input_image", "input_file", "computer_use_preview", "web_search", "web_search_preview", "code_interpreter", "file_search", "mcp", "server_tool_use", "tool_search_tool_regex_20251119", "tool_search_tool_bm25_20251119", "item_reference":
				return fault(422, "unsupported_budget_profile")
			}
		}
		for k, item := range v {
			switch k {
			case "file_id", "image_url", "previous_response_id", "conversation", "container", "mcp_servers", "context_management":
				return fault(422, "unsupported_budget_profile")
			case "encrypted_content":
				*opaque++
			}
			if e := inspectValue(item, opaque); e != nil {
				return e
			}
		}
	}
	return nil
}

// An item reference may omit its type, leaving only an id. An item without a
// type therefore has to be a message that carries its own content.
func inlineHistory(items []any) bool {
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return false
		}
		if typ, _ := m["type"].(string); typ != "" {
			continue
		}
		if role, _ := m["role"].(string); role == "" || m["content"] == nil {
			return false
		}
	}
	return true
}
func validateInputs(protocol string, obj map[string]json.RawMessage) (tools bool, thinking, opaque int64, err error) {
	allowed := " model stream tools tool_choice temperature top_p metadata "
	if protocol == "messages" {
		allowed += " messages system max_tokens thinking stop_sequences top_k stream_options output_config cache_control prompt_cache_key prompt_cache_retention "
	} else {
		allowed += " input instructions max_output_tokens reasoning include store parallel_tool_calls text truncation prompt_cache_key prompt_cache_retention cache_control stream_options "
	}
	for k, v := range obj {
		if !slices.Contains(strings.Fields(allowed), k) {
			return false, 0, 0, fault(422, "unsupported_budget_profile")
		}
		if k == "tools" {
			var defs []struct {
				Type string `json:"type"`
				Name string `json:"name"`
			}
			if json.Unmarshal(v, &defs) != nil {
				return false, 0, 0, fault(422, "invalid_tools")
			}
			for _, d := range defs {
				if d.Name == "" || (protocol == "responses" && d.Type != "function") || (protocol == "messages" && d.Type != "" && d.Type != "custom") {
					return false, 0, 0, fault(422, "unsupported_budget_profile")
				}
			}
			tools = len(defs) > 0
		}
		var val any
		if json.Unmarshal(v, &val) != nil {
			return false, 0, 0, fault(422, "invalid_request")
		}
		if e := inspectValue(val, &opaque); e != nil {
			return false, 0, 0, e
		}
		if items, ok := val.([]any); ok && k == "input" && protocol == "responses" && !inlineHistory(items) {
			return false, 0, 0, fault(422, "unsupported_budget_profile")
		}
	}
	if v := obj["thinking"]; v != nil {
		var m struct {
			Type   string `json:"type"`
			Budget *int64 `json:"budget_tokens"`
		}
		if json.Unmarshal(v, &m) != nil {
			return false, 0, 0, fault(422, "invalid_thinking")
		}
		switch m.Type {
		case "enabled":
			if m.Budget == nil || *m.Budget < 1024 {
				return false, 0, 0, fault(422, "unsupported_budget_profile")
			}
			thinking = *m.Budget
		case "disabled":
		case "adaptive":
			// The model decides how far to think. Thinking is output and stays
			// under max_tokens, so the hold covers it without a budget. A
			// budget beside this mode asks for two modes at once.
			if m.Budget != nil {
				return false, 0, 0, fault(422, "unsupported_budget_profile")
			}
		default:
			return false, 0, 0, fault(422, "unsupported_budget_profile")
		}
	}
	return
}
func (s *Store) PrepareNative(ctx context.Context, d DeviceIdentity, protocol string, raw []byte) (NativeRequest, error) {
	return s.prepareNative(ctx, d, protocol, raw, nil)
}

// GPT continues to use the Responses adapter. For direct Chat routes keep the
// original validated messages with this request until the locked tariff selects
// the wire format. Never re-query the catalog between the hold and the send.
func (s *Store) PrepareWorkBuddy(ctx context.Context, d DeviceIdentity, raw []byte) (NativeRequest, error) {
	if d.Tool != "workbuddy" {
		return NativeRequest{}, fault(403, "wrong_device_tool")
	}
	converted, include, err := WorkBuddyRequest(raw)
	if err != nil {
		return NativeRequest{}, err
	}
	n, err := s.prepareNative(ctx, d, "responses", converted, raw)
	n.IncludeUsage = include
	return n, err
}

func (s *Store) prepareNative(ctx context.Context, d DeviceIdentity, protocol string, raw, chat []byte) (out NativeRequest, err error) {
	if !validTool(d.Tool) || (d.Tool == "claude_code" && protocol != "messages") || (d.Tool != "claude_code" && protocol != "responses") {
		return out, fault(403, "wrong_device_tool")
	}
	obj, e := decodeObject(raw)
	if e != nil {
		return out, e
	}
	if json.Unmarshal(obj["model"], &out.Model) != nil || out.Model == "" {
		return out, fault(422, "invalid_model")
	}
	if v := obj["stream"]; v != nil && json.Unmarshal(v, &out.Stream) != nil {
		return out, fault(422, "invalid_request")
	}
	raw, e = consumeClientMetadata(protocol, obj, raw)
	if e != nil {
		return out, e
	}
	hasTools, thinking, opaque, e := validateInputs(protocol, obj)
	if e != nil {
		return out, e
	}
	var rules, bands []byte
	var available, paid int64
	var low, trialRoute bool
	e = s.db.QueryRowContext(ctx, `SELECT t.version,t.group_id,t.rules,t.retail_bands,r.trial_available,
      COALESCE(w.available_paid+w.available_grant,0),COALESCE(w.available_paid,0),COALESCE(w.available_grant+w.held_grant>0 OR w.available_paid+w.held_paid<=500000000,true)
      FROM ob_tariff_versions t JOIN ob_effective_routes r ON r.tariff_version=t.version JOIN groups g ON g.id=t.group_id
      LEFT JOIN ob_wallets w ON w.user_id=$1 WHERE t.protocol=$2 AND t.model=$3 AND t.tool=$4 AND r.enabled AND t.effective_at<=now()
      AND t.purchase_unit IN ('USD','CNY') AND g.status='active' AND g.deleted_at IS NULL AND g.subscription_type='standard'
      AND (NOT g.is_exclusive OR EXISTS(SELECT 1 FROM user_allowed_groups a WHERE a.user_id=$1 AND a.group_id=g.id))
      AND (NOT (t.rules ? 'pilot_binding') OR t.rules->>'pilot_binding'=$5)
      ORDER BY (t.rules ? 'pilot_binding') DESC, (SELECT priority FROM ob_model_routes m WHERE m.model_id=t.model
        AND m.pricing_version::text=t.rules->>'catalog_version' AND m.group_id=t.group_id), t.effective_at DESC,t.version LIMIT 1`, d.User, protocol, out.Model, d.Tool, d.ID).Scan(&out.Version, &out.GroupID, &rules, &bands, &trialRoute, &available, &paid, &low)
	if errors.Is(e, sql.ErrNoRows) {
		return out, fault(503, "route_budget_unverified")
	}
	if e != nil {
		return out, e
	}
	out.Protocol = protocol
	if json.Unmarshal(rules, &out.Rules) != nil {
		return out, fault(503, "route_budget_unverified")
	}
	r := out.Rules
	// A legacy Responses route would silently lose the Chat-only switch.
	if !r.ChatCompletions && out.Model == deepSeekPro && gjson.GetBytes(chat, "thinking").Exists() {
		return out, fault(422, "unsupported_budget_profile")
	}
	if r.ChatCompletions {
		if chat == nil || d.Tool != "workbuddy" || r.CatalogVersion == 0 || r.PilotBinding != "" {
			return out, fault(403, "wrong_device_tool")
		}
		raw, opaque, e = directChatBody(chat, out.Stream)
		if e != nil {
			return out, e
		}
	}
	if r.PilotBinding != "" {
		if r.PilotBinding != d.ID || protocol != "responses" || obj["prompt_cache_retention"] != nil {
			return out, fault(422, "unsupported_budget_profile")
		}
	}
	u, e := url.Parse(r.Origin)
	if (r.CatalogVersion == 0 && (e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || r.AccountID <= 0)) || r.InputOverhead == nil || *r.InputOverhead < 0 || r.InputPerByte <= 0 || r.InputPerByte > 64 || r.MaxInput <= 0 || r.OpaqueAllowance < 0 {
		return out, fault(503, "route_budget_unverified")
	}
	if opaque > 0 && (r.OpaqueAllowance == 0 || r.OpaqueAllowance > math.MaxInt64/opaque) {
		return out, fault(422, "unsupported_budget_profile")
	}
	// The cap rewrite can add decimal digits or a previously omitted field.
	wireBound := int64(len(raw)) + 64
	if r.CatalogVersion > 0 {
		wireBound += 200
	}
	if *r.InputOverhead > math.MaxInt64-wireBound*r.InputPerByte || opaque*r.OpaqueAllowance > math.MaxInt64-*r.InputOverhead-wireBound*r.InputPerByte {
		return out, fault(422, "unsupported_budget_profile")
	}
	input := wireBound*r.InputPerByte + *r.InputOverhead + opaque*r.OpaqueAllowance
	if input > r.MaxInput {
		return out, fault(422, "unsupported_budget_profile")
	}
	out.Tariff, e = s.price(out.Version, bands)
	if e != nil {
		return out, fault(503, "route_budget_unverified")
	}
	if !r.NoCache {
		for _, band := range out.Tariff.bands {
			if band.read < 0 {
				return out, fault(503, "route_budget_unverified")
			}
			if protocol == "messages" {
				for _, ttl := range []string{"5m", "1h"} {
					if _, ok := band.writes[ttl]; !ok {
						return out, fault(503, "route_budget_unverified")
					}
				}
			}
		}
	}
	field := "max_tokens"
	if protocol == "responses" {
		field = "max_output_tokens"
	}
	var requested int64
	if v := obj[field]; v != nil {
		if json.Unmarshal(v, &requested) != nil || requested <= 0 {
			return out, fault(422, "unsupported_budget_profile")
		}
	}
	if protocol == "messages" && requested == 0 {
		return out, fault(422, "unsupported_budget_profile")
	}

	if !trialRoute {
		available = paid
	}
	if r.CatalogVersion > 0 {
		// Private trial output limits are not a commercial admission policy.
		low, hasTools = false, false
		if requested > 0 {
			r.Maximum = requested
		}
	}
	// The native gateway can leave the paid balance in debt. A debt buys
	// nothing here; it is a balance to top up, not a route that cannot be priced.
	available = max(available, 0)
	cap, hold, e := out.Tariff.Choose(input, requested, thinking, available, r.OutputPolicy, low, hasTools)
	if e != nil {
		return out, e
	}
	out.Cap = cap
	// Preserve the original prompt, cache annotations and tool order byte-for-byte.
	if r.ChatCompletions {
		field = "max_tokens"
	}
	out.Body, e = sjson.SetBytes(raw, field, cap)
	if e != nil {
		return out, e
	}
	// Responses are stored unless the request says otherwise. Stored output
	// keeps customer content at the supplier and can be referenced as input.
	if protocol == "responses" && !r.ChatCompletions {
		if out.Body, e = sjson.SetBytes(out.Body, "store", false); e != nil {
			return out, e
		}
	}
	if int64(len(out.Body)) > wireBound {
		return out, fault(503, "route_budget_unverified")
	}
	h := sha256.Sum256(out.Body)
	out.RequestID = uuid.NewString()
	out.ID, e = s.Reserve(ctx, Admission{UserID: d.User, BindingID: d.ID, RequestID: out.RequestID, TariffVersion: out.Version, BodyHash: h[:], OutputCap: cap, Hold: hold, InputBound: input, EvidenceDeadline: time.Now().Add(24 * time.Hour)})
	return out, e
}
