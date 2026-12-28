package config

import (
	"fmt"
	"regexp"

	"github.com/spf13/viper"
)

// NativeGateConfig lists what the feature gate of the native path keeps out of
// the requests of each protocol. The native gateway charges from the usage the
// supplier reports. What a feature costs beyond that is covered by the retail
// price and watched in the supplier's bill, so the lists start open and a
// client gets what its tool asks for. They stay as the brake: an entry is
// added when a feature turns out to cost more than the price covers, and
// taken out again when the gateway has learned to charge for it.
type NativeGateConfig struct {
	Messages  NativeGateRules `mapstructure:"messages"`
	Responses NativeGateRules `mapstructure:"responses"`
	// Chat are the lists of the chat completions protocol.
	Chat NativeGateRules `mapstructure:"chat"`
}

// NativeGateRules are the lists of one protocol. A list in the configuration
// replaces the default one whole.
type NativeGateRules struct {
	// Refuse names fields that are refused when a request sets them, each as a
	// path of keys from the top of the request.
	Refuse []string `mapstructure:"refuse"`
	// Only names the values a field may hold, as path=value. A field that has
	// an entry is refused when it holds a value without one.
	Only []string `mapstructure:"only"`
	// Tools are the tool types let through, and * lets every type through.
	Tools []string `mapstructure:"tools"`
	// RefuseTools are tool types refused whatever Tools lets through. It keeps
	// one type out while the others, and the ones not yet invented, stay open.
	RefuseTools []string `mapstructure:"refuse_tools"`
	// ContextEdits are the context edits of a messages request let through,
	// and * lets every edit through.
	ContextEdits []string `mapstructure:"context_edits"`
	// RefuseContextEdits are context edits refused whatever ContextEdits lets
	// through.
	RefuseContextEdits []string `mapstructure:"refuse_context_edits"`
}

// DefaultNativeGate lets through whatever a client asks for. The supplier
// decides what it serves, and the wallet is charged from the usage it reports.
//
// What stays refused is state kept at the supplier. Requests go out with store
// off and the gateway serves no request that reads such state back, so there
// is nothing of the account's to refer to, and a client is told so here
// instead of by an error of the supplier. These entries go when the gateway
// keeps conversations at the supplier.
func DefaultNativeGate() NativeGateConfig {
	return NativeGateConfig{
		Messages: NativeGateRules{
			// The conversation is kept at the supplier between requests.
			Refuse:       []string{"thread"},
			Tools:        []string{"*"},
			ContextEdits: []string{"*"},
		},
		Responses: NativeGateRules{
			Refuse: []string{
				// The conversation is kept at the supplier.
				"previous_response_id", "conversation",
				// A stored prompt is an object at the supplier too.
				"prompt",
				// A background response is stored, and fetched later by a
				// request this gateway does not serve.
				"background_options", "background",
			},
			Tools: []string{"*"},
		},
		// A chat completion is kept at the supplier only when the request asks
		// for it, and the gateway takes that out of the request. Nothing else
		// of the protocol refers to state there.
		Chat: NativeGateRules{
			Tools: []string{"*"},
		},
	}
}

// StrictNativeGate is the gate of a gateway that charges for tokens and for
// nothing else: it keeps out everything the token totals do not cover. No
// installation starts with it. It is the record of what each feature costs
// beyond its tokens, as the two APIs documented them on 2026-12-25, for an
// operator who has to keep one of them out, and the lists the tests of the
// gate run against.
func StrictNativeGate() NativeGateConfig {
	return NativeGateConfig{
		Messages: NativeGateRules{
			Refuse: []string{
				// The code execution container, charged by the hour, and the
				// files and skills loaded into it.
				"container",
				// The supplier connects to MCP servers and runs their tools.
				"mcp_servers",
				// A summary on demand. The whole request is a model call that
				// the usage totals report as zero tokens, with the real count
				// in usage.iterations.
				"compaction",
				// A refused request is run again on another model. The totals
				// cover the attempt that answered, and the others are in
				// usage.iterations. A client that asks for this on every
				// request is refused every request: Claude Code 2.1.358 does
				// not, and the entry goes when a version does and the
				// iterations are charged.
				"fallbacks",
				// The conversation is kept at the supplier between requests.
				"thread",
				// Cache diagnostics keep a fingerprint of the request at the
				// supplier, at a cost the documentation does not state.
				"diagnostics",
				// Moves the charge to another organization.
				"billing_policy",
			},
			// Fast output is charged at twice the price, inference in a chosen
			// region at 1.1 times, and the priority tier at its own.
			Only: []string{"speed=standard", "inference_geo=global", "service_tier=auto", "service_tier=standard_only"},
			// The tools Anthropic defines that run at the client, and the tool
			// search, which runs at the supplier for the price of its tokens.
			// The others run at the supplier: web search for a fee per search,
			// code execution by the container hour, the advisor as a call to a
			// second model.
			Tools: []string{"bash", "text_editor", "computer", "computer_toolset", "browser_toolset", "memory", "wait",
				"tool_search_tool_regex", "tool_search_tool_bm25"},
			// These take content out before the model reads the conversation.
			// Compaction has the supplier call a model for a summary.
			ContextEdits: []string{"clear_tool_uses", "clear_thinking"},
		},
		Responses: NativeGateRules{
			Refuse: []string{
				// The conversation is kept at the supplier. Requests go out with
				// store off, so there is nothing of the account's to refer to.
				"previous_response_id", "conversation",
				// A stored prompt is an object at the supplier too.
				"prompt",
				// The supplier summarizes the conversation with a model call of
				// its own.
				"context_management",
				// A model call on the side that judges the request, at a cost
				// the documentation does not state.
				"moderation",
				// A background response is fetched later, by a request this
				// gateway does not serve, and its usage comes with that.
				"background_options", "background",
			},
			// The other tiers have prices of their own.
			Only: []string{"service_tier=auto", "service_tier=default"},
			// The types that run at the client, and namespace, which groups
			// them. The others are run by the supplier: web and file search,
			// the code interpreter, image generation, remote MCP servers.
			Tools: []string{"function", "custom", "namespace", "local_shell", "shell", "apply_patch", "tool_search",
				"computer_use_preview", "computer"},
		},
		// The chat protocol is spoken to more than one supplier, and each
		// names what it charges beside tokens in its own way. These are the
		// entries the OpenAI API has.
		Chat: NativeGateRules{
			// The supplier searches the web, for a fee per search.
			Refuse: []string{"web_search_options"},
			// The other tiers have prices of their own.
			Only: []string{"service_tier=auto", "service_tier=default"},
			// The types the client runs.
			Tools: []string{"function", "custom"},
		},
	}
}

func setNativeGateDefaults() {
	gate := DefaultNativeGate()
	viper.SetDefault("onebridge.native_gate.messages.refuse", gate.Messages.Refuse)
	viper.SetDefault("onebridge.native_gate.messages.only", []string{})
	viper.SetDefault("onebridge.native_gate.messages.tools", gate.Messages.Tools)
	viper.SetDefault("onebridge.native_gate.messages.refuse_tools", []string{})
	viper.SetDefault("onebridge.native_gate.messages.context_edits", gate.Messages.ContextEdits)
	viper.SetDefault("onebridge.native_gate.messages.refuse_context_edits", []string{})
	viper.SetDefault("onebridge.native_gate.responses.refuse", gate.Responses.Refuse)
	viper.SetDefault("onebridge.native_gate.responses.only", []string{})
	viper.SetDefault("onebridge.native_gate.responses.tools", gate.Responses.Tools)
	viper.SetDefault("onebridge.native_gate.responses.refuse_tools", []string{})
	viper.SetDefault("onebridge.native_gate.responses.context_edits", []string{})
	viper.SetDefault("onebridge.native_gate.responses.refuse_context_edits", []string{})
	viper.SetDefault("onebridge.native_gate.chat.refuse", []string{})
	viper.SetDefault("onebridge.native_gate.chat.only", []string{})
	viper.SetDefault("onebridge.native_gate.chat.tools", gate.Chat.Tools)
	viper.SetDefault("onebridge.native_gate.chat.refuse_tools", []string{})
	viper.SetDefault("onebridge.native_gate.chat.context_edits", []string{})
	viper.SetDefault("onebridge.native_gate.chat.refuse_context_edits", []string{})
}

var (
	nativeGatePath     = regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)*$`)
	nativeGateValue    = regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)*=[A-Za-z0-9_.-]+$`)
	nativeGateType     = regexp.MustCompile(`^(\*|[a-z0-9_]+)$`)
	nativeGateName     = regexp.MustCompile(`^[a-z0-9_]+$`)
	nativeGateSupplier = regexp.MustCompile(`^(shell|tool_search)@supplier$`)
)

// validate checks the form of every entry. An entry the gate could not read
// would refuse nothing, and the operator who wrote it would not know.
func (g NativeGateConfig) validate() error {
	for protocol, rules := range map[string]NativeGateRules{"messages": g.Messages, "responses": g.Responses, "chat": g.Chat} {
		for list, check := range map[string]struct {
			entries []string
			form    func(string) bool
		}{
			"refuse": {rules.Refuse, nativeGatePath.MatchString},
			"only":   {rules.Only, nativeGateValue.MatchString},
			"tools": {rules.Tools, func(entry string) bool {
				return nativeGateType.MatchString(entry) || (protocol == "responses" && nativeGateSupplier.MatchString(entry))
			}},
			// A list of what is refused names each type. To refuse every
			// type, the list of what is let through is left empty.
			"refuse_tools": {rules.RefuseTools, func(entry string) bool {
				return nativeGateName.MatchString(entry) || (protocol == "responses" && nativeGateSupplier.MatchString(entry))
			}},
			"context_edits": {rules.ContextEdits, func(entry string) bool {
				return protocol == "messages" && nativeGateType.MatchString(entry)
			}},
			"refuse_context_edits": {rules.RefuseContextEdits, func(entry string) bool {
				return protocol == "messages" && nativeGateName.MatchString(entry)
			}},
		} {
			for _, entry := range check.entries {
				if !check.form(entry) {
					return fmt.Errorf("onebridge.native_gate.%s.%s has an entry the gate cannot read: %q", protocol, list, entry)
				}
			}
		}
	}
	return nil
}
