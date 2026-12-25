package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func loadWith(t *testing.T, yaml string) (*Config, error) {
	t.Helper()
	resetViperWithJWTSecret(t)
	file := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(file, []byte(yaml), 0o600))
	t.Setenv("CONFIG_FILE", file)
	return Load()
}

// An installation that names no list gets the gate of a gateway that charges
// for tokens and for nothing else.
func TestLoadOneBridgeNativeGateDefaults(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	want := DefaultNativeGate()
	require.Equal(t, want.Messages, cfg.OneBridge.NativeGate.Messages)
	require.Equal(t, want.Responses.Refuse, cfg.OneBridge.NativeGate.Responses.Refuse)
	require.Equal(t, want.Responses.Only, cfg.OneBridge.NativeGate.Responses.Only)
	require.Equal(t, want.Responses.Tools, cfg.OneBridge.NativeGate.Responses.Tools)
	require.Empty(t, cfg.OneBridge.NativeGate.Responses.ContextEdits)
	require.NoError(t, want.validate())

	// What the supplier runs, bills apart from the totals or keeps is out.
	require.Subset(t, want.Messages.Refuse, []string{"container", "mcp_servers", "compaction", "fallbacks", "thread"})
	require.Subset(t, want.Responses.Refuse, []string{"previous_response_id", "context_management", "background"})
	require.NotContains(t, want.Messages.Tools, "web_search")
	require.NotContains(t, want.Messages.Tools, "*")
	require.NotContains(t, want.Responses.Tools, "web_search")
	require.NotContains(t, want.Messages.ContextEdits, "compact")
}

// A list in the configuration replaces the default one whole, so an entry is
// taken out by leaving it out, and an empty list refuses nothing. The lists
// that are not named keep their defaults.
func TestLoadOneBridgeNativeGateFromFile(t *testing.T) {
	cfg, err := loadWith(t, `
onebridge:
  native_billing: true
  native_gate:
    messages:
      refuse: [container, output_config.rendering]
      only: []
      tools: [bash, web_search]
    responses:
      tools: ["*"]
gateway:
  usage_record:
    overflow_policy: sync
billing:
  inflight_reservation:
    enabled: true
`)
	require.NoError(t, err)
	gate, want := cfg.OneBridge.NativeGate, DefaultNativeGate()
	require.Equal(t, []string{"container", "output_config.rendering"}, gate.Messages.Refuse)
	require.Empty(t, gate.Messages.Only)
	require.Equal(t, []string{"bash", "web_search"}, gate.Messages.Tools)
	require.Equal(t, want.Messages.ContextEdits, gate.Messages.ContextEdits)
	require.Equal(t, []string{"*"}, gate.Responses.Tools)
	require.Equal(t, want.Responses.Refuse, gate.Responses.Refuse)
	require.Equal(t, want.Responses.Only, gate.Responses.Only)

	// The environment can replace a list too, with commas between entries.
	resetViperWithJWTSecret(t)
	t.Setenv("ONEBRIDGE_NATIVE_GATE_MESSAGES_TOOLS", "bash,memory")
	t.Setenv("ONEBRIDGE_NATIVE_GATE_RESPONSES_ONLY", "service_tier=auto")
	cfg, err = Load()
	require.NoError(t, err)
	require.Equal(t, []string{"bash", "memory"}, cfg.OneBridge.NativeGate.Messages.Tools)
	require.Equal(t, []string{"service_tier=auto"}, cfg.OneBridge.NativeGate.Responses.Only)
	require.Equal(t, want.Messages.Refuse, cfg.OneBridge.NativeGate.Messages.Refuse)
}

// An entry the gate could not read would refuse nothing, so the gateway does
// not start with one.
func TestLoadOneBridgeNativeGateRejectsWhatItCannotRead(t *testing.T) {
	const on = `
gateway:
  usage_record:
    overflow_policy: sync
billing:
  inflight_reservation:
    enabled: true
onebridge:
  native_billing: true
  native_gate:
`
	for name, lists := range map[string]string{
		"a key in capitals":            "    messages:\n      refuse: [Speed]\n",
		"an empty name":                "    messages:\n      refuse: [\"\"]\n",
		"a path that ends in a dot":    "    responses:\n      refuse: [reasoning.]\n",
		"a path through an array":      "    messages:\n      refuse: [\"tools[0].type\"]\n",
		"a value without a field":      "    messages:\n      only: [\"=fast\"]\n",
		"a field without a value":      "    messages:\n      only: [speed]\n",
		"a value with a space":         "    responses:\n      only: [\"service_tier=auto default\"]\n",
		"a tool type in capitals":      "    messages:\n      tools: [Bash]\n",
		"a tool type with a wildcard":  "    messages:\n      tools: [\"web_*\"]\n",
		"a supplier tool on messages":  "    messages:\n      tools: [\"shell@supplier\"]\n",
		"another type at the supplier": "    responses:\n      tools: [\"web_search@supplier\"]\n",
		"an edit in capitals":          "    messages:\n      context_edits: [Compact]\n",
		"context edits on responses":   "    responses:\n      context_edits: [compact]\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadWith(t, on+lists)
			require.ErrorContains(t, err, "onebridge.native_gate.")

			// The same lists are inert while the path is off.
			_, err = loadWith(t, "onebridge:\n  native_billing: false\n  native_gate:\n"+lists)
			require.NoError(t, err)
		})
	}

	_, err := loadWith(t, on+"    messages:\n      refuse: [output_config.task_budget, a_1.b_2]\n      only: [\"speed=standard\", \"a.b=Value-1.0\"]\n      tools: [\"*\"]\n      context_edits: [\"*\", compact_20260112]\n"+
		"    responses:\n      tools: [\"shell@supplier\", \"tool_search@supplier\", web_search]\n")
	require.NoError(t, err)
}
