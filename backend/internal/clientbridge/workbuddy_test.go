package clientbridge

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestWorkBuddyRequest(t *testing.T) {
	cases := []struct {
		name, fields string
		want         bool
	}{
		{"small explicit client cap", `"max_tokens":127`, true},
		{"both caps differ", `"max_tokens":127,"max_completion_tokens":130`, false},
		{"invalid cap", `"max_tokens":0`, false},
		{"parallel completions", `"n":2`, false},
		{"duplicate key", `"max_tokens":2,"max_tokens":100`, false},
		{"server side tool", `"tools":[{"type":"web_search"}]`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wire, _, e := WorkBuddyRequest([]byte(`{"model":"native","messages":[{"role":"user","content":"hello"}],` + c.fields + "}"))
			if (e == nil) != c.want {
				t.Fatalf("unexpected result: %v", e)
			}
			if c.want {
				var body map[string]any
				if json.Unmarshal(wire, &body) != nil || body["max_output_tokens"] != float64(127) || body["stream"] == true || body["input"] == nil {
					t.Fatal("lost or increased cap, stream mode or input")
				}
			}
		})
	}
}

func TestWorkBuddyDeepSeekThinking(t *testing.T) {
	const pro = "deepseek-v4-pro"
	for _, tc := range []struct {
		name, model, fields, reason string
	}{
		{"enabled", pro, `"thinking":{"type":"enabled"}`, ""},
		{"disabled with effort", pro, `"thinking":{"type":"disabled"},"reasoning_effort":"high"`, ""},
		{"missing type", pro, `"thinking":{}`, "unsupported_budget_profile"},
		{"null", pro, `"thinking":null`, "unsupported_budget_profile"},
		{"boolean", pro, `"thinking":true`, "unsupported_budget_profile"},
		{"string", pro, `"thinking":"enabled"`, "unsupported_budget_profile"},
		{"array", pro, `"thinking":[{"type":"enabled"}]`, "unsupported_budget_profile"},
		{"wrong type", pro, `"thinking":{"type":true}`, "unsupported_budget_profile"},
		{"unknown mode", pro, `"thinking":{"type":"adaptive"}`, "unsupported_budget_profile"},
		{"wrong case", pro, `"thinking":{"Type":"enabled"}`, "unsupported_budget_profile"},
		{"budget override", pro, `"thinking":{"type":"enabled","budget_tokens":4096}`, "unsupported_budget_profile"},
		{"extra field", pro, `"thinking":{"type":"disabled","extra":null}`, "unsupported_budget_profile"},
		{"duplicate type", pro, `"thinking":{"type":"enabled","ty\u0070e":"disabled"}`, "ambiguous_request"},
		{"duplicate switch", pro, `"thinking":{"type":"enabled"},"thinking":{"type":"disabled"}`, "ambiguous_request"},
		{"unknown sibling", pro, `"thinking":{"type":"enabled"},"other":0`, "unsupported_budget_profile"},
		{"conflicting caps", pro, `"thinking":{"type":"enabled"},"max_completion_tokens":9`, "invalid_output_cap"},
		{"flash", "deepseek-v4.1-flash", `"thinking":{"type":"enabled"}`, "unsupported_budget_profile"},
		{"model suffix", pro + "-test", `"thinking":{"type":"enabled"}`, "unsupported_budget_profile"},
		{"gemini", "gemini-4-neon", `"thinking":{"type":"disabled"}`, "unsupported_budget_profile"},
		{"gpt", "gpt-6.2-sol", `"thinking":{"type":"enabled"}`, "unsupported_budget_profile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}],"max_tokens":8,"stream":true,"stream_options":{"include_usage":true},%s}`, tc.model, tc.fields)
			wire, include, err := WorkBuddyRequest([]byte(raw))
			if tc.reason != "" {
				var problem *Fault
				require.ErrorAs(t, err, &problem)
				require.Equal(t, 422, problem.Status)
				require.Equal(t, tc.reason, problem.Reason)
				return
			}
			require.NoError(t, err)
			require.True(t, include)
			require.EqualValues(t, 8, gjson.GetBytes(wire, "max_output_tokens").Int())
			require.False(t, gjson.GetBytes(wire, "thinking").Exists())
		})
	}
}
