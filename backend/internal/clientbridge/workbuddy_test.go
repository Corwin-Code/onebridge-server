package clientbridge

import (
	"encoding/json"
	"testing"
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
