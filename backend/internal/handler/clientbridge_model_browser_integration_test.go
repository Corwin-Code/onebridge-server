//go:build integration

package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Serve the compiled Vue app and real operator endpoints on loopback. Only the
// account identity and unrelated shell services are fixtures. Each viewport
// uses its own disposable database schema and starts with an empty catalog.
func TestOperatorModelsBrowser(t *testing.T) {
	dist := os.Getenv("ONEBRIDGE_MODEL_E2E_DIST")
	if dist == "" {
		t.Skip("set ONEBRIDGE_MODEL_E2E_DIST to the offline Vue build")
	}
	require.FileExists(t, filepath.Join(dist, "index.html"))
	for _, width := range []string{"1440", "1280"} {
		t.Run(width, func(t *testing.T) {
			db := onebridgefixture.Database(t)
			store, err := clientbridge.New(db, "https://gateway.invalid", bytes.Repeat([]byte{1}, 32))
			require.NoError(t, err)
			_, err = db.Exec(`UPDATE users SET role='admin' WHERE id=1;
    INSERT INTO ob_console_operator(user_id) VALUES(1);
    INSERT INTO groups(id,platform) VALUES(2,'openai'),(3,'anthropic');
    INSERT INTO accounts(id,platform,credentials) VALUES
      (10,'openai','{"base_url":"https://first.invalid","api_key":"fixture"}'),
      (20,'openai','{"base_url":"https://backup.invalid","api_key":"fixture"}'),
      (30,'anthropic','{"base_url":"https://messages.invalid","api_key":"fixture"}');
    INSERT INTO account_groups VALUES(10,1),(20,2),(30,3)`)
			require.NoError(t, err)
			h := &ClientBridgeHandler{store: store}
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
			engine.GET("/api/v1/public/models", h.PublicModels)
			admin := engine.Group("/api/admin", session, middleware.AdminOnly(), h.OperatorOnly)
			admin.GET("/portal", h.OperatorView)
			admin.GET("/support/sessions", h.SupportInbox)
			h.RegisterModelAdmin(admin, func(c *gin.Context) { c.Next() })
			shell := http.FileServer(http.Dir(dist))
			engine.NoRoute(func(c *gin.Context) {
				if c.Request.URL.Path == "/admin/dashboard" {
					http.ServeFile(c.Writer, c.Request, filepath.Join(dist, "index.html"))
					return
				}
				shell.ServeHTTP(c.Writer, c.Request)
			})
			server := httptest.NewServer(engine)
			defer server.Close()
			cmd := exec.Command("node", "../../../deploy/onebridge-site/console-models-test.mjs", server.URL, width)
			output, err := cmd.CombinedOutput()
			t.Logf("%s", output)
			require.NoError(t, err)
			models, err := store.Models(context.Background())
			require.NoError(t, err)
			require.EqualValues(t, 5, models.Version)
			require.Equal(t, 1, models.Published)
			require.Empty(t, models.Pending)
			require.Len(t, models.Items, 1)
			require.Equal(t, "Example Rebuilt", models.Items[0].Name)
			require.Len(t, models.Items[0].Routes, 1)
			var count int
			require.NoError(t, db.QueryRow("SELECT count(*) FROM ob_catalog_publications").Scan(&count))
			require.Equal(t, 5, count)
		})
	}
}
