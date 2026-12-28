package handler

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// tapped writes a response through a tap a few bytes at a time, as a stream
// arrives, and returns the tap with what the client got.
func tapped(t *testing.T, protocol, contentType, response string, limit int) (*nativeTap, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer.Header().Set("Content-Type", contentType)
	tap := &nativeTap{ResponseWriter: c.Writer, protocol: protocol, limit: limit}
	for at := 0; at < len(response); at += 7 {
		piece := response[at:min(at+7, len(response))]
		// The gateway writes bytes in some places and strings in others.
		if at%2 == 0 {
			_, err := tap.Write([]byte(piece))
			require.NoError(t, err)
			continue
		}
		_, err := tap.WriteString(piece)
		require.NoError(t, err)
	}
	return tap, recorder.Body.String()
}

func events(lines ...string) string {
	return strings.Join(lines, "\n\n") + "\n\n"
}

// The usage is kept as the response states it, with what it says beside the
// token totals, and the content blocks are counted by type.
func TestNativeTapReadsAMessagesStream(t *testing.T) {
	const start = `{"input_tokens":1200,"output_tokens":1,"cache_read_input_tokens":0}`
	const final = `{"output_tokens":300,"server_tool_use":{"web_search_requests":2,"web_fetch_requests":0},"iterations":[{"type":"compaction","input_tokens":900,"output_tokens":90},{"type":"message","input_tokens":1200,"output_tokens":300}]}`
	stream := events(
		`event: message_start`+"\n"+`data: {"type":"message_start","message":{"id":"msg_1","usage":`+start+`}}`,
		`event: ping`+"\n"+`data: {"type":"ping"}`,
		`event: content_block_start`+"\n"+`data: {"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","name":"web_search"}}`,
		`event: content_block_start`+"\n"+`data: {"type":"content_block_start","index":1,"content_block":{"type":"web_search_tool_result"}}`,
		`event: content_block_start`+"\n"+`data: {"type":"content_block_start","index":2,"content_block":{"type":"server_tool_use","name":"web_search"}}`,
		`event: content_block_start`+"\n"+`data: {"type":"content_block_start","index":3,"content_block":{"type":"web_search_tool_result"}}`,
		`event: content_block_start`+"\n"+`data: {"type":"content_block_start","index":4,"content_block":{"type":"text","text":""}}`,
		`event: content_block_delta`+"\n"+`data: {"type":"content_block_delta","index":4,"delta":{"type":"text_delta","text":"data: {\"type\":\"message_delta\"}"}}`,
		`: a comment`,
		`data: not json`,
		`event: message_delta`+"\n"+`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":`+final+`}`,
		`event: message_stop`+"\n"+`data: {"type":"message_stop"}`,
	)
	tap, got := tapped(t, "messages", "text/event-stream; charset=utf-8", stream, 0)
	require.Equal(t, stream, got)
	report := tap.result()
	require.True(t, report.Stream)
	require.JSONEq(t, start, string(report.UsageAtStart))
	require.JSONEq(t, final, string(report.Usage))
	require.Equal(t, map[string]int{"server_tool_use": 2, "web_search_tool_result": 2, "text": 1}, report.Parts)
	require.Equal(t, map[string]int{"web_search": 2}, report.Tools)
	require.Empty(t, report.Error)
	require.False(t, report.Cut)
}

// A responses stream names each output item as it is done, and its last event
// carries the usage and the tier the request was served at.
func TestNativeTapReadsAResponsesStream(t *testing.T) {
	const final = `{"input_tokens":1200,"input_tokens_details":{"cached_tokens":0},"output_tokens":300,"total_tokens":1500}`
	stream := strings.ReplaceAll(events(
		`event: response.output_item.done`+"\n"+`data: {"type":"response.output_item.done","item":{"type":"web_search_call","id":"ws_1"}}`,
		`event: response.output_item.done`+"\n"+`data: {"type":"response.output_item.done","item":{"type":"code_interpreter_call","id":"ci_1"}}`,
		`event: response.output_item.done`+"\n"+`data: {"type":"response.output_item.done","item":{"type":"web_search_call","id":"ws_2"}}`,
		`event: response.output_item.done`+"\n"+`data: {"type":"response.output_item.done","item":{"type":"message","id":"msg_1"}}`,
		`event: response.completed`+"\n"+`data: {"type":"response.completed","response":{"id":"resp_1","service_tier":"priority","output":[{"type":"message"}],"usage":`+final+`}}`,
	), "\n", "\r\n")
	tap, got := tapped(t, "responses", "text/event-stream", stream, 0)
	require.Equal(t, stream, got)
	report := tap.result()
	require.JSONEq(t, final, string(report.Usage))
	require.Nil(t, report.UsageAtStart)
	require.Equal(t, map[string]int{"web_search_call": 2, "code_interpreter_call": 1, "message": 1}, report.Parts)
	require.Equal(t, "priority", report.ServiceTier)

	// A stream that names no item is counted from the list in its last event.
	tap, _ = tapped(t, "responses", "text/event-stream",
		events(`data: {"type":"response.completed","response":{"output":[{"type":"image_generation_call"},{"type":"message"}],"usage":`+final+`}}`), 0)
	require.Equal(t, map[string]int{"image_generation_call": 1, "message": 1}, tap.result().Parts)

	// A response that failed says why.
	tap, _ = tapped(t, "responses", "text/event-stream",
		events(`data: {"type":"response.failed","response":{"error":{"code":"server_error","message":"the tool is not offered here"}}}`), 0)
	require.Equal(t, "the tool is not offered here", tap.result().Error)
	require.Nil(t, tap.result().Usage)
}

// A chat stream has no event types. The chunk that closes it carries the
// usage, and the tap keeps that as stated. Nothing in a chat completion says
// what the supplier ran beside the answer, so nothing is counted from it.
func TestNativeTapReadsAChatCompletion(t *testing.T) {
	const usage = `{"prompt_tokens":1200,"completion_tokens":300,"total_tokens":1500,"prompt_tokens_details":{"cached_tokens":200},"completion_tokens_details":{"reasoning_tokens":64}}`
	stream := events(
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}],"usage":null}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"the \"usage\" and the \"error\" of a reply"},"finish_reason":null}]}`,
		`: keep-alive`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"m","service_tier":"priority","choices":[],"usage":`+usage+`}`,
		`data: [DONE]`,
	)
	tap, got := tapped(t, "chat", "text/event-stream", stream, 0)
	require.Equal(t, stream, got)
	report := tap.result()
	require.True(t, report.Stream)
	require.JSONEq(t, usage, string(report.Usage))
	require.Equal(t, "priority", report.ServiceTier)
	require.Nil(t, report.UsageAtStart)
	require.Nil(t, report.Parts)
	require.Nil(t, report.Tools)
	require.Empty(t, report.Error)
	require.False(t, report.extras("chat").Any())

	// A stream that ends without usage leaves none, and one that fails says why.
	tap, _ = tapped(t, "chat", "text/event-stream",
		events(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`, `data: [DONE]`), 0)
	require.Nil(t, tap.result().Usage)
	tap, _ = tapped(t, "chat", "text/event-stream", events(`data: {"error":{"message":"the model is overloaded","type":"server_error"}}`), 0)
	require.Equal(t, "the model is overloaded", tap.result().Error)

	body := `{"id":"chatcmpl-1","object":"chat.completion","model":"m","service_tier":"default","choices":[{"index":0,"message":{"role":"assistant","content":"ok",
	 "annotations":[{"type":"url_citation","url_citation":{"url":"https://example.invalid"}}]},"finish_reason":"stop"}],"usage":` + usage + `}`
	tap, got = tapped(t, "chat", "application/json", body, 0)
	require.Equal(t, body, got)
	report = tap.result()
	require.False(t, report.Stream)
	require.JSONEq(t, usage, string(report.Usage))
	require.Equal(t, "default", report.ServiceTier)
	require.Nil(t, report.Parts)
	require.Equal(t, clientbridge.NativeExtras{}.Any(), report.extras("chat").Any())
	// Whatever a supplier adds to the usage of a chat completion, nothing is
	// read from it as a count.
	odd := nativeReport{Usage: []byte(`{"prompt_tokens":1,"server_tool_use":{"web_search_requests":3},"inference_geo":"us","iterations":[{"type":"compaction","input_tokens":9}]}`)}
	require.True(t, reflect.DeepEqual(clientbridge.NativeExtras{}, odd.extras("chat")))
}

func TestNativeTapReadsAResponseThatIsNotAStream(t *testing.T) {
	const usage = `{"input_tokens":10,"output_tokens":20,"server_tool_use":{"web_search_requests":1}}`
	body := `{"id":"msg_1","type":"message","content":[{"type":"server_tool_use"},{"type":"web_search_tool_result"},{"type":"text","text":"ok"}],"usage":` + usage + `}`
	tap, got := tapped(t, "messages", "application/json", body, 0)
	require.Equal(t, body, got)
	report := tap.result()
	require.False(t, report.Stream)
	require.JSONEq(t, usage, string(report.Usage))
	require.Equal(t, map[string]int{"server_tool_use": 1, "web_search_tool_result": 1, "text": 1}, report.Parts)
	// A tool the content does not name is not counted by name.
	require.Nil(t, report.Tools)
	// Asking twice counts once.
	require.Equal(t, report.Parts, tap.result().Parts)

	body = `{"id":"resp_1","object":"response.compaction","service_tier":"default","output":[{"type":"compaction"}],"usage":{"input_tokens":5,"output_tokens":6,"total_tokens":11}}`
	tap, _ = tapped(t, "responses", "application/json", body, 0)
	report = tap.result()
	require.JSONEq(t, `{"input_tokens":5,"output_tokens":6,"total_tokens":11}`, string(report.Usage))
	require.Equal(t, map[string]int{"compaction": 1}, report.Parts)
	require.Equal(t, "default", report.ServiceTier)

	// A refusal by the supplier is kept with its reason, cut to a length.
	body = `{"type":"error","error":{"type":"invalid_request_error","message":"` + strings.Repeat("é", 400) + `"}}`
	tap, _ = tapped(t, "messages", "application/json", body, 0)
	report = tap.result()
	require.Equal(t, strings.Repeat("é", 150), report.Error)
	require.Nil(t, report.Usage)

	// What is not JSON leaves nothing.
	tap, _ = tapped(t, "messages", "text/html", "<html>bad gateway</html>", 0)
	require.Equal(t, nativeReport{}, tap.result())
}

// The client gets all of a response whatever its size. The tap gives up on a
// part that is too long for it and says so.
func TestNativeTapSkipsWhatIsTooLong(t *testing.T) {
	long := `data: {"type":"content_block_delta","delta":{"text":"` + strings.Repeat("x", 300) + `"}}`
	stream := events(
		`data: {"type":"content_block_start","content_block":{"type":"text"}}`,
		long,
		`data: {"type":"message_delta","usage":{"output_tokens":3}}`,
	)
	tap, got := tapped(t, "messages", "text/event-stream", stream, 128)
	require.Equal(t, stream, got)
	report := tap.result()
	require.True(t, report.Cut)
	require.JSONEq(t, `{"output_tokens":3}`, string(report.Usage))
	require.Equal(t, map[string]int{"text": 1}, report.Parts)

	body := `{"content":[{"type":"text","text":"` + strings.Repeat("x", 300) + `"}],"usage":{"output_tokens":3}}`
	tap, got = tapped(t, "messages", "application/json", body, 128)
	require.Equal(t, body, got)
	report = tap.result()
	require.True(t, report.Cut)
	require.Nil(t, report.Usage)
	require.Nil(t, report.Parts)
}

// used reads what a response used beyond its tokens.
func used(t *testing.T, protocol, contentType, response string) clientbridge.NativeExtras {
	t.Helper()
	tap, _ := tapped(t, protocol, contentType, response, 0)
	return tap.result().extras(protocol)
}

func block(kind, name string) string {
	if name != "" {
		name = `,"name":"` + name + `"`
	}
	return `data: {"type":"content_block_start","content_block":{"type":"` + kind + `"` + name + `}}`
}

// The wallet is charged from the token totals. What a messages response used
// beside those is read from the usage it states and from its content.
func TestNativeTapFindsWhatAMessagesResponseUsedBesideItsTokens(t *testing.T) {
	stream := func(start, end string, blocks ...string) string {
		lines := []string{`data: {"type":"message_start","message":{"usage":` + start + `}}`}
		lines = append(lines, blocks...)
		return events(append(lines, `data: {"type":"message_delta","usage":`+end+`}`)...)
	}
	for _, tc := range []struct {
		name, response string
		want           clientbridge.NativeExtras
	}{
		{"tokens and the tools of the client", stream(
			`{"input_tokens":1200,"output_tokens":1,"inference_geo":"global","speed":"fast","service_tier":"priority"}`,
			`{"output_tokens":300,"server_tool_use":{"web_search_requests":0,"web_fetch_requests":0},"iterations":[{"type":"message","input_tokens":1200,"output_tokens":300}]}`,
			block("thinking", ""), block("text", ""), block("tool_use", "Bash")), clientbridge.NativeExtras{}},
		// The count in the usage is what the supplier charges for: one of the
		// three searches in the content failed.
		{"searches", stream(`{"input_tokens":1200}`, `{"output_tokens":300,"server_tool_use":{"web_search_requests":2,"web_fetch_requests":1}}`,
			block("server_tool_use", "web_search"), block("web_search_tool_result", ""), block("server_tool_use", "web_search"), block("web_search_tool_result", ""),
			block("server_tool_use", "web_search"), block("web_search_tool_result", ""), block("server_tool_use", "web_fetch"), block("web_fetch_tool_result", "")),
			clientbridge.NativeExtras{Searches: 2, OtherTools: 1}},
		{"a usage that counts no tools", stream(`{"input_tokens":1200}`, `{"output_tokens":300}`,
			block("server_tool_use", "web_search"), block("web_search_tool_result", ""), block("server_tool_use", "bash_code_execution"),
			block("bash_code_execution_tool_result", ""), block("server_tool_use", "text_editor_code_execution"), block("mcp_tool_use", "lookup"), block("mcp_tool_result", "")),
			clientbridge.NativeExtras{Searches: 1, CodeRuns: 2, OtherTools: 1}},
		{"code the usage counts", stream(`{"input_tokens":1200}`, `{"output_tokens":300,"server_tool_use":{"code_execution_requests":1}}`,
			block("server_tool_use", "bash_code_execution"), block("server_tool_use", "bash_code_execution"), block("container_upload", "")),
			clientbridge.NativeExtras{CodeRuns: 1}},
		// The search of tools costs its tokens and no more.
		{"a search of the tools", stream(`{"input_tokens":1200}`, `{"output_tokens":300}`,
			block("server_tool_use", "tool_search_tool_bm25"), block("tool_search_tool_result", "")), clientbridge.NativeExtras{}},
		{"a tool and a block nobody has heard of", stream(`{"input_tokens":1200}`, `{"output_tokens":300,"server_tool_use":{"oracle_requests":3}}`,
			block("server_tool_use", "divination"), block("omen", "")), clientbridge.NativeExtras{OtherTools: 5}},
		// The totals leave a summary out. Its input counts what it read from
		// the cache and wrote to it.
		{"a summary before the answer", stream(`{"input_tokens":1200}`,
			`{"output_tokens":300,"iterations":[{"type":"compaction","input_tokens":900,"output_tokens":90,"cache_read_input_tokens":4000,"cache_creation_input_tokens":100},{"type":"message","input_tokens":1200,"output_tokens":300}]}`,
			block("compaction", ""), block("text", "")), clientbridge.NativeExtras{SideInput: 5000, SideOutput: 90}},
		{"an advisor", stream(`{"input_tokens":1200}`,
			`{"output_tokens":300,"iterations":[{"type":"message","input_tokens":1200,"output_tokens":100},{"type":"advisor_message","model":"claude-opus-5-6","input_tokens":7000,"output_tokens":800},{"type":"message","input_tokens":1500,"output_tokens":200}]}`,
			block("server_tool_use", "advisor"), block("advisor_tool_result", "")), clientbridge.NativeExtras{SideInput: 7000, SideOutput: 800}},
		// The totals are those of the model that answered. The attempt that
		// was given up is a message of its own.
		{"an answer from another model", stream(`{"input_tokens":1200}`,
			`{"output_tokens":300,"iterations":[{"type":"message","model":"claude-fable-5-2","input_tokens":1200,"output_tokens":40},{"type":"fallback_message","model":"claude-opus-4-8","input_tokens":1200,"output_tokens":300}]}`,
			block("fallback", ""), block("text", "")), clientbridge.NativeExtras{SideInput: 1200, SideOutput: 40}},
		{"a region", stream(`{"input_tokens":1200,"inference_geo":"us"}`, `{"output_tokens":300}`, block("text", "")), clientbridge.NativeExtras{Region: "us"}},
		{"no region named", stream(`{"input_tokens":1200,"inference_geo":null}`, `{"output_tokens":300}`, block("text", "")), clientbridge.NativeExtras{}},
	} {
		require.Equal(t, tc.want, used(t, "messages", "text/event-stream", tc.response), tc.name)
		require.Equal(t, !reflect.DeepEqual(tc.want, clientbridge.NativeExtras{}), tc.want.Any(), tc.name)
	}

	// A summary on demand is a response whose totals are zero.
	body := `{"type":"message","stop_reason":"compaction","content":[{"type":"compaction"}],"usage":{"input_tokens":0,"output_tokens":0,"inference_geo":"global","iterations":[{"type":"compaction","input_tokens":144,"output_tokens":276}]}}`
	require.Equal(t, clientbridge.NativeExtras{SideInput: 144, SideOutput: 276}, used(t, "messages", "application/json", body))
	body = `{"type":"message","content":[{"type":"server_tool_use","name":"web_search"},{"type":"web_search_tool_result"},{"type":"text"}],"usage":{"input_tokens":10,"output_tokens":20,"inference_geo":"us","server_tool_use":{"web_search_requests":1}}}`
	require.Equal(t, clientbridge.NativeExtras{Searches: 1, Region: "us"}, used(t, "messages", "application/json", body))
	// A response that could not be read used nothing that is known of.
	require.False(t, used(t, "messages", "text/html", "<html>bad gateway</html>").Any())
}

// A responses answer lists what was run as output items.
func TestNativeTapFindsWhatAResponsesAnswerUsedBesideItsTokens(t *testing.T) {
	item := func(kind string) string {
		return `data: {"type":"response.output_item.done","item":{"type":"` + kind + `"}}`
	}
	const done = `data: {"type":"response.completed","response":{"service_tier":"priority","usage":{"input_tokens":1200,"output_tokens":300,"total_tokens":1500}}}`
	require.Equal(t, clientbridge.NativeExtras{}, used(t, "responses", "text/event-stream", events(
		item("reasoning"), item("function_call"), item("custom_tool_call"), item("local_shell_call"), item("shell_call"), item("apply_patch_call"),
		item("tool_search_call"), item("mcp_list_tools"), item("compaction"), item("message"), done)))
	require.Equal(t, clientbridge.NativeExtras{Searches: 2, CodeRuns: 3, OtherTools: 4}, used(t, "responses", "text/event-stream", events(
		item("web_search_call"), item("web_search_call"), item("code_interpreter_call"), item("shell_call"), item("shell_call_output"), item("shell_call_output"),
		item("image_generation_call"), item("file_search_call"), item("mcp_call"), item("something_new_call"), item("message"), done)))
	body := `{"object":"response","output":[{"type":"web_search_call"},{"type":"message"}],"usage":{"input_tokens":7,"output_tokens":9,"total_tokens":16}}`
	require.Equal(t, clientbridge.NativeExtras{Searches: 1}, used(t, "responses", "application/json", body))
}

type brokenWriter struct{ gin.ResponseWriter }

func (brokenWriter) Header() http.Header { panic("no header") }

// The tap reads every response of the path. A fault in the reading leaves the
// client its answer.
func TestNativeTapFailsWithoutLosingTheAnswer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	tap := &nativeTap{ResponseWriter: brokenWriter{c.Writer}, protocol: "messages"}
	n, err := tap.Write([]byte(`{"usage":{}}`))
	require.NoError(t, err)
	require.Equal(t, 12, n)
	n, err = tap.WriteString("more")
	require.NoError(t, err)
	require.Equal(t, 4, n)
	require.Equal(t, `{"usage":{}}more`, recorder.Body.String())
	require.True(t, tap.report.Cut)
}
