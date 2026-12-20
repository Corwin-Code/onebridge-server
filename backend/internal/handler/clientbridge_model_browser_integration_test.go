//go:build integration

package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Exercise a live six-model storefront and its rollback without reloading
// any window. The isolated database, wallet and group IDs belong to the test.
func TestModelCatalogWorkBuddyBrowser(t *testing.T) {
	dist := os.Getenv("ONEBRIDGE_MODEL_E2E_DIST")
	if dist == "" || os.Getenv("ONEBRIDGE_E2E_DESKTOP") == "" {
		t.Skip("set the offline Vue, website and desktop renderer directories")
	}
	f := workBuddyCatalog(t)
	replayChatMigration(t, f)
	shell := http.FileServer(http.Dir(dist))
	f.api.NoRoute(func(c *gin.Context) {
		if c.Request.URL.Path == "/dashboard" {
			http.ServeFile(c.Writer, c.Request, filepath.Join(dist, "index.html"))
			return
		}
		shell.ServeHTTP(c.Writer, c.Request)
	})
	server := httptest.NewServer(f.api)
	defer server.Close()
	defer server.CloseClientConnections()
	cmd := exec.Command("node", "../../../deploy/onebridge-site/workbuddy-catalog-test.mjs", server.URL)
	output, err := cmd.CombinedOutput()
	t.Logf("%s", output)
	require.NoError(t, err)
	require.EqualValues(t, 0, f.scalar("SELECT count(*) FROM ob_reservations"))
}

// Serve the compiled Vue app and real operator endpoints on loopback. Only the
// account identity and unrelated shell services are fixtures. Each viewport
// uses its own disposable database schema and starts with an empty catalog.
func TestOperatorModelsBrowser(t *testing.T) {
	dist := os.Getenv("ONEBRIDGE_MODEL_E2E_DIST")
	if dist == "" {
		t.Skip("set ONEBRIDGE_MODEL_E2E_DIST to the offline Vue build")
	}
	require.FileExists(t, filepath.Join(dist, "index.html"))
	widths := []string{"1440", "1280"}
	full := os.Getenv("ONEBRIDGE_E2E_DESKTOP") != ""
	if full {
		require.FileExists(t, filepath.Join(os.Getenv("ONEBRIDGE_E2E_DESKTOP"), "index.html"))
		require.FileExists(t, filepath.Join(os.Getenv("ONEBRIDGE_E2E_SITE"), "pricing.html"))
		widths = append(widths, "375")
	}
	for _, width := range widths {
		t.Run(width, func(t *testing.T) {
			f := newCatalogFixture(t)
			h, store, db := f.h, f.h.store, f.db
			_, err := db.Exec(`UPDATE users SET role='admin' WHERE id=1;
    INSERT INTO ob_console_operator(user_id) VALUES(1)`)
			require.NoError(t, err)
			h.http = nativeRoundTrip{send: func(req *http.Request) (*http.Response, error) {
				model := "mapped-1"
				if req.URL.Host == "backup.invalid" {
					model = "mapped-2"
				}
				return nativeReply("application/json", fmt.Sprintf(`{"id":"%s","object":"response","model":"%s","status":"completed","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":6}}`, uuid.NewString(), model), 200), nil
			}}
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
			if full {
				// Only the Go fixture owns the synthetic device credential.
				engine.POST("/v1/responses", func(c *gin.Context) {
					c.Request.Header.Set("Authorization", "Bearer "+f.key)
					h.ManagedGateway(c)
				})
			}
			admin := engine.Group("/api/admin", session, middleware.AdminOnly(), h.OperatorOnly)
			admin.GET("/portal", h.OperatorView)
			admin.GET("/support/sessions", h.SupportInbox)
			h.RegisterModelAdmin(admin, func(c *gin.Context) { c.Next() })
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
			cmd := exec.Command("node", "../../../deploy/onebridge-site/console-models-test.mjs", server.URL, width)
			output, err := cmd.CombinedOutput()
			t.Logf("%s", output)
			require.NoError(t, err)
			models, err := store.Models(context.Background())
			require.NoError(t, err)
			if full {
				require.EqualValues(t, 6, models.Version)
				require.Empty(t, models.Items)
				require.EqualValues(t, 3, f.scalar("SELECT count(*) FROM ob_wallet_entries WHERE kind='settle'"))
				for _, want := range []int64{13580, 14030, 9950} {
					require.EqualValues(t, 1, f.scalar("SELECT count(*) FROM ob_reservations WHERE state='settled' AND captured_units=$1", want))
				}
				require.EqualValues(t, 0, f.scalar("SELECT held_grant+held_paid FROM ob_wallets WHERE user_id=1"))
				t.Log("settled units 13580, 14030, 9950; no extra charges or holds")
				return
			}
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
