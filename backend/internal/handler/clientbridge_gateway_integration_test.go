//go:build integration

package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// A request that carries a device key is handed to the native gateway or ends
// here, with an error in the shape of its protocol. Nothing else serves it, so
// a handler without that gateway refuses every request it would have admitted.
func TestManagedGatewayRefusals(t *testing.T) {
	db := onebridgefixture.Database(t)
	ctx := context.Background()
	store, err := clientbridge.New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
	require.NoError(t, err)
	h := &ClientBridgeHandler{store: store, maxBody: 512}
	r := gin.New()
	reached := 0
	next := func(c *gin.Context) { reached++; c.Status(http.StatusTeapot) }
	paths := map[string]string{"claude_code": "/v1/messages", "codex_cli": "/v1/responses", "workbuddy": "/v1/chat/completions"}
	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/responses", "/v1/responses/compact", "/v1/chat/completions"} {
		r.POST(path, h.ManagedGateway, next)
	}
	r.GET("/v1/responses", h.ManagedGateway, next)
	call := func(method, target, body string, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		for i := 0; i < len(headers); i += 2 {
			req.Header.Add(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	const body = `{"model":"any","messages":[{"role":"user","content":"hi"}],"input":"hi","max_tokens":8}`
	refused := func(w *httptest.ResponseRecorder, target string, status int, reason string) {
		t.Helper()
		require.Equal(t, status, w.Code, "%s %s", target, w.Body.String())
		got := gjson.Parse(w.Body.String())
		require.Equal(t, reason, got.Get("error.reason").String(), target)
		if strings.HasPrefix(target, "/v1/messages") {
			require.Equal(t, "error", got.Get("type").String(), target)
			require.False(t, got.Get("error.code").Exists(), target)
			return
		}
		require.False(t, got.Get("type").Exists(), target)
		require.Equal(t, reason, got.Get("error.code").String(), target)
	}

	// A key that is not a device key is somebody else's to answer.
	require.Equal(t, http.StatusTeapot, call("POST", "/v1/messages", body, "x-api-key", "sk-other").Code)
	require.Equal(t, 1, reached)

	for i, tool := range []string{"claude_code", "codex_cli", "workbuddy"} {
		user := int64(i + 1)
		d, _, err := store.Bind(ctx, user, uuid.NewString(), clientbridge.DeviceBind{Installation: uuid.NewString(), Tool: tool})
		require.NoError(t, err)
		auth := []string{"Authorization", "Bearer " + d.Key}
		for other, target := range paths {
			if other == tool {
				refused(call("POST", target, body, auth...), target, 503, "service_unavailable")
				continue
			}
			// Each tool speaks one protocol.
			refused(call("POST", target, body, auth...), target, 403, "wrong_device_tool")
		}
		own := paths[tool]
		refused(call("POST", own+"?stream=true", body, auth...), own, 422, "unsupported_budget_profile")
		refused(call("POST", own, strings.Repeat(" ", 513), auth...), own, 413, "request_too_large")
		// A key is sent once, and is one the gateway issued.
		if tool == "claude_code" {
			refused(call("POST", own, body, "Authorization", "Bearer "+d.Key, "x-api-key", d.Key), own, 403, "invalid_device_key")
		}
		refused(call("POST", own, body, "Authorization", "Bearer ob_device_"+strings.Repeat("0", 43)), own, 403, "invalid_device_key")
		require.NoError(t, store.Revoke(ctx, user, d.ID))
		w := call("POST", own, body, auth...)
		require.Contains(t, []int{401, 403}, w.Code, tool)
	}

	// A general key stands for the tool of the path it is used on.
	general, _, err := store.IssueAPIKey(ctx, 1, uuid.NewString(), "Development")
	require.NoError(t, err)
	auth := []string{"Authorization", "Bearer " + general.Key}
	for _, target := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/responses", "/v1/responses/compact", "/v1/chat/completions"} {
		refused(call("POST", target, body, auth...), target, 503, "service_unavailable")
	}
	// Claude Code sends its key in x-api-key and one query parameter. The
	// other protocols take neither.
	refused(call("POST", "/v1/messages?beta=true", body, "x-api-key", general.Key), "/v1/messages", 503, "service_unavailable")
	refused(call("POST", "/v1/responses", body, "x-api-key", general.Key), "/v1/responses", 401, "invalid_device_key")
	refused(call("POST", "/v1/chat/completions", body, "x-api-key", general.Key), "/v1/chat/completions", 401, "invalid_device_key")
	refused(call("GET", "/v1/responses", "", auth...), "/v1/responses", 422, "unsupported_budget_profile")

	require.Equal(t, 1, reached)
	var held, holds int64
	require.NoError(t, db.QueryRow(`SELECT coalesce(sum(held_paid+held_grant),0),(SELECT count(*) FROM ob_reservations) FROM ob_wallets`).Scan(&held, &holds))
	require.Zero(t, held)
	require.Zero(t, holds)
}
