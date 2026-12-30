//go:build integration

package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Serve the compiled Vue app and the real top-up bonus endpoints on loopback,
// and let a browser set the bonus through the admin console. Only the account
// identity and unrelated shell services are fixtures.
func TestOperatorTopupBonusBrowser(t *testing.T) {
	dist := os.Getenv("ONEBRIDGE_MODEL_E2E_DIST")
	if dist == "" {
		t.Skip("set ONEBRIDGE_MODEL_E2E_DIST to the offline Vue build")
	}
	require.FileExists(t, filepath.Join(dist, "index.html"))
	f := newCatalogFixture(t)
	h, db := f.h, f.db
	_, err := db.Exec(`UPDATE users SET role='admin' WHERE id=1;
    INSERT INTO ob_console_operator(user_id) VALUES(1)`)
	require.NoError(t, err)
	engine := gin.New()
	session := func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer offline-operator" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Set(string(middleware.ContextKeyUserRole), "admin")
	}
	engine.GET("/api/v1/client/session/capabilities", session, h.PortalCapabilities)
	engine.GET(publicModels, h.PublicModels)
	engine.GET(publicModels+"/events", h.PublicModelEvents)
	admin := engine.Group("/api/admin", session, middleware.AdminOnly(), h.OperatorOnly)
	admin.GET("/portal", h.OperatorView)
	admin.GET("/support/sessions", h.SupportInbox)
	admin.POST("/commerce/codes/search", h.SearchConsoleCodes)
	admin.GET("/commerce/topup-offers", h.ListTopupOffers)
	admin.PUT("/commerce/topup-offers", h.SaveTopupBonus)
	shell := http.FileServer(http.Dir(dist))
	engine.NoRoute(func(c *gin.Context) {
		if c.Request.URL.Path == "/admin/dashboard" || c.Request.URL.Path == "/dashboard" {
			http.ServeFile(c.Writer, c.Request, filepath.Join(dist, "index.html"))
			return
		}
		shell.ServeHTTP(c.Writer, c.Request)
	})
	server := httptest.NewServer(engine)
	defer server.Close()
	output, err := exec.Command("node", "../../../deploy/onebridge-site/console-bonus-test.mjs", server.URL).CombinedOutput()
	t.Logf("%s", output)
	require.NoError(t, err)
	// The browser gave every tier a tenth, then took the smallest one's away.
	rows, err := db.Query("SELECT id,grant_units FROM ob_products WHERE enabled ORDER BY amount_fen")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var grants []int64
	for rows.Next() {
		var id string
		var grant int64
		require.NoError(t, rows.Scan(&id, &grant))
		grants = append(grants, grant)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int64{0, 500000000, 1000000000, 2000000000, 5000000000, 10000000000}, grants)
}
