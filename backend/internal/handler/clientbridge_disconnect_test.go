package handler

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
)

// Accepts one write, then behaves like a closed connection.
type droppedClient struct {
	gin.ResponseWriter
	writes int
}

func (d *droppedClient) WriteString(s string) (int, error) {
	if d.writes++; d.writes > 1 {
		return 0, errors.New("broken pipe")
	}
	return d.ResponseWriter.WriteString(s)
}

func TestNativeStreamOutlivesClient(t *testing.T) {
	tariff, err := clientbridge.ParseTariff([]byte(`[{"input_units_per_million":"1000000","output_units_per_million":"2000000","cache_read_units_per_million":"0"}]`))
	if err != nil {
		t.Fatal(err)
	}
	request := clientbridge.NativeRequest{Model: "test", Protocol: "responses", Tariff: tariff}
	stream := "data: " + strings.Join([]string{
		`{"type":"response.created","response":{"id":"r1","model":"test","status":"in_progress"}}`,
		`{"type":"response.output_text.delta","delta":"first"}`,
		`{"type":"response.output_text.delta","delta":"second"}`,
		`{"type":"response.completed","response":{"object":"response","id":"r1","model":"test","status":"completed","usage":{"input_tokens":10,"output_tokens":5,"input_tokens_details":{"cached_tokens":2}}}}`,
	}, "\n\ndata: ") + "\n\n"
	for name, chat := range map[string]*apicompat.ResponsesEventToChatState{"native": nil, "chat": apicompat.NewResponsesEventToChatState()} {
		t.Run(name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			client := &droppedClient{ResponseWriter: ctx.Writer}
			meter := clientbridge.NewMeter(request, time.Now())
			if err := copyNativeEvents(client, strings.NewReader(stream), meter, chat); err != nil {
				t.Fatalf("a dropped client ended the read: %v", err)
			}
			if client.writes != 2 {
				t.Fatalf("%d writes to a dropped client", client.writes)
			}
			receipt, err := meter.Receipt()
			if err != nil || receipt.RetailUnits != 18 {
				t.Fatalf("lost the terminal usage: %+v %v", receipt, err)
			}
		})
	}
}

func TestDetachedSendOutlivesClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, leave := context.WithCancel(context.Background())
		send, stop := detachedSend(client, time.Minute)
		defer stop()
		leave()
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if send.Err() != nil {
			t.Fatal("the send ended with its client")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if send.Err() == nil {
			t.Fatal("an orphaned send outlived its limit")
		}
	})
	synctest.Test(t, func(t *testing.T) {
		client, leave := context.WithCancel(context.Background())
		send, stop := detachedSend(client, time.Minute)
		stop()
		if send.Err() == nil {
			t.Fatal("stop left the send running")
		}
		leave()
		synctest.Wait()
	})
}
