package clientbridge

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
)

// Convert before reservation: pricing, hashing and dispatch all see the exact
// Responses body sent upstream. The caller's explicit output ceiling is preserved.
func WorkBuddyRequest(raw []byte) ([]byte, bool, error) {
	obj, err := decodeObject(raw)
	if err != nil {
		return nil, false, err
	}
	fields := strings.Fields("model messages stream stream_options max_tokens max_completion_tokens tools tool_choice parallel_tool_calls temperature top_p reasoning_effort response_format n")
	for k := range obj {
		if !slices.Contains(fields, k) {
			return nil, false, fault(422, "unsupported_budget_profile")
		}
	}
	if n := obj["n"]; n != nil && string(n) != "1" {
		return nil, false, fault(422, "unsupported_budget_profile")
	}
	var chat apicompat.ChatCompletionsRequest
	if json.Unmarshal(raw, &chat) != nil || len(chat.Messages) == 0 || chat.Model == "" {
		return nil, false, fault(422, "invalid_request")
	}
	if (chat.MaxTokens != nil && *chat.MaxTokens <= 0) || (chat.MaxCompletionTokens != nil && *chat.MaxCompletionTokens <= 0) ||
		(chat.MaxTokens != nil && chat.MaxCompletionTokens != nil && *chat.MaxTokens != *chat.MaxCompletionTokens) {
		return nil, false, fault(422, "invalid_output_cap")
	}
	for _, t := range chat.Tools {
		if t.Type != "function" {
			return nil, false, fault(422, "unsupported_budget_profile")
		}
	}
	native, err := apicompat.ChatCompletionsToResponsesWithMinOutputTokens(&chat, 0)
	if err != nil {
		return nil, false, fault(422, "invalid_request")
	}
	native.Stream = chat.Stream
	wire, err := json.Marshal(native)
	return wire, chat.StreamOptions != nil && chat.StreamOptions.IncludeUsage, err
}
