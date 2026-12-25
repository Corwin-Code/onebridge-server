package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// tapped writes a response through a tap a few bytes at a time, as a stream
// arrives, and returns the tap with what the client got.
func tapped(t *testing.T, protocol, contentType, response string, limit int) (*ungatedTap, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer.Header().Set("Content-Type", contentType)
	tap := &ungatedTap{ResponseWriter: c.Writer, protocol: protocol, limit: limit}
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
func TestUngatedTapReadsAMessagesStream(t *testing.T) {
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
	require.Empty(t, report.Error)
	require.False(t, report.Cut)
}

// A responses stream names each output item as it is done, and its last event
// carries the usage and the tier the request was served at.
func TestUngatedTapReadsAResponsesStream(t *testing.T) {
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

func TestUngatedTapReadsAResponseThatIsNotAStream(t *testing.T) {
	const usage = `{"input_tokens":10,"output_tokens":20,"server_tool_use":{"web_search_requests":1}}`
	body := `{"id":"msg_1","type":"message","content":[{"type":"server_tool_use"},{"type":"web_search_tool_result"},{"type":"text","text":"ok"}],"usage":` + usage + `}`
	tap, got := tapped(t, "messages", "application/json", body, 0)
	require.Equal(t, body, got)
	report := tap.result()
	require.False(t, report.Stream)
	require.JSONEq(t, usage, string(report.Usage))
	require.Equal(t, map[string]int{"server_tool_use": 1, "web_search_tool_result": 1, "text": 1}, report.Parts)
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
	require.Equal(t, ungatedReport{}, tap.result())
}

// The client gets all of a response whatever its size. The tap gives up on a
// part that is too long for it and says so.
func TestUngatedTapSkipsWhatIsTooLong(t *testing.T) {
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
