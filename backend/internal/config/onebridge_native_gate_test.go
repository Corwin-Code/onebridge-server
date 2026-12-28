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

// An installation that names no list lets through whatever a client asks for
// and refuses only state kept at the supplier.
func TestLoadOneBridgeNativeGateDefaults(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	gate, want := cfg.OneBridge.NativeGate, DefaultNativeGate()
	require.Equal(t, []string{"thread"}, gate.Messages.Refuse)
	require.Equal(t, []string{"*"}, gate.Messages.Tools)
	require.Equal(t, []string{"*"}, gate.Messages.ContextEdits)
	require.Equal(t, []string{"previous_response_id", "conversation", "prompt", "background_options", "background"}, gate.Responses.Refuse)
	require.Equal(t, []string{"*"}, gate.Responses.Tools)
	// The chat protocol keeps no state at the supplier that a list could name.
	require.Equal(t, []string{"*"}, gate.Chat.Tools)
	for _, list := range [][]string{gate.Messages.Only, gate.Messages.RefuseTools, gate.Messages.RefuseContextEdits,
		gate.Responses.Only, gate.Responses.RefuseTools, gate.Responses.ContextEdits, gate.Responses.RefuseContextEdits,
		gate.Chat.Refuse, gate.Chat.Only, gate.Chat.RefuseTools, gate.Chat.ContextEdits, gate.Chat.RefuseContextEdits} {
		require.Empty(t, list)
	}
	require.Equal(t, want.Messages.Refuse, gate.Messages.Refuse)
	require.Equal(t, want.Responses.Refuse, gate.Responses.Refuse)
	require.NoError(t, want.validate())

	// The strict lists are the record of what costs more than its tokens. No
	// installation starts with them.
	strict := StrictNativeGate()
	require.NoError(t, strict.validate())
	require.Subset(t, strict.Messages.Refuse, []string{"container", "mcp_servers", "compaction", "fallbacks", "thread"})
	require.Subset(t, strict.Responses.Refuse, []string{"previous_response_id", "context_management", "background"})
	require.NotContains(t, strict.Messages.Tools, "web_search")
	require.NotContains(t, strict.Messages.Tools, "*")
	require.NotContains(t, strict.Responses.Tools, "web_search")
	require.NotContains(t, strict.Messages.ContextEdits, "compact")
	require.Contains(t, strict.Chat.Refuse, "web_search_options")
	require.NotContains(t, strict.Chat.Tools, "*")
	// Whatever the default lists refuse, the strict ones refuse too.
	require.Subset(t, strict.Messages.Refuse, want.Messages.Refuse)
	require.Subset(t, strict.Responses.Refuse, want.Responses.Refuse)
}

// A list in the configuration replaces the default one whole, so an entry is
// taken out by leaving it out, and an empty list refuses nothing. The lists
// that are not named keep their defaults.
func TestLoadOneBridgeNativeGateFromFile(t *testing.T) {
	cfg, err := loadWith(t, `
onebridge:
  enabled: true
  native_gate:
    messages:
      refuse: [container, output_config.rendering]
      only: ["speed=standard"]
      tools: [bash, web_search]
      refuse_context_edits: [compact]
    responses:
      refuse: []
      refuse_tools: [web_search, "shell@supplier"]
    chat:
      refuse: [web_search_options, audio]
      only: ["service_tier=default"]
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
	require.Equal(t, []string{"speed=standard"}, gate.Messages.Only)
	require.Equal(t, []string{"bash", "web_search"}, gate.Messages.Tools)
	require.Empty(t, gate.Messages.RefuseTools)
	require.Equal(t, want.Messages.ContextEdits, gate.Messages.ContextEdits)
	require.Equal(t, []string{"compact"}, gate.Messages.RefuseContextEdits)
	require.Empty(t, gate.Responses.Refuse)
	require.Equal(t, want.Responses.Tools, gate.Responses.Tools)
	require.Equal(t, []string{"web_search", "shell@supplier"}, gate.Responses.RefuseTools)
	require.Empty(t, gate.Responses.Only)
	require.Equal(t, []string{"web_search_options", "audio"}, gate.Chat.Refuse)
	require.Equal(t, []string{"service_tier=default"}, gate.Chat.Only)
	require.Equal(t, want.Chat.Tools, gate.Chat.Tools)

	// The environment can replace a list too, with commas between entries.
	resetViperWithJWTSecret(t)
	t.Setenv("ONEBRIDGE_NATIVE_GATE_MESSAGES_TOOLS", "bash,memory")
	t.Setenv("ONEBRIDGE_NATIVE_GATE_MESSAGES_REFUSE_TOOLS", "web_search,code_execution")
	t.Setenv("ONEBRIDGE_NATIVE_GATE_MESSAGES_REFUSE_CONTEXT_EDITS", "compact")
	t.Setenv("ONEBRIDGE_NATIVE_GATE_RESPONSES_ONLY", "service_tier=auto")
	t.Setenv("ONEBRIDGE_NATIVE_GATE_RESPONSES_REFUSE_TOOLS", "web_search")
	t.Setenv("ONEBRIDGE_NATIVE_GATE_CHAT_REFUSE", "web_search_options")
	cfg, err = Load()
	require.NoError(t, err)
	require.Equal(t, []string{"bash", "memory"}, cfg.OneBridge.NativeGate.Messages.Tools)
	require.Equal(t, []string{"web_search", "code_execution"}, cfg.OneBridge.NativeGate.Messages.RefuseTools)
	require.Equal(t, []string{"compact"}, cfg.OneBridge.NativeGate.Messages.RefuseContextEdits)
	require.Equal(t, []string{"service_tier=auto"}, cfg.OneBridge.NativeGate.Responses.Only)
	require.Equal(t, []string{"web_search"}, cfg.OneBridge.NativeGate.Responses.RefuseTools)
	require.Equal(t, []string{"web_search_options"}, cfg.OneBridge.NativeGate.Chat.Refuse)
	require.Equal(t, want.Messages.Refuse, cfg.OneBridge.NativeGate.Messages.Refuse)
	require.Equal(t, want.Responses.Refuse, cfg.OneBridge.NativeGate.Responses.Refuse)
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
  enabled: true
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
		"context edits on chat":        "    chat:\n      context_edits: [compact]\n",
		"a supplier tool on chat":      "    chat:\n      tools: [\"shell@supplier\"]\n",
		"a chat field in capitals":     "    chat:\n      refuse: [Audio]\n",
		"every tool type refused":      "    messages:\n      refuse_tools: [\"*\"]\n",
		"a refused type in capitals":   "    responses:\n      refuse_tools: [Web_Search]\n",
		"a refused supplier tool here": "    messages:\n      refuse_tools: [\"tool_search@supplier\"]\n",
		"another refused at supplier":  "    responses:\n      refuse_tools: [\"web_search@supplier\"]\n",
		"every context edit refused":   "    messages:\n      refuse_context_edits: [\"*\"]\n",
		"refused edits on responses":   "    responses:\n      refuse_context_edits: [compact]\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadWith(t, on+lists)
			require.ErrorContains(t, err, "onebridge.native_gate.")

			// The same lists are inert where OneBridge is off.
			_, err = loadWith(t, "onebridge:\n  enabled: false\n  native_gate:\n"+lists)
			require.NoError(t, err)
		})
	}

	_, err := loadWith(t, on+"    messages:\n      refuse: [output_config.task_budget, a_1.b_2]\n      only: [\"speed=standard\", \"a.b=Value-1.0\"]\n      tools: [\"*\"]\n      context_edits: [\"*\", compact_20260112]\n"+
		"      refuse_tools: [web_search, advisor_20260301]\n      refuse_context_edits: [compact]\n"+
		"    responses:\n      tools: [\"shell@supplier\", \"tool_search@supplier\", web_search]\n      refuse_tools: [\"shell@supplier\", \"tool_search@supplier\", image_generation]\n")
	require.NoError(t, err)
}
