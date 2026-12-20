package clientbridge

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tidwall/sjson"
)

// WorkBuddyRequest already validated the fields, parallelism and both cap
// aliases. Inspect the actual messages too: the adapter may have omitted data.
func directChatBody(raw []byte, stream bool) ([]byte, int64, error) {
	var values map[string]any
	var opaque int64
	if json.Unmarshal(raw, &values) != nil || inspectValue(values, &opaque) != nil {
		return nil, 0, fault(422, "unsupported_budget_profile")
	}
	// Write just one limit after Choose, and require terminal usage even
	// when the caller did not ask to see the accounting chunk.
	body, err := sjson.DeleteBytes(raw, "max_completion_tokens")
	if err == nil && stream {
		body, err = sjson.SetBytes(body, "stream_options.include_usage", true)
	}
	return body, opaque, err
}

type chatUsage struct {
	Prompt     *int64 `json:"prompt_tokens"`
	Completion *int64 `json:"completion_tokens"`
	Total      *int64 `json:"total_tokens"`
	Hit        *int64 `json:"prompt_cache_hit_tokens"`
	Miss       *int64 `json:"prompt_cache_miss_tokens"`
	Read       *int64 `json:"cache_read_input_tokens"`
	Details    *struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

var errChatEvidence = errors.New("invalid chat completion evidence")

// Cache hits are included in prompt_tokens. Reject conflicting counters
// rather than charging all input at the uncached rate.
func (u chatUsage) metering() (wireUsage, error) {
	if u.Prompt == nil || u.Completion == nil || *u.Prompt < 0 || *u.Completion < 0 ||
		(u.Total != nil && (*u.Total < *u.Prompt || *u.Total-*u.Prompt != *u.Completion)) {
		return wireUsage{}, errChatEvidence
	}
	out := wireUsage{Input: u.Prompt, Output: u.Completion, Read: u.Read}
	hits := []*int64{u.Hit}
	if u.Details != nil {
		hits = append(hits, u.Details.Cached)
	}
	if u.Miss != nil {
		if *u.Miss < 0 || *u.Miss > *u.Prompt {
			return wireUsage{}, errChatEvidence
		}
		hit := *u.Prompt - *u.Miss
		hits = append(hits, &hit)
	}
	for _, n := range hits {
		if n == nil {
			continue
		}
		if out.Read != nil && *out.Read != *n {
			return wireUsage{}, errChatEvidence
		}
		out.Read = n
	}
	if out.Read != nil && (*out.Read < 0 || *out.Read > *u.Prompt) {
		return wireUsage{}, errChatEvidence
	}
	return out, nil
}

func (m *Meter) chatResponse(raw []byte, stream bool) error {
	if m.terminal {
		return errChatEvidence
	}
	if stream && string(raw) == "[DONE]" {
		if !m.stopped || m.usage.Input == nil {
			return errChatEvidence
		}
		m.terminal = true
		return nil
	}
	var c struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Object  string          `json:"object"`
		Error   json.RawMessage `json:"error"`
		Usage   *chatUsage      `json:"usage"`
		Choices []struct {
			Index   int    `json:"index"`
			Finish  string `json:"finish_reason"`
			Message *struct {
				Role string `json:"role"`
			} `json:"message"`
			Delta struct {
				Text string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	kind := "chat.completion"
	if stream {
		kind += ".chunk"
	}
	if _, err := decodeObject(raw); err != nil {
		return errChatEvidence
	}
	if json.Unmarshal(raw, &c) != nil || c.Object != kind || len(c.Error) > 0 || m.usage.Input != nil ||
		!m.object(&meterObject{ID: c.ID, Model: c.Model}) {
		return errChatEvidence
	}
	switch len(c.Choices) {
	case 0:
		if !stream || !m.stopped || c.Usage == nil {
			return errChatEvidence
		}
	case 1:
		choice := c.Choices[0]
		if m.stopped || choice.Index != 0 || (!stream && (choice.Message == nil || choice.Message.Role != "assistant")) {
			return errChatEvidence
		}
		if m.ttft == nil && strings.TrimSpace(choice.Delta.Text) != "" {
			ms := time.Since(m.start).Milliseconds()
			m.ttft = &ms
		}
		switch choice.Finish {
		case "stop", "length", "tool_calls", "function_call", "content_filter":
			m.stopped = true
		case "":
			if !stream {
				return errChatEvidence
			}
		default:
			return errChatEvidence
		}
	default:
		return errChatEvidence
	}
	if c.Usage != nil {
		if !m.stopped {
			return errChatEvidence
		}
		u, err := c.Usage.metering()
		if err != nil {
			return err
		}
		m.usage = u
	}
	if !stream {
		if c.Usage == nil {
			return errChatEvidence
		}
		m.terminal = true
	}
	return nil
}
