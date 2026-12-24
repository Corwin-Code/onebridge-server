package repository

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type watchedBody struct {
	io.Reader
	read atomic.Bool
}

func (w *watchedBody) Read(p []byte) (int, error) {
	w.read.Store(true)
	return w.Reader.Read(p)
}

// The OneBridge gateway releases a hold when a request never left. It tells by
// these two signals, so this client must not read a body before it has a
// connection, and must pass connection events through.
func TestHTTPUpstreamDoReportsWhetherARequestLeft(t *testing.T) {
	send := func(t *testing.T, base context.Context, url string) (read, connected bool, err error) {
		t.Helper()
		body := &watchedBody{Reader: strings.NewReader(`{"input":"hello"}`)}
		var got atomic.Bool
		ctx := httptrace.WithClientTrace(base, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { got.Store(true) }})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = 17
		reply, err := NewHTTPUpstream(nil).Do(req, "", 1, 1)
		if reply != nil {
			_, _ = io.Copy(io.Discard, reply.Body)
			_ = reply.Body.Close()
		}
		return body.read.Load(), got.Load(), err
	}

	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := "http://" + gone.Addr().String()
	_ = gone.Close()
	if read, connected, err := send(t, context.Background(), refused); err == nil || read || connected {
		t.Fatalf("refused connection: read %v, connected %v, %v", read, connected, err)
	}

	var reached atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer server.Close()
	// The gateway marks its sends as public hosts only. The host check turns
	// this local server away before dialing, with the body untouched.
	if read, connected, err := send(t, service.WithHTTPUpstreamPublicHostsOnly(context.Background()), server.URL); err == nil || read || connected || reached.Load() {
		t.Fatalf("refused by the host check: read %v, connected %v, reached %v, %v", read, connected, reached.Load(), err)
	}
	if read, connected, err := send(t, context.Background(), server.URL); err != nil || !read || !connected || !reached.Load() {
		t.Fatalf("answered request: read %v, connected %v, reached %v, %v", read, connected, reached.Load(), err)
	}
}
