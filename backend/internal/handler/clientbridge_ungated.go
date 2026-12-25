package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// The most of one event, or of a response that is not a stream, that the tap
// holds to read. What is longer goes to the client unread.
const ungatedReadLimit = 8 << 20

// ungatedTap reads the response to a request of an ungated account while it is
// written to the client. The wallet is charged from the token totals of the
// usage. The tap keeps the usage as the response states it, with whatever it
// says beside those totals, and counts the parts of the response by type, which
// shows the tools the supplier ran. It changes nothing in what the client gets.
type ungatedTap struct {
	gin.ResponseWriter
	protocol string
	// limit takes the place of ungatedReadLimit when it is set.
	limit   int
	started bool
	stream  bool
	// line is the event being read, and body a response that is not a stream.
	line, body []byte
	skip       bool
	report     ungatedReport
}

type ungatedReport struct {
	Stream bool `json:"stream"`
	// Usage is the last usage the response gave, and UsageAtStart the one a
	// messages stream opens with.
	Usage        json.RawMessage `json:"usage,omitempty"`
	UsageAtStart json.RawMessage `json:"usage_at_start,omitempty"`
	// Parts counts content blocks or output items by their type.
	Parts       map[string]int `json:"parts,omitempty"`
	ServiceTier string         `json:"service_tier,omitempty"`
	Error       string         `json:"error,omitempty"`
	// Cut says that some of the response was too long to read.
	Cut bool `json:"cut,omitempty"`
}

func (t *ungatedTap) Write(p []byte) (int, error) {
	t.read(p)
	return t.ResponseWriter.Write(p)
}

func (t *ungatedTap) WriteString(s string) (int, error) {
	t.read([]byte(s))
	return t.ResponseWriter.WriteString(s)
}

func (t *ungatedTap) read(p []byte) {
	limit := ungatedReadLimit
	if t.limit > 0 {
		limit = t.limit
	}
	if !t.started {
		t.started = true
		t.stream = strings.HasPrefix(t.Header().Get("Content-Type"), "text/event-stream")
		t.report.Stream = t.stream
	}
	if !t.stream {
		if len(t.body)+len(p) > limit {
			t.body, t.skip, t.report.Cut = nil, true, true
		}
		if !t.skip {
			t.body = append(t.body, p...)
		}
		return
	}
	for len(p) > 0 {
		rest, end := p, bytes.IndexByte(p, '\n')
		if end >= 0 {
			rest = p[:end]
		}
		if len(t.line)+len(rest) > limit {
			t.line, t.skip, t.report.Cut = t.line[:0], true, true
		}
		if !t.skip {
			t.line = append(t.line, rest...)
		}
		if end < 0 {
			return
		}
		if data, ok := bytes.CutPrefix(t.line, []byte("data:")); ok && !t.skip {
			t.event(data)
		}
		t.line, t.skip = t.line[:0], false
		p = p[end+1:]
	}
}

func (t *ungatedTap) count(kind string) {
	if kind == "" {
		return
	}
	if t.report.Parts == nil {
		t.report.Parts = map[string]int{}
	}
	t.report.Parts[kind]++
}

// ungatedUsage copies a usage object out of the buffer it was read from.
func ungatedUsage(value gjson.Result) json.RawMessage {
	if !value.IsObject() {
		return nil
	}
	return json.RawMessage(strings.Clone(value.Raw))
}

func (t *ungatedTap) failed(message gjson.Result) {
	if text := message.String(); text != "" {
		t.report.Error = strings.ToValidUTF8(text[:min(len(text), 300)], "")
	}
}

// event reads one event of a stream.
func (t *ungatedTap) event(data []byte) {
	if !gjson.ValidBytes(data) {
		return
	}
	event := gjson.ParseBytes(data)
	kind := event.Get("type").String()
	if t.protocol == "messages" {
		switch kind {
		case "message_start":
			t.report.UsageAtStart = ungatedUsage(event.Get("message.usage"))
		case "content_block_start":
			t.count(event.Get("content_block.type").String())
		case "message_delta":
			t.report.Usage = ungatedUsage(event.Get("usage"))
		case "error":
			t.failed(event.Get("error.message"))
		}
		return
	}
	switch kind {
	case "response.output_item.done":
		t.count(event.Get("item.type").String())
	case "response.completed", "response.incomplete", "response.failed":
		// A stream names its output items one by one. One that did not is
		// counted from the list the last event carries.
		if t.report.Parts == nil {
			for _, item := range event.Get("response.output").Array() {
				t.count(item.Get("type").String())
			}
		}
		t.report.Usage = ungatedUsage(event.Get("response.usage"))
		t.report.ServiceTier = event.Get("response.service_tier").String()
		t.failed(event.Get("response.error.message"))
	case "error":
		t.failed(event.Get("message"))
	}
}

// result is what the response said, once all of it is written.
func (t *ungatedTap) result() ungatedReport {
	if !t.stream {
		t.whole()
	}
	return t.report
}

// whole reads a response that is not a stream.
func (t *ungatedTap) whole() {
	t.report.Parts = nil
	if !gjson.ValidBytes(t.body) {
		return
	}
	body := gjson.ParseBytes(t.body)
	t.report.Usage = ungatedUsage(body.Get("usage"))
	t.report.ServiceTier = body.Get("service_tier").String()
	t.failed(body.Get("error.message"))
	parts := "output"
	if t.protocol == "messages" {
		parts = "content"
	}
	for _, part := range body.Get(parts).Array() {
		t.count(part.Get("type").String())
	}
}

// finish keeps what the tap read. It runs after the response, when the client
// may be gone, and a failure here loses a row and nothing of the request.
func (t *ungatedTap) finish(ctx context.Context, store *clientbridge.Store, request clientbridge.UngatedRequest) {
	request.Status = t.Status()
	reported, err := json.Marshal(t.result())
	if err == nil {
		request.Reported = reported
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		err = store.RecordUngated(ctx, request)
	}
	if err != nil {
		slog.Error("OneBridge ungated request not recorded", "error", err)
	}
}
