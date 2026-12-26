//go:build unit

package clientbridge

import (
	"encoding/json"
	"testing"
)

// The version of a private route is a digest of this encoding. A field added
// to or removed from it gives every installed route a new version: the check
// reports it uninstalled, and applying its file again installs a second one.
func TestPrivateRouteVersionShape(t *testing.T) {
	overhead := int64(0)
	raw, err := json.Marshal(PrivateRoute{Group: 1, User: 2, Binding: "b", Tool: "codex_cli", Model: "fixture", Pricing: 3,
		Rules: NativeRules{PilotBinding: "b", InputOverhead: &overhead}})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"group_id":1,"user_id":2,"binding_id":"b","tool":"codex_cli","model":"fixture","pricing_version":3,"rules":{"pilot_binding":"b","maximum_output_tokens":0,"minimum_tool_output_tokens":0,"supports_2048":false,"allowed_anthropic_betas":null,"messages_bearer":false,"verified_origin":"","verified_account_id":0,"input_overhead_tokens":0,"input_tokens_per_wire_byte":0,"max_input_tokens":0,"opaque_reasoning_tokens_per_item":0,"cache_disabled":false},"quote":{"currency":"","exchange_rate":"","input_per_million":"","cache_read_per_million":"","output_per_million":"","cache_write_per_million":"","evidence_sha256":""}}`
	if string(raw) != want {
		t.Fatalf("encoding changed:\n got %s\nwant %s", raw, want)
	}
}
