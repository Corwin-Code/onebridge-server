package handler

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Sends through the standard client, as the production upstream does.
type plainUpstream struct {
	service.HTTPUpstream
	client *http.Client
}

func (p plainUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return p.client.Do(req)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCallModelKnowsWhetherTheRequestLeft(t *testing.T) {
	const body = `{"model":"test","input":"hello"}`
	call := func(t *testing.T, client *http.Client, origin string) (status int, sent bool, err error) {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		h := &ClientBridgeHandler{http: plainUpstream{client: client}}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		reply, sent, err := h.callModel(ctx, c, clientbridge.NativeRequest{Protocol: "responses"}, clientbridge.Target{Origin: origin},
			clientbridge.Attempt{Request: "attempt", Body: []byte(body), Key: "fixture"}, "", false)
		if reply != nil {
			status = reply.StatusCode
			_ = reply.Body.Close()
		}
		return status, sent, err
	}
	fresh := func() *http.Client { return &http.Client{Transport: &http.Transport{}} }

	t.Run("refused", func(t *testing.T) {
		gone, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		origin := "http://" + gone.Addr().String()
		_ = gone.Close()
		if _, sent, err := call(t, fresh(), origin); err == nil || sent {
			t.Fatalf("a refused connection counted as sent: %v %v", sent, err)
		}
	})
	t.Run("failed handshake", func(t *testing.T) {
		var reached atomic.Bool
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
		server.Config.ErrorLog = log.New(io.Discard, "", 0)
		server.StartTLS()
		defer server.Close()
		// This client does not trust the server's certificate.
		if _, sent, err := call(t, fresh(), server.URL); err == nil || sent || reached.Load() {
			t.Fatalf("a failed handshake counted as sent: %v %v %v", sent, reached.Load(), err)
		}
	})
	t.Run("dropped after the request", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		received := make(chan string, 1)
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				received <- err.Error()
				return
			}
			defer func() { _ = conn.Close() }()
			seen := make([]byte, 0, 1024)
			chunk := make([]byte, 1024)
			for len(seen) < len(body) || string(seen[len(seen)-len(body):]) != body {
				n, err := conn.Read(chunk)
				if err != nil {
					break
				}
				seen = append(seen, chunk[:n]...)
			}
			received <- string(seen)
		}()
		_, sent, err := call(t, fresh(), "http://"+listener.Addr().String())
		if got := <-received; len(got) < len(body) || got[len(got)-len(body):] != body {
			t.Fatalf("the supplier did not receive the request: %q", got)
		}
		if err == nil || !sent {
			t.Fatalf("a request the supplier received counted as unsent: %v %v", sent, err)
		}
	})
	t.Run("answered", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, _ := io.ReadAll(r.Body)
			// The body wrapper must not change how the request is framed.
			if string(got) != body || r.ContentLength != int64(len(body)) || len(r.TransferEncoding) != 0 {
				w.WriteHeader(http.StatusBadRequest)
			}
		}))
		defer server.Close()
		if status, sent, err := call(t, fresh(), server.URL); err != nil || status != http.StatusOK || !sent {
			t.Fatalf("status %d, sent %v: %v", status, sent, err)
		}
	})
	// The production upstream turns a private address away before it dials.
	t.Run("refused by the host check", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		h := &ClientBridgeHandler{http: repository.NewHTTPUpstream(nil)}
		reply, sent, err := h.callModel(context.Background(), c, clientbridge.NativeRequest{Protocol: "responses"}, clientbridge.Target{Origin: "http://127.0.0.1:9"},
			clientbridge.Attempt{Request: "attempt", Body: []byte(body), Key: "fixture"}, "", false)
		if reply != nil {
			_ = reply.Body.Close()
		}
		if err == nil || sent {
			t.Fatalf("a request the host check refused counted as sent: %v %v", sent, err)
		}
	})
	// Once a connection exists the supplier may have seen the request, even if
	// the failure came before the body was read.
	t.Run("connected, then lost", func(t *testing.T) {
		lost := errors.New("connection reset")
		connected := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			httptrace.ContextClientTrace(r.Context()).GotConn(httptrace.GotConnInfo{})
			return nil, lost
		})}
		if _, sent, err := call(t, connected, "http://supplier.invalid"); !errors.Is(err, lost) || !sent {
			t.Fatalf("a request on an open connection counted as unsent: %v %v", sent, err)
		}
	})
	// A transport that reports no connection events still has to read the body.
	t.Run("silent transport", func(t *testing.T) {
		lost := errors.New("connection reset")
		read := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			_, _ = io.ReadAll(r.Body)
			return nil, lost
		})}
		if _, sent, err := call(t, read, "http://supplier.invalid"); !errors.Is(err, lost) || !sent {
			t.Fatalf("a body the transport read counted as unsent: %v %v", sent, err)
		}
		untouched := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, lost })}
		if _, sent, err := call(t, untouched, "http://supplier.invalid"); !errors.Is(err, lost) || sent {
			t.Fatalf("an untouched body counted as sent: %v %v", sent, err)
		}
	})
}
