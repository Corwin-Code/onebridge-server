package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Retrying a generation is permitted only before the first visible output.
// Server-side tools and stored conversation state cannot be replayed safely.
func canRetryModel(c *gin.Context, n clientbridge.NativeRequest) bool {
	return !c.Writer.Written() && c.Request.Context().Err() == nil && !gjson.GetBytes(n.Body, "store").Bool()
}

func modelTimeout(ctx context.Context, err error) bool {
	var timeout net.Error
	return ctx.Err() == nil && errors.As(err, &timeout) && timeout.Timeout()
}

// How long a dispatched generation may keep running once its client is gone.
// The supplier bills it either way; reading on to the terminal usage lets the
// hold settle at the real cost instead of waiting out the evidence deadline.
const orphanedSendLimit = 10 * time.Minute

// The send ignores client cancellation. It ends on stop, or once the client
// has been gone for the limit.
func detachedSend(client context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(client))
	unwatch := context.AfterFunc(client, func() {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
			cancel()
		}
	})
	return ctx, func() { unwatch(); cancel() }
}

func (h *ClientBridgeHandler) sendCommercial(c *gin.Context, n clientbridge.NativeRequest, session string, sendSession bool, stream *apicompat.ResponsesEventToChatState, start time.Time, dispatched, settled *bool) {
	ctx := c.Request.Context()
	if n.Protocol == "messages" && c.GetHeader("anthropic-version") != "2023-06-01" {
		bridgeNativeError(c, &clientbridge.Fault{Status: 422, Reason: "unsupported_version"})
		return
	}
	if h.router == nil {
		bridgeNativeError(c, errNoTarget)
		return
	}
	targets, err := h.store.Targets(ctx, n)
	if err != nil {
		bridgeNativeError(c, err)
		return
	}
	tried := map[int64]bool{}
	choice, err := h.router.choose(ctx, session, targets, tried)
	if err != nil {
		bridgeNativeError(c, err)
		return
	}
	defer func() { choice.release() }()
	hash := sha256.Sum256(n.Body)
	if err = h.store.Dispatch(ctx, n.ID, hash[:], n.Cap); err != nil {
		bridgeNativeError(c, err)
		return
	}

	// An attempt is persisted before each send. A second one requires an
	// explicitly retryable predecessor, under the original reservation.
	for ordinal := 1; ; ordinal++ {
		t := choice.Target
		tried[t.Account] = true
		a, err := h.store.BeginAttempt(ctx, n, t, ordinal)
		if err != nil {
			bridgeNativeError(c, err)
			return
		}
		*dispatched = true
		call, stop := detachedSend(ctx, orphanedSendLimit)
		reply, err := h.callModel(call, c, n, t, a, session, sendSession)
		if err == nil && reply != nil && reply.StatusCode == http.StatusOK {
			wire := n
			wire.PublicModel, wire.Model = n.Model, t.Model
			err = h.deliverNative(c, wire, reply, stream, start)
			*settled = err == nil
			// A read timeout before the first byte can follow the same retry
			// path as a header timeout. Never replay a visible stream.
			if timeout := modelTimeout(call, err); !timeout || !canRetryModel(c, n) {
				_ = reply.Body.Close()
				stop()
				job, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				if !*settled {
					_ = h.store.EndAttempt(job, a.Request, reply.StatusCode, "uncertain")
				}
				_, _ = h.router.observe(job, t.Group, timeout)
				if err != nil && !c.Writer.Written() {
					bridgeNativeError(c, err)
				}
				return
			}
			if stream != nil {
				include := stream.IncludeUsage
				stream = apicompat.NewResponsesEventToChatState()
				stream.IncludeUsage = include
			}
		}
		status := 0
		if reply != nil {
			status = reply.StatusCode
			if reply.Body != nil {
				_ = reply.Body.Close()
			}
		}
		qualified := status == 429 || (status >= 500 && status < 600) || modelTimeout(call, err)
		stop()
		job, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, observeErr := h.router.observe(job, t.Group, qualified)
		if qualified && observeErr == nil && canRetryModel(c, n) {
			next, chooseErr := h.router.choose(ctx, session, targets, tried)
			if chooseErr == nil {
				endErr := h.store.EndAttempt(job, a.Request, status, "retryable")
				cancel()
				if endErr != nil {
					next.release()
					bridgeNativeError(c, endErr)
					return
				}
				*dispatched = false
				choice.release()
				choice = next
				continue
			}
		}
		// Explicit rejections release their hold. An ambiguous transport failure
		// has no defensible usage yet and cannot be charged or sent a second time.
		outcome := "uncertain"
		if err == nil && status >= 400 {
			outcome = "failed"
		}
		if h.store.EndAttempt(job, a.Request, status, outcome) == nil && outcome == "failed" {
			*settled = h.store.Settle(job, n.ID, nil) == nil
		}
		cancel()
		code := http.StatusBadGateway
		if status == 429 {
			code = status
		}
		bridgeNativeError(c, &clientbridge.Fault{Status: code, Reason: "service_unavailable"})
		return
	}
}

func (h *ClientBridgeHandler) callModel(ctx context.Context, c *gin.Context, n clientbridge.NativeRequest, t clientbridge.Target, a clientbridge.Attempt, session string, sendSession bool) (*http.Response, error) {
	ctx = service.WithHTTPUpstreamRedirectsDisabled(service.WithHTTPUpstreamPublicHostsOnly(ctx))
	path := n.Protocol
	if n.Rules.ChatCompletions {
		path = "chat/completions"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.Origin+"/v1/"+path, bytes.NewReader(a.Body))
	if err != nil {
		return nil, err
	}
	req.URL.RawQuery = c.Request.URL.RawQuery // already validated by ManagedGateway
	req.GetBody = nil
	req.Header.Set("X-Client-Request-Id", a.Request)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	if n.Stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if n.Protocol == "messages" {
		req.Header.Set("x-api-key", a.Key)
		req.Header.Set("anthropic-version", c.GetHeader("anthropic-version"))
		if beta := c.GetHeader("anthropic-beta"); beta != "" {
			req.Header.Set("anthropic-beta", beta)
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+a.Key)
	}
	if sendSession {
		req.Header.Set("session_id", session)
	}
	return h.http.Do(req, "", t.Account, t.Concurrency)
}
