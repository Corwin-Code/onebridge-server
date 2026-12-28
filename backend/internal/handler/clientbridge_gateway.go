package handler

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/gin-gonic/gin"
)

func bridgeNativeError(c *gin.Context, err error) {
	status, reason := 503, "service_unavailable"
	var f *clientbridge.Fault
	if errors.As(err, &f) {
		status, reason = f.Status, f.Reason
	}
	switch reason {
	case "route_unavailable":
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

// ManagedGateway serves a request that carries a device key: it admits the
// request and hands it to the native gateway, which answers in the handlers
// that follow this one and charges the wallet after the response.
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
	// A count_tokens request is admitted by the same rules and costs nothing.
	counting := false
	switch path {
	case "/v1/messages":
		protocol = "messages"
	case "/v1/messages/count_tokens":
		protocol, counting = "messages", true
	case "/v1/chat/completions", "/v1/responses", "/responses", "/backend-api/codex/responses",
		"/v1/responses/compact", "/responses/compact", "/backend-api/codex/responses/compact":
		protocol = "responses"
	}
	if c.Request.Method != "POST" || protocol == "" || !managedQueryAllowed(protocol, c.Request.URL.RawQuery) {
		bridgeNativeError(c, &clientbridge.Fault{Status: 422, Reason: "unsupported_budget_profile"})
		return
	}
	if protocol == "responses" && c.GetHeader("x-api-key") != "" {
		bridgeNativeError(c, &clientbridge.Fault{Status: 401, Reason: "invalid_device_key"})
		return
	}
	identity, err := h.store.AuthenticateDevice(c.Request.Context(), key)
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
	// Each tool speaks one protocol: WorkBuddy the chat one, Claude Code
	// messages, Codex responses.
	if chat != (identity.Tool == "workbuddy") || (protocol == "messages") != (identity.Tool == "claude_code") {
		bridgeNativeError(c, &clientbridge.Fault{Status: 403, Reason: "wrong_device_tool"})
		return
	}
	raw, err := readBounded(c.Request.Body, h.maxBody)
	if err != nil {
		bridgeNativeError(c, &clientbridge.Fault{Status: 413, Reason: "request_too_large"})
		return
	}
	// The native gateway takes a chat completion as it is.
	if chat {
		protocol = "chat"
	}
	after, err := h.native.admit(c, h.store, identity, protocol, raw, counting)
	if err != nil {
		bridgeNativeError(c, err)
		return
	}
	native = true
	if after != nil {
		c.Next()
		after()
	}
}
