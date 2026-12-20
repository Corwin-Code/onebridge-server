package clientbridge

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type wireUsage struct {
	Input      *int64 `json:"input_tokens"`
	Output     *int64 `json:"output_tokens"`
	Read       *int64 `json:"cache_read_input_tokens"`
	Creation   *int64 `json:"cache_creation_input_tokens"`
	CacheWrite *int64 `json:"cache_write_tokens"`
	WriteInput *int64 `json:"cache_write_input_tokens"`
	Created    *int64 `json:"cache_creation_tokens"`
	Details    *struct {
		Cached  *int64 `json:"cached_tokens"`
		Written *int64 `json:"cache_write_tokens"`
		Created *int64 `json:"cache_creation_tokens"`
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
	queued            bool
	ttft              *int64
}

func NewMeter(r NativeRequest, start time.Time) *Meter { return &Meter{request: r, start: start} }

// Validate the actual model first. Rewrite only protocol metadata, never
// text, tool arguments, or other user-generated strings in the payload.
func (m *Meter) PublicPayload(raw []byte) ([]byte, error) {
	if m.request.Rules.ChatCompletions && m.request.Stream && !m.request.IncludeUsage && gjson.GetBytes(raw, "usage").IsObject() {
		if len(gjson.GetBytes(raw, "choices").Array()) == 0 {
			return nil, nil
		}
		var err error
		raw, err = sjson.DeleteBytes(raw, "usage")
		if err != nil {
			return nil, err
		}
	}
	if m.request.PublicModel == "" || m.request.PublicModel == m.request.Model {
		return raw, nil
	}
	for _, path := range []string{"model", "message.model", "response.model"} {
		if gjson.GetBytes(raw, path).String() != m.request.Model {
			continue
		}
		var err error
		raw, err = sjson.SetBytes(raw, path, m.request.PublicModel)
		if err != nil {
			return nil, err
		}
	}
	return raw, nil
}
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
	if m.request.Rules.ChatCompletions {
		return m.chatResponse(data, false)
	}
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
	if m.request.Rules.ChatCompletions {
		return m.chatResponse(raw, true)
	}
	if string(raw) == "[DONE]" {
		return nil
	}
	var fields map[string]json.RawMessage
	if m.request.Rules.PilotBinding != "" {
		if m.terminal {
			return errors.New("unexpected event after terminal")
		}
		var err error
		if fields, err = decodeObject(raw); err != nil {
			return err
		}
	}
	var e wireEvent
	if json.Unmarshal(raw, &e) != nil || e.Type == "" {
		return errors.New("invalid native event")
	}
	if fields != nil && !m.pilotSequence(e, fields) {
		return errors.New("invalid response sequence")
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
	if m.request.Rules.CatalogVersion > 0 {
		read, write, err := u.cacheUsage()
		if err != nil {
			return nil, err
		}
		observed.CacheRead, observed.CacheCreation = &read, &write
		n.Read = read
		if write > 0 {
			n.Writes["5m"] = write
		} // Same published write price for both TTLs.
		if m.request.Protocol == "responses" {
			if read > n.Uncached || write > n.Uncached-read {
				return nil, missing
			}
			n.Uncached -= read + write
			observed.Input = u.Input
		} else {
			if n.Uncached > math.MaxInt64-read || n.Uncached+read > math.MaxInt64-write {
				return nil, missing
			}
			total := n.Uncached + read + write
			observed.Input = &total
		}
	} else if m.request.Protocol == "responses" {
		// The private Responses contract has no independent cache-write
		// tariff. Never silently count an explicit write as a zero.
		nonzero := func(n *int64) bool { return n != nil && *n != 0 }
		if nonzero(u.Creation) || nonzero(u.CacheWrite) || nonzero(u.WriteInput) || nonzero(u.Created) ||
			(u.Writes != nil && (nonzero(u.Writes.Short) || nonzero(u.Writes.Long))) {
			return nil, missing
		}
		if u.Details != nil {
			if nonzero(u.Details.Written) || nonzero(u.Details.Created) {
				return nil, missing
			}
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
	return &Receipt{Reference: m.ref, RetailUnits: amount, Metering: observed, writes: n.Writes}, nil
}

// A queue prelude is metadata, never a second generation. No prior usage,
// output or tool arguments may be erased by a repeated response.created.
func (m *Meter) pilotSequence(e wireEvent, fields map[string]json.RawMessage) bool {
	if id, ok := fields["response_id"]; ok {
		want := m.ref
		if want == "" && e.Response != nil {
			want = e.Response.ID
		}
		var got string
		if json.Unmarshal(id, &got) != nil || got == "" || got != want {
			return false
		}
	}
	if e.Type == "response.created" {
		if e.Response == nil {
			return false
		}
		if m.ref != "" {
			if !m.queued || e.Response.Status != "in_progress" || !queueMetadata(fields) {
				return false
			}
			m.queued = false
			return true // object() also verifies the model and the original ID.
		}
		m.queued = e.Response.Status == "queued"
		return !m.queued || queueMetadata(fields)
	}
	if m.ref == "" {
		return false
	}
	if m.queued && (e.Type == "response.queued" || e.Type == "response.audio.done") {
		r := e.Response
		return (r == nil || (r.ID == m.ref && r.Model == m.request.Model && r.Status == "queued")) && queueMetadata(fields)
	}
	m.queued = false
	return true
}

func queueMetadata(event map[string]json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if raw := event["response"]; raw != nil && json.Unmarshal(raw, &obj) != nil {
		return false
	}
	for i, o := range []map[string]json.RawMessage{event, obj} {
		for _, key := range []string{"usage", "error", "item", "delta", "content", "audio", "arguments"} {
			if v := o[key]; v != nil && string(v) != "null" {
				return false
			}
		}
		if v := o["output"]; v != nil && string(v) != "null" {
			var parts []json.RawMessage
			if json.Unmarshal(v, &parts) != nil || len(parts) > 0 {
				return false
			}
		}
		// response.text can hold format options, never generated text here.
		if v := o["text"]; len(v) > 0 && string(v) != "null" && (i == 0 || v[0] != '{') {
			return false
		}
	}
	return true
}

// Accept optional cache counters. Several providers echo the same quantity
// under multiple names. Conflicting aliases cannot produce a reliable debit.
func (u wireUsage) cacheUsage() (int64, int64, error) {
	var read, write *int64
	valid := func(dst **int64, x *int64) bool {
		if x == nil {
			return true
		}
		if *x < 0 || (*dst != nil && **dst != *x) {
			return false
		}
		*dst = x
		return true
	}
	invalid := errors.New("invalid cache usage")
	if !valid(&read, u.Read) || !valid(&write, u.Creation) || !valid(&write, u.CacheWrite) || !valid(&write, u.WriteInput) || !valid(&write, u.Created) {
		return 0, 0, invalid
	}
	if d := u.Details; d != nil && (!valid(&read, d.Cached) || !valid(&write, d.Written) || !valid(&write, d.Created)) {
		return 0, 0, invalid
	}
	value := func(x *int64) int64 {
		if x == nil {
			return 0
		}
		return *x
	}
	if d := u.Writes; d != nil && (d.Short != nil || d.Long != nil) {
		a, b := value(d.Short), value(d.Long)
		if a < 0 || b < 0 || a > math.MaxInt64-b {
			return 0, 0, invalid
		}
		total := a + b
		if !valid(&write, &total) {
			return 0, 0, invalid
		}
	}
	return value(read), value(write), nil
}
