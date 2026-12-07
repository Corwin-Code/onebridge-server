package handler

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
)

func TestWorkBuddyStreamingToolAndReceipt(t *testing.T) {
	tariff, err := clientbridge.ParseTariff([]byte(`[{"input_units_per_million":"1000000","output_units_per_million":"2000000","cache_read_units_per_million":"0"}]`))
	if err != nil {
		t.Fatal(err)
	}
	request := clientbridge.NativeRequest{Model: "test", Protocol: "responses", Tariff: tariff}
	events := []string{
		`{"type":"response.created","response":{"id":"r1","model":"test","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","name":"read_file","call_id":"call_1","id":"item1"}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{}"}`,
	}
	terminal := `{"type":"response.completed","response":{"object":"response","id":"r1","model":"test","status":"completed","usage":{"input_tokens":10,"output_tokens":5,"input_tokens_details":{"cached_tokens":2}}}}`
	for _, tc := range []struct {
		name, end string
		complete  bool
	}{
		{"complete", terminal, true},
		{"truncated", "", false},
		{"missing usage", `{"type":"response.completed","response":{"object":"response","id":"r1","model":"test","status":"completed"}}`, false},
		{"unverified terminal", `{"type":"response.done"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunks := append([]string{}, events...)
			if tc.end != "" {
				chunks = append(chunks, tc.end)
			}
			stream := "data: " + strings.Join(chunks, "\n\ndata: ") + "\n\n"
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			meter := clientbridge.NewMeter(request, time.Now())
			state := apicompat.NewResponsesEventToChatState()
			state.IncludeUsage = true
			err := copyNativeEvents(ctx.Writer, strings.NewReader(stream), meter, state)
			body := w.Body.String()
			if (err == nil) != tc.complete || strings.Contains(body, "[DONE]") != tc.complete {
				t.Fatalf("invalid stream termination for %s", tc.name)
			}
			if tc.complete {
				receipt, e := meter.Receipt()
				if e != nil || receipt.RetailUnits != 18 || !strings.Contains(body, "read_file") || !strings.Contains(body, "tool_calls") {
					t.Fatal("incorrect tool result or original metering")
				}
			}
		})
	}
}
