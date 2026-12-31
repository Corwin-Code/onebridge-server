//go:build integration

package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Serve the compiled Vue app and the real sign-up gift endpoints on loopback,
// and let a browser switch the gift on through the admin console. Only the
// account identity and unrelated shell services are fixtures.
func TestOperatorSignupGiftBrowser(t *testing.T) {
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
	admin.GET("/commerce/signup-gift", h.ShowSignupGift)
	admin.PUT("/commerce/signup-gift", h.SaveSignupGift)
	// What an account other than the operator reads on its first request.
	const newcomer = "/newcomer/summary"
	engine.GET(newcomer, func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 2})
	}, h.GiveSignupGift, h.Summary)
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
	output, err := exec.Command("node", "../../../deploy/onebridge-site/console-gift-test.mjs", server.URL).CombinedOutput()
	t.Logf("%s", output)
	require.NoError(t, err)
	// The browser switched the gift on with a budget, then took the budget away.
	var campaigns int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM ob_trial_campaigns").Scan(&campaigns))
	require.Equal(t, 1, campaigns)
	var signup, enabled, unlimited bool
	var amount int64
	require.NoError(t, db.QueryRow("SELECT signup,enabled,daily_budget_units IS NULL,grant_units FROM ob_trial_campaigns").Scan(&signup, &enabled, &unlimited, &amount))
	require.Equal(t, [3]bool{true, true, true}, [3]bool{signup, enabled, unlimited})
	require.Equal(t, clientbridge.SignupGiftUnits, amount)
	// An account that signs up now is credited on its first request.
	_, err = db.Exec("UPDATE users SET created_at=now() WHERE id=2")
	require.NoError(t, err)
	reply, err := http.Get(server.URL + newcomer)
	require.NoError(t, err)
	defer func() { _ = reply.Body.Close() }()
	body, err := io.ReadAll(reply.Body)
	require.NoError(t, err)
	require.Equal(t, "500000000", gjson.GetBytes(body, "data.available_units").String(), string(body))
}
