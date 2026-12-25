package handler

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func bridgeNativeError(c *gin.Context, err error) {
	status, reason := 503, "service_unavailable"
	var f *clientbridge.Fault
	if errors.As(err, &f) {
		status, reason = f.Status, f.Reason
	}
	switch reason {
	case "upstream_unavailable", "route_unavailable", "route_budget_unverified":
		reason = "service_unavailable"
	}
	label := "api_error"
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge:
		label = "invalid_request_error"
	case http.StatusUnauthorized:
		label = "authentication_error"
	case http.StatusForbidden:
		label = "permission_error"
	case http.StatusPaymentRequired:
		label = "billing_error"
	case http.StatusTooManyRequests:
		label = "rate_limit_error"
	}
	text := strings.ReplaceAll(reason, "_", " ")
	if f != nil && f.Detail != "" {
		text = f.Detail
	}
	message := gin.H{"type": label, "message": text, "reason": reason}
	body := gin.H{"error": message}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/messages") {
		body["type"] = "error"
	} else {
		message["code"] = reason
		message["param"] = nil
	}
	c.AbortWithStatusJSON(status, body)
}
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	raw, e := io.ReadAll(io.LimitReader(r, limit+1))
	if e != nil {
		return nil, e
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("body exceeds limit or read failed")
	}
	return raw, nil
}
func deviceCredential(c *gin.Context) (string, bool) {
	bearer := strings.Fields(c.GetHeader("Authorization"))
	a := ""
	if len(bearer) == 2 && strings.EqualFold(bearer[0], "Bearer") {
		a = bearer[1]
	}
	x := c.GetHeader("x-api-key")
	if !strings.HasPrefix(x, "ob_device_") && !strings.HasPrefix(a, "ob_device_") {
		return "", false
	}
	if (x != "" && c.GetHeader("Authorization") != "") || len(c.Request.Header.Values("Authorization")) > 1 || len(c.Request.Header.Values("x-api-key")) > 1 {
		return "", true
	}
	if x != "" {
		return x, true
	}
	return a, true
}

// Compare the wire value exactly. Parsed query maps can hide duplicates,
// empty segments or alternate encodings of the parameter name.
func managedQueryAllowed(protocol, raw string) bool {
	return raw == "" || (protocol == "messages" && raw == "beta=true")
}

// Managed devices take the native API-key path only. Legacy OAuth transforms,
// protocol conversion and rejected-field retries are never run on a prepaid send.
func (h *ClientBridgeHandler) ManagedGateway(c *gin.Context) {
	key, managed := deviceCredential(c)
	if !managed {
		return
	}
	// The request ends here unless it is handed to the native gateway.
	native := false
	defer func() {
		if !native {
			c.Abort()
		}
	}()
	path := c.Request.URL.Path
	protocol := ""
	// counting and compacting are served by the native gateway only. The
	// prepaid path has no price for either.
	counting, compacting := false, false
	switch path {
	case "/v1/messages":
		protocol = "messages"
	case "/v1/messages/count_tokens":
		protocol, counting = "messages", true
	case "/v1/chat/completions", "/v1/responses", "/responses", "/backend-api/codex/responses":
		protocol = "responses"
	case "/v1/responses/compact", "/responses/compact", "/backend-api/codex/responses/compact":
		protocol, compacting = "responses", true
	}
	if c.Request.Method != "POST" || protocol == "" || !managedQueryAllowed(protocol, c.Request.URL.RawQuery) {
		bridgeNativeError(c, &clientbridge.Fault{Status: 422, Reason: "unsupported_budget_profile"})
		return
	}
	if protocol == "responses" && c.GetHeader("x-api-key") != "" {
		bridgeNativeError(c, &clientbridge.Fault{Status: 401, Reason: "invalid_device_key"})
		return
	}
	ctx := c.Request.Context()
	start := time.Now()
	identity, err := h.store.AuthenticateDevice(ctx, key)
	if err != nil {
		bridgeNativeError(c, err)
		return
	}
	chat := path == "/v1/chat/completions"
	if identity.Tool == "universal" {
		switch {
		case chat:
			identity.Tool = "workbuddy"
		case protocol == "messages":
			identity.Tool = "claude_code"
		default:
			identity.Tool = "codex_cli"
		}
	}
	if chat != (identity.Tool == "workbuddy") {
		bridgeNativeError(c, &clientbridge.Fault{Status: 403, Reason: "wrong_device_tool"})
		return
	}
	raw, err := readBounded(c.Request.Body, h.maxBody)
	if err != nil {
		bridgeNativeError(c, &clientbridge.Fault{Status: 413, Reason: "request_too_large"})
		return
	}
	var after func()
	if native, after, err = h.native.admit(c, h.store, identity, protocol, raw, counting); native || err != nil {
		if err != nil {
			native = false
			bridgeNativeError(c, err)
		}
		// The native gateway answers in the handlers that follow this one.
		if after != nil {
			c.Next()
			after()
		}
		return
	}
	if counting || compacting {
		bridgeNativeError(c, &clientbridge.Fault{Status: 422, Reason: "unsupported_budget_profile"})
		return
	}
	var stream *apicompat.ResponsesEventToChatState
	var prepared clientbridge.NativeRequest
	if chat {
		prepared, err = h.store.PrepareWorkBuddy(ctx, identity, raw)
		if err == nil && !prepared.Rules.ChatCompletions {
			stream = apicompat.NewResponsesEventToChatState()
			stream.IncludeUsage = prepared.IncludeUsage
		}
	} else {
		prepared, err = h.store.PrepareNative(ctx, identity, protocol, raw)
	}
	if err != nil {
		bridgeNativeError(c, err)
		return
	}
	c.Header("x-request-id", prepared.RequestID)
	dispatched, settled := false, false
	defer func() {
		if settled {
			return
		}
		job, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if dispatched {
			_ = h.store.MarkUncertain(job, prepared.ID)
		} else {
			_ = h.store.Settle(job, prepared.ID, nil)
		}
	}()
	sessionSeed := c.GetHeader("session_id")
	if sessionSeed == "" {
		sessionSeed = c.GetHeader("x-session-id")
	}
	if prepared.Rules.CatalogVersion > 0 {
		h.sendCommercial(c, prepared, modelSession(identity.User, prepared, sessionSeed), sessionSeed != "", stream, start, &dispatched, &settled)
		return
	}
	sum := sha256.Sum256([]byte(identity.ID + "/" + sessionSeed))
	session := hex.EncodeToString(sum[:])
	var selection *service.AccountSelectionResult
	private := prepared.Rules.PilotBinding != ""
	if private {
		var auth string
		auth, err = h.store.PrivateSendKey(ctx, prepared.ID)
		if err == nil {
			selection = &service.AccountSelectionResult{Acquired: true, Account: &service.Account{
				ID: prepared.Rules.AccountID, Type: service.AccountTypeAPIKey, Concurrency: 1,
				Credentials: map[string]any{"base_url": prepared.Rules.Origin, "api_key": auth},
			}}
		}
	} else {
		selection, err = h.selectAccount(ctx, protocol, &prepared.GroupID, session, prepared.Model, identity.User)
	}
	if selection != nil && selection.ReleaseFunc != nil {
		defer selection.ReleaseFunc()
	}
	if err != nil || selection == nil || selection.Account == nil || !selection.Acquired {
		bridgeNativeError(c, &clientbridge.Fault{Status: 503, Reason: "route_unavailable"})
		return
	}
	account := selection.Account
	origin := strings.TrimSuffix(account.GetCredential("base_url"), "/")
	if account.Type != service.AccountTypeAPIKey || account.ID != prepared.Rules.AccountID || origin != prepared.Rules.Origin || account.GetCredential("api_key") == "" || (account.ProxyID != nil && account.Proxy == nil) {
		bridgeNativeError(c, errors.New("unverified account"))
		return
	}
	proxy := ""
	if account.Proxy != nil {
		proxy = account.Proxy.URL()
	}
	callCtx := service.WithHTTPUpstreamRedirectsDisabled(service.WithHTTPUpstreamPublicHostsOnly(ctx))
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, origin+"/v1/"+protocol, bytes.NewReader(prepared.Body))
	if err != nil {
		bridgeNativeError(c, err)
		return
	}
	req.URL.RawQuery = c.Request.URL.RawQuery // already validated by ManagedGateway
	req.GetBody = nil
	req.Header.Set("X-Client-Request-Id", prepared.RequestID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	if prepared.Stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if protocol == "messages" {
		version := c.GetHeader("anthropic-version")
		if version != "2023-06-01" {
			bridgeNativeError(c, &clientbridge.Fault{Status: 422, Reason: "unsupported_version"})
			return
		}
		for _, name := range strings.Split(c.GetHeader("anthropic-beta"), ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			found := false
			for _, allowed := range prepared.Rules.AllowedBetas {
				if name == allowed {
					found = true
					break
				}
			}
			if !found {
				bridgeNativeError(c, &clientbridge.Fault{Status: 422, Reason: "unsupported_budget_profile"})
				return
			}
		}
		req.Header.Set("anthropic-version", version)
		if beta := c.GetHeader("anthropic-beta"); beta != "" {
			req.Header.Set("anthropic-beta", beta)
		}
		if prepared.Rules.Bearer {
			req.Header.Set("Authorization", "Bearer "+account.GetCredential("api_key"))
		} else {
			req.Header.Set("x-api-key", account.GetCredential("api_key"))
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+account.GetCredential("api_key"))
	}
	if sessionSeed != "" {
		req.Header.Set("session_id", session)
	}
	// Check the same body and URI that are handed to Do, then consume the
	// persistent single-send permission. The transport receives no retry key.
	actual, e := readBounded(req.Body, h.maxBody+64)
	if e != nil || req.URL.String() != origin+"/v1/"+protocol {
		bridgeNativeError(c, errors.New("final request changed"))
		return
	}
	var limits struct {
		Messages  int64 `json:"max_tokens"`
		Responses int64 `json:"max_output_tokens"`
	}
	if json.Unmarshal(actual, &limits) != nil {
		bridgeNativeError(c, errors.New("invalid final request"))
		return
	}
	cap := limits.Messages
	if protocol == "responses" {
		cap = limits.Responses
	}
	finalHash := sha256.Sum256(actual)
	req.Body = io.NopCloser(bytes.NewReader(actual))
	if err = h.store.Dispatch(ctx, prepared.ID, finalHash[:], cap); err != nil {
		bridgeNativeError(c, err)
		return
	}
	dispatched = true
	reply, err := h.http.Do(req, proxy, account.ID, account.Concurrency)
	if private {
		var status int
		var ref string
		if reply != nil {
			status = reply.StatusCode
			ref = reply.Header.Get("X-Request-Id")
			if ref == "" {
				ref = reply.Header.Get("Request-Id")
			}
		}
		job, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		evidenceErr := h.store.RecordPilotTransport(job, prepared.ID, status, ref)
		cancel()
		if evidenceErr != nil {
			if reply != nil && reply.Body != nil {
				_ = reply.Body.Close()
			}
			bridgeNativeError(c, evidenceErr)
			return
		}
	}
	if err != nil {
		bridgeNativeError(c, err)
		return
	}
	defer func() { _ = reply.Body.Close() }()
	if reply.StatusCode != 200 {
		status := 502
		if reply.StatusCode == 429 {
			status = 429
		}
		bridgeNativeError(c, &clientbridge.Fault{Status: status, Reason: "upstream_unavailable"})
		return
	}
	err = h.deliverNative(c, prepared, reply, stream, start)
	settled = err == nil
	if err != nil && !c.Writer.Written() {
		bridgeNativeError(c, err)
	}
}

func (h *ClientBridgeHandler) deliverNative(c *gin.Context, prepared clientbridge.NativeRequest, reply *http.Response, stream *apicompat.ResponsesEventToChatState, start time.Time) error {
	ctx := c.Request.Context()
	var err error
	chat := stream != nil
	media := strings.ToLower(strings.TrimSpace(strings.Split(reply.Header.Get("Content-Type"), ";")[0]))
	meter := clientbridge.NewMeter(prepared, start)
	if prepared.Stream {
		if media != "text/event-stream" {
			return errors.New("wrong media")
		}
		c.Header("Content-Type", "text/event-stream")
		c.Header("X-Accel-Buffering", "no")
		c.Header("Cache-Control", "no-store")
		err = copyNativeEvents(c.Writer, reply.Body, meter, stream)
	} else {
		if media != "application/json" {
			return errors.New("wrong media")
		}
		var body []byte
		body, err = readBounded(reply.Body, 8<<20)
		if err == nil {
			err = meter.JSON(body)
		}
		if err == nil {
			body, err = meter.PublicPayload(body)
		}
		if err == nil && prepared.Rules.ChatCompletions {
			_, err = meter.Receipt()
		}
		if err == nil && chat {
			var response apicompat.ResponsesResponse
			if _, err = meter.Receipt(); err == nil {
				err = json.Unmarshal(body, &response)
			}
			if err == nil {
				body, err = json.Marshal(apicompat.ResponsesToChatCompletions(&response, response.Model))
			}
		}
		if err == nil {
			c.Data(200, "application/json", body)
		}
	}
	if err != nil {
		return err
	}
	receipt, err := meter.Receipt()
	if err != nil {
		return err
	}
	job, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return h.store.Settle(job, prepared.ID, receipt)
}
func copyNativeEvents(w gin.ResponseWriter, body io.Reader, meter *clientbridge.Meter, chat *apicompat.ResponsesEventToChatState) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var lines, data []string
	size := 0
	// A client that stops reading ends delivery, never the read. Usage arrives
	// only with the terminal event, and the supplier bills the generation
	// whether or not anyone is still listening.
	gone := false
	send := func(text string) {
		if gone {
			return
		}
		if _, err := io.WriteString(w, text); err != nil {
			gone = true
			return
		}
		w.Flush()
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			size += len(line) + 1
			if size > 1<<20 {
				return errors.New("oversized event")
			}
			lines = append(lines, line)
			if v, ok := strings.CutPrefix(line, "data:"); ok {
				data = append(data, strings.TrimPrefix(v, " "))
			}
			continue
		}
		if len(data) > 0 {
			payload := []byte(strings.Join(data, "\n"))
			if err := meter.Event(payload); err != nil {
				return err
			}
			public, err := meter.PublicPayload(payload)
			if err != nil {
				return err
			}
			if public == nil {
				// An internal usage-only chat chunk is not a client delta.
				lines, data, size = nil, nil, 0
				continue
			}
			if !bytes.Equal(public, payload) {
				data = []string{string(public)}
				next := lines[:0]
				for _, l := range lines {
					if !strings.HasPrefix(l, "data:") {
						next = append(next, l)
					}
				}
				lines = append(next, "data: "+string(public))
			}
		}
		if chat != nil && len(data) > 0 && strings.Join(data, "\n") != "[DONE]" {
			var event apicompat.ResponsesStreamEvent
			if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &event); err != nil {
				return err
			}
			if event.Type == "response.completed" || event.Type == "response.incomplete" || event.Type == "response.done" {
				if _, err := meter.Receipt(); err != nil {
					return err
				}
			}
			for _, chunk := range apicompat.ResponsesEventToChatChunks(&event, chat) {
				msg, err := apicompat.ChatChunkToSSE(chunk)
				if err != nil {
					return err
				}
				send(msg)
			}
		} else if chat == nil && len(lines) > 0 {
			send(strings.Join(lines, "\n") + "\n\n")
		}
		lines = nil
		data = nil
		size = 0
	}
	if len(lines) > 0 {
		return io.ErrUnexpectedEOF
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if chat != nil {
		if !chat.Finalized {
			return io.ErrUnexpectedEOF
		}
		if _, err := meter.Receipt(); err != nil {
			return err
		}
		send("data: [DONE]\n\n")
	}
	return nil
}
