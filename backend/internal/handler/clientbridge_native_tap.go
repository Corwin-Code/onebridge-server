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
const nativeReadLimit = 8 << 20

// nativeTap reads the response to a request of the native path while it is
// written to the client. The wallet is charged from the token totals of the
// usage. The tap keeps the usage as the response states it, with whatever it
// says beside those totals, and counts the parts of the response by type and
// the tools the supplier ran by name. It changes nothing in what the client
// gets.
type nativeTap struct {
	gin.ResponseWriter
	protocol string
	// limit takes the place of nativeReadLimit when it is set.
	limit   int
	started bool
	stream  bool
	// line is the event being read, and body a response that is not a stream.
	line, body []byte
	skip       bool
	report     nativeReport
}

type nativeReport struct {
	Stream bool `json:"stream"`
	// Usage is the last usage the response gave, and UsageAtStart the one a
	// messages stream opens with.
	Usage        json.RawMessage `json:"usage,omitempty"`
	UsageAtStart json.RawMessage `json:"usage_at_start,omitempty"`
	// Parts counts content blocks or output items by their type.
	Parts map[string]int `json:"parts,omitempty"`
	// Tools counts, by name, the tools a messages response says the supplier
	// ran. The tools of an MCP server are counted together as mcp.
	Tools       map[string]int `json:"tools,omitempty"`
	ServiceTier string         `json:"service_tier,omitempty"`
	Error       string         `json:"error,omitempty"`
	// Cut says that some of the response was too long to read.
	Cut bool `json:"cut,omitempty"`
}

func (t *nativeTap) Write(p []byte) (int, error) {
	t.read(p)
	return t.ResponseWriter.Write(p)
}

func (t *nativeTap) WriteString(s string) (int, error) {
	t.read([]byte(s))
	return t.ResponseWriter.WriteString(s)
}

func (t *nativeTap) read(p []byte) {
	// The tap reads every response of the path. A fault in the reading must
	// not cost the client its answer: the tap gives up and says so.
	defer func() {
		if recover() != nil {
			t.line, t.body, t.skip, t.report.Cut = nil, nil, true, true
		}
	}()
	limit := nativeReadLimit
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

func (t *nativeTap) count(kind string) {
	if kind == "" {
		return
	}
	if t.report.Parts == nil {
		t.report.Parts = map[string]int{}
	}
	t.report.Parts[kind]++
}

// block counts a content block of a messages response, and the tool it names
// when the supplier is the one that runs it.
func (t *nativeTap) block(block gjson.Result) {
	kind := block.Get("type").String()
	t.count(kind)
	name := ""
	switch kind {
	case "server_tool_use":
		name = block.Get("name").String()
	case "mcp_tool_use":
		name = "mcp"
	}
	if name == "" {
		return
	}
	if t.report.Tools == nil {
		t.report.Tools = map[string]int{}
	}
	t.report.Tools[name]++
}

// nativeUsage copies a usage object out of the buffer it was read from.
func nativeUsage(value gjson.Result) json.RawMessage {
	if !value.IsObject() {
		return nil
	}
	return json.RawMessage(strings.Clone(value.Raw))
}

func (t *nativeTap) failed(message gjson.Result) {
	if text := message.String(); text != "" {
		t.report.Error = strings.ToValidUTF8(text[:min(len(text), 300)], "")
	}
}

// event reads one event of a stream. Most events of a stream carry a piece of
// the answer and nothing the tap keeps, so an event is parsed only when its
// type is one of those that do.
func (t *nativeTap) event(data []byte) {
	if t.protocol == "chat" {
		t.chunk(data)
		return
	}
	kind := gjson.GetBytes(data, "type").String()
	if t.protocol == "messages" {
		switch kind {
		case "message_start", "content_block_start", "message_delta", "error":
		default:
			return
		}
	} else {
		switch kind {
		case "response.output_item.done", "response.completed", "response.incomplete", "response.failed", "error":
		default:
			return
		}
	}
	if !gjson.ValidBytes(data) {
		return
	}
	event := gjson.ParseBytes(data)
	switch kind {
	case "message_start":
		t.report.UsageAtStart = nativeUsage(event.Get("message.usage"))
	case "content_block_start":
		t.block(event.Get("content_block"))
	case "message_delta":
		t.report.Usage = nativeUsage(event.Get("usage"))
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
		t.report.Usage = nativeUsage(event.Get("response.usage"))
		t.report.ServiceTier = event.Get("response.service_tier").String()
		t.failed(event.Get("response.error.message"))
	case "error":
		if t.protocol == "messages" {
			t.failed(event.Get("error.message"))
		} else {
			t.failed(event.Get("message"))
		}
	}
}

// chunk reads one chunk of a chat stream. A chunk has no type: the one that
// closes the stream carries the usage, and one that reports a failure carries
// an error.
func (t *nativeTap) chunk(data []byte) {
	if !bytes.Contains(data, []byte(`"usage"`)) && !bytes.Contains(data, []byte(`"error"`)) {
		return
	}
	if !gjson.ValidBytes(data) {
		return
	}
	chunk := gjson.ParseBytes(data)
	if usage := nativeUsage(chunk.Get("usage")); usage != nil {
		t.report.Usage = usage
		t.report.ServiceTier = chunk.Get("service_tier").String()
	}
	t.failed(chunk.Get("error.message"))
}

// result is what the response said, once all of it is written.
func (t *nativeTap) result() nativeReport {
	if !t.stream {
		t.whole()
	}
	return t.report
}

// whole reads a response that is not a stream.
func (t *nativeTap) whole() {
	t.report.Parts, t.report.Tools = nil, nil
	if !gjson.ValidBytes(t.body) {
		return
	}
	body := gjson.ParseBytes(t.body)
	t.report.Usage = nativeUsage(body.Get("usage"))
	t.report.ServiceTier = body.Get("service_tier").String()
	t.failed(body.Get("error.message"))
	if t.protocol == "messages" {
		for _, block := range body.Get("content").Array() {
			t.block(block)
		}
		return
	}
	for _, item := range body.Get("output").Array() {
		t.count(item.Get("type").String())
	}
}

// The tools of the messages protocol that the supplier runs for the price of
// their tokens, and the advisor, whose own tokens are counted as a model call
// on the side.
var nativeFreeTools = map[string]bool{"tool_search_tool_regex": true, "tool_search_tool_bm25": true, "advisor": true}

// The content blocks of the messages protocol that are not a tool the supplier
// ran: the answer itself, the calls of tools the client runs, the results that
// come with a tool counted by its name, and the marks a summary or a change of
// model leaves.
var nativePlainBlocks = map[string]bool{
	"text": true, "thinking": true, "redacted_thinking": true, "tool_use": true,
	"server_tool_use": true, "mcp_tool_use": true, "mcp_tool_result": true, "mcp_tool_listing": true,
	"web_search_tool_result": true, "web_fetch_tool_result": true, "tool_search_tool_result": true,
	"code_execution_tool_result": true, "bash_code_execution_tool_result": true, "text_editor_code_execution_tool_result": true,
	"advisor_tool_result": true, "container_upload": true, "compaction": true, "fallback": true,
}

// The output items of the responses protocol that are not a tool the supplier
// ran: the answer, the calls of tools the client runs, and listings.
var nativePlainItems = map[string]bool{
	"message": true, "reasoning": true, "function_call": true, "custom_tool_call": true,
	"local_shell_call": true, "shell_call": true, "apply_patch_call": true, "computer_call": true,
	"tool_search_call": true, "tool_search_output": true, "mcp_list_tools": true, "mcp_approval_request": true,
	"compaction": true, "compaction_summary": true, "compaction_trigger": true,
}

// extras reads from a report what the response used beyond the tokens the
// wallet is charged for. A part or a tool the tap does not know is counted as
// run by the supplier: a row too many costs nothing, and a cost that no row
// shows cannot be found.
func (r nativeReport) extras(protocol string) (x clientbridge.NativeExtras) {
	// A chat completion states its tokens and nothing of what the supplier
	// ran to answer, so there is nothing to count from it. A search it asked
	// for shows in the bill of the supplier alone.
	if protocol == "chat" {
		return x
	}
	if protocol == "responses" {
		for kind, n := range r.Parts {
			switch {
			case kind == "web_search_call":
				x.Searches += int64(n)
			// A shell call the supplier ran comes with its output; one the
			// client is to run comes alone.
			case kind == "code_interpreter_call" || kind == "shell_call_output" || kind == "local_shell_call_output":
				x.CodeRuns += int64(n)
			case !nativePlainItems[kind]:
				x.OtherTools += int64(n)
			}
		}
		return x
	}
	// A stream gives the region with the usage it opens with, and the counts
	// with the usage it ends with.
	last, first := gjson.ParseBytes(r.Usage), gjson.ParseBytes(r.UsageAtStart)
	either := func(path string) gjson.Result {
		if v := last.Get(path); v.Exists() && v.Type != gjson.Null {
			return v
		}
		return first.Get(path)
	}
	// The count the usage states is the one the supplier charges for: a search
	// that failed is in the content and not in the count. A tool the usage has
	// no count for is counted from the content.
	tools := map[string]int64{}
	for name, n := range r.Tools {
		tools[name] = int64(n)
	}
	either("server_tool_use").ForEach(func(key, value gjson.Result) bool {
		if name, ok := strings.CutSuffix(key.String(), "_requests"); ok && value.Type == gjson.Number {
			if name == "code_execution" {
				delete(tools, "bash_code_execution")
				delete(tools, "text_editor_code_execution")
			}
			tools[name] = max(value.Int(), 0)
		}
		return true
	})
	for name, n := range tools {
		switch {
		case name == "web_search":
			x.Searches += n
		case name == "code_execution" || name == "bash_code_execution" || name == "text_editor_code_execution":
			x.CodeRuns += n
		case !nativeFreeTools[name]:
			x.OtherTools += n
		}
	}
	for kind, n := range r.Parts {
		if !nativePlainBlocks[kind] {
			x.OtherTools += int64(n)
		}
	}
	// The totals the wallet is charged from are those of the call that
	// answered. The other entries are model calls on the side: a summary of
	// the conversation, an advisor, an attempt that another model answered in
	// place of.
	iterations := either("iterations").Array()
	answered := "message"
	for _, entry := range iterations {
		if entry.Get("type").String() == "fallback_message" {
			answered = "fallback_message"
		}
	}
	for _, entry := range iterations {
		if entry.Get("type").String() == answered {
			continue
		}
		x.SideInput += max(entry.Get("input_tokens").Int(), 0) + max(entry.Get("cache_read_input_tokens").Int(), 0) + max(entry.Get("cache_creation_input_tokens").Int(), 0)
		x.SideOutput += max(entry.Get("output_tokens").Int(), 0)
	}
	if region := either("inference_geo").String(); region != "global" {
		x.Region = region
	}
	return x
}

// finish keeps what the tap read: a row for a response that used more than
// its tokens, and a row for every request of an ungated account. It runs after
// the response, when the client may be gone, and a failure here loses a row
// and nothing of the request.
func (t *nativeTap) finish(ctx context.Context, store *clientbridge.Store, extras clientbridge.NativeExtras, ungated *clientbridge.UngatedRequest) {
	report := t.result()
	reported, err := json.Marshal(report)
	if err != nil {
		slog.Error("OneBridge native usage report not recorded", "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if ungated != nil {
		ungated.Status, ungated.Reported = t.Status(), reported
		if err := store.RecordUngated(ctx, *ungated); err != nil {
			slog.Error("OneBridge ungated request not recorded", "error", err)
		}
	}
	used := report.extras(extras.Protocol)
	if !used.Any() {
		return
	}
	used.User, used.RequestID, used.Protocol, used.Model, used.Reported = extras.User, extras.RequestID, extras.Protocol, extras.Model, reported
	if err := store.RecordExtras(ctx, used); err != nil {
		slog.Error("OneBridge native extras not recorded", "error", err, "user_id", used.User, "model", used.Model)
	}
}
