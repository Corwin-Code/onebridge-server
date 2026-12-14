package clientbridge

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"
)

type wireUsage struct {
	Input    *int64 `json:"input_tokens"`
	Output   *int64 `json:"output_tokens"`
	Read     *int64 `json:"cache_read_input_tokens"`
	Creation *int64 `json:"cache_creation_input_tokens"`
	Details  *struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	Writes *struct {
		Short *int64 `json:"ephemeral_5m_input_tokens"`
		Long  *int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}
type meterObject struct {
	Object     string     `json:"object"`
	Type       string     `json:"type"`
	ID         string     `json:"id"`
	Model      string     `json:"model"`
	Status     string     `json:"status"`
	Stop       string     `json:"stop_reason"`
	Usage      *wireUsage `json:"usage"`
	Incomplete *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}
type wireEvent struct {
	Type     string          `json:"type"`
	Message  *meterObject    `json:"message"`
	Response *meterObject    `json:"response"`
	Usage    *wireUsage      `json:"usage"`
	Delta    json.RawMessage `json:"delta"`
}
type Meter struct {
	request           NativeRequest
	start             time.Time
	ref               string
	usage             wireUsage
	terminal, stopped bool
	ttft              *int64
}

func NewMeter(r NativeRequest, start time.Time) *Meter { return &Meter{request: r, start: start} }
func (m *Meter) object(o *meterObject) bool {
	if o == nil || o.Model != m.request.Model || o.ID == "" || len(o.ID) > 256 || strings.ContainsAny(o.ID, "\r\n") {
		return false
	}
	if m.ref != "" && m.ref != o.ID {
		return false
	}
	if m.request.Rules.PilotBinding != "" && (!opaqueReference.MatchString(o.ID) || (o.Status == "incomplete" && (o.Incomplete == nil || o.Incomplete.Reason != "max_output_tokens"))) {
		return false
	}
	m.ref = o.ID
	if o.Usage != nil {
		m.usage = *o.Usage
	}
	return true
}
func (m *Meter) JSON(data []byte) error {
	var o meterObject
	if m.request.Rules.PilotBinding != "" {
		if _, err := decodeObject(data); err != nil {
			return err
		}
	}
	if json.Unmarshal(data, &o) != nil || !m.object(&o) {
		return errors.New("invalid native response")
	}
	m.terminal = (m.request.Protocol == "messages" && o.Type == "message" && o.Stop != "") || (m.request.Protocol == "responses" && o.Object == "response" && (o.Status == "completed" || o.Status == "incomplete"))
	return nil
}
func (m *Meter) Event(raw []byte) error {
	if string(raw) == "[DONE]" {
		return nil
	}
	if m.request.Rules.PilotBinding != "" {
		if m.terminal {
			return errors.New("unexpected event after terminal")
		}
		if _, err := decodeObject(raw); err != nil {
			return err
		}
	}
	var e wireEvent
	if json.Unmarshal(raw, &e) != nil || e.Type == "" {
		return errors.New("invalid native event")
	}
	var visible string
	switch e.Type {
	case "error", "response.failed":
		return errors.New("upstream stream error")
	case "message_start":
		if m.request.Protocol != "messages" || !m.object(e.Message) {
			return errors.New("invalid message start")
		}
		m.usage.Output = nil
	case "content_block_delta":
		var d struct{ Type, Text string }
		if json.Unmarshal(e.Delta, &d) == nil && d.Type == "text_delta" {
			visible = d.Text
		}
	case "message_delta":
		var d struct {
			Stop string `json:"stop_reason"`
		}
		if json.Unmarshal(e.Delta, &d) == nil && d.Stop != "" {
			m.stopped = true
		}
		if e.Usage != nil && e.Usage.Output != nil {
			m.usage.Output = e.Usage.Output
		}
	case "message_stop":
		m.terminal = m.request.Protocol == "messages" && m.ref != "" && m.stopped
	case "response.created":
		if m.request.Protocol != "responses" || !m.object(e.Response) {
			return errors.New("invalid response start")
		}
	case "response.output_text.delta":
		_ = json.Unmarshal(e.Delta, &visible)
	case "response.completed", "response.incomplete":
		if m.request.Protocol != "responses" || e.Response == nil || e.Response.Object != "response" || e.Response.Usage == nil || !m.object(e.Response) || "response."+e.Response.Status != e.Type {
			return errors.New("invalid response terminal")
		}
		m.terminal = true
	}
	if m.ttft == nil && strings.TrimSpace(visible) != "" {
		ms := time.Since(m.start).Milliseconds()
		m.ttft = &ms
	}
	return nil
}

func (m *Meter) Receipt() (*Receipt, error) {
	missing := errors.New("missing billing evidence")
	u := m.usage
	if !m.terminal || u.Input == nil || u.Output == nil || *u.Input < 0 || *u.Output < 0 {
		return nil, missing
	}
	observed := Metering{Output: u.Output, TTFT: m.ttft}
	n := Tokens{Uncached: *u.Input, Output: *u.Output, Writes: map[string]int64{}}
	zero := int64(0)
	if m.request.Protocol == "responses" {
		if u.Details != nil {
			observed.CacheRead = u.Details.Cached
		}
		if observed.CacheRead == nil && m.request.Rules.NoCache {
			observed.CacheRead = &zero
		}
		if observed.CacheRead == nil || *observed.CacheRead < 0 || *observed.CacheRead > *u.Input {
			return nil, missing
		}
		n.Read = *observed.CacheRead
		n.Uncached -= n.Read
		observed.Input = u.Input
	} else {
		observed.CacheRead = u.Read
		observed.CacheCreation = u.Creation
		if m.request.Rules.NoCache {
			if observed.CacheRead == nil {
				observed.CacheRead = &zero
			}
			if observed.CacheCreation == nil {
				observed.CacheCreation = &zero
			}
		}
		if observed.CacheRead == nil || observed.CacheCreation == nil || *observed.CacheRead < 0 || *observed.CacheCreation < 0 {
			return nil, missing
		}
		n.Read = *observed.CacheRead
		creation := *observed.CacheCreation
		if creation > 0 {
			if u.Writes == nil {
				return nil, missing
			}
			short, long := int64(0), int64(0)
			if u.Writes.Short != nil {
				short = *u.Writes.Short
			}
			if u.Writes.Long != nil {
				long = *u.Writes.Long
			}
			if short < 0 || long < 0 || short > creation || long != creation-short {
				return nil, missing
			}
			n.Writes["5m"] = short
			n.Writes["1h"] = long
		}
		if n.Uncached > math.MaxInt64-n.Read || n.Uncached+n.Read > math.MaxInt64-creation {
			return nil, missing
		}
		total := n.Uncached + n.Read + creation
		observed.Input = &total
	}
	amount, saved, e := m.request.Tariff.Actual(n)
	if e != nil {
		return nil, e
	}
	observed.Savings = &saved
	return &Receipt{Reference: m.ref, RetailUnits: amount, Metering: observed}, nil
}
