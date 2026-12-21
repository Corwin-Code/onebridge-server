package clientbridge

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const deepSeekPro = "deepseek-v4-pro"

// WorkBuddyRequest validates the Chat body and builds the Responses projection
// used for route selection. Direct Chat routes send the original validated body.
func WorkBuddyRequest(raw []byte) ([]byte, bool, error) {
	obj, err := decodeObject(raw)
	if err != nil {
		return nil, false, err
	}
	fields := strings.Fields("model messages stream stream_options max_tokens max_completion_tokens tools tool_choice parallel_tool_calls temperature top_p reasoning_effort thinking response_format n cache_control prompt_cache_key prompt_cache_retention")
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
	if v, ok := obj["thinking"]; ok {
		// DeepSeek's Chat switch has no token budget. Keep it out of the
		// Responses projection and never interpret it as Messages thinking.
		var toggle map[string]string
		if chat.Model != deepSeekPro || json.Unmarshal(v, &toggle) != nil || len(toggle) != 1 ||
			(toggle["type"] != "enabled" && toggle["type"] != "disabled") {
			return nil, false, fault(422, "unsupported_budget_profile")
		}
	}
	if (chat.MaxTokens != nil && *chat.MaxTokens <= 0) || (chat.MaxCompletionTokens != nil && *chat.MaxCompletionTokens <= 0) ||
		(chat.MaxTokens != nil && chat.MaxCompletionTokens != nil && *chat.MaxTokens != *chat.MaxCompletionTokens) {
		return nil, false, fault(422, "invalid_output_cap")
	}
	for _, t := range chat.Tools {
		if t.Type != "function" || t.Function == nil {
			return nil, false, fault(422, "unsupported_budget_profile")
		}
	}
	native, err := apicompat.ChatCompletionsToResponsesWithMinOutputTokens(&chat, 0)
	if err != nil {
		return nil, false, fault(422, "invalid_request")
	}
	native.Stream = chat.Stream
	wire, err := json.Marshal(native)
	if err == nil {
		wire, err = copyWorkBuddyCache(raw, wire)
	}
	return wire, chat.StreamOptions != nil && chat.StreamOptions.IncludeUsage, err
}

// Preserve cache boundaries when translating Chat messages and flattened tools.
// An assistant message may produce a text item followed by several calls.
func copyWorkBuddyCache(raw, wire []byte) ([]byte, error) {
	var err error
	copyField := func(src gjson.Result, path string) {
		if err == nil && src.Exists() {
			wire, err = sjson.SetRawBytes(wire, path, []byte(src.Raw))
		}
	}
	for _, k := range []string{"prompt_cache_key", "prompt_cache_retention", "cache_control"} {
		copyField(gjson.GetBytes(raw, k), k)
	}
	for i, tool := range gjson.GetBytes(raw, "tools").Array() {
		control := tool.Get("cache_control")
		if !control.Exists() {
			control = tool.Get("function.cache_control")
		}
		copyField(control, "tools."+strconv.Itoa(i)+".cache_control")
	}
	items := gjson.GetBytes(wire, "input").Array()
	cursor := 0
	for _, msg := range gjson.GetBytes(raw, "messages").Array() {
		start := cursor
		if msg.Get("role").String() == "assistant" {
			if cursor < len(items) && items[cursor].Get("role").String() == "assistant" {
				cursor++
			}
			calls := len(msg.Get("tool_calls").Array())
			if calls == 0 && msg.Get("function_call.name").Exists() {
				calls++
			}
			cursor += calls
		} else {
			cursor++
		}
		if cursor <= start || cursor > len(items) {
			continue
		}
		copyField(msg.Get("cache_control"), "input."+strconv.Itoa(cursor-1)+".cache_control")
		parts := items[start].Get("content").Array()
		for i, part := range msg.Get("content").Array() {
			if i < len(parts) {
				copyField(part.Get("cache_control"), "input."+strconv.Itoa(start)+".content."+strconv.Itoa(i)+".cache_control")
			}
		}
	}
	return wire, err
}
