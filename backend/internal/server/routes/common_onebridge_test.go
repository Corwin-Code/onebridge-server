//go:build unit

package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/drain"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Deliberately register the route with no database, wallet or model service.
//
// The drain flag is process-wide and cannot be cleared, and the upstream health
// test sets it. This file sorts before common_test.go so the healthy answer is
// what normally gets checked; if the order ever changes, the draining answer
// must still carry the no-store header.
func TestSurfaceHealth(t *testing.T) {
	r := gin.New()
	RegisterCommonRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	if drain.Draining() {
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.JSONEq(t, `{"status":"draining"}`, rec.Body.String())
		return
	}
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"status":"ok"}`, rec.Body.String())
}
