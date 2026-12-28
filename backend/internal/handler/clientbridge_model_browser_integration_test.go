//go:build integration

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// listRecorded gives the handler a native path that lists every model of the
// catalog and charges what the operator recorded with it. The page cannot
// point a model at a group yet, so an operator keeps the two in step by hand,
// and this stands in for that. The returned handler runs around each request
// of the model pages.
func (f *catalogFixture) listRecorded() gin.HandlerFunc {
	f.serve()
	f.h.native.prices = func(ctx context.Context, _ *service.Group, model string) (*service.ContextPricingSchedule, float64, error) {
		var in, read, out, write float64
		err := f.db.QueryRowContext(ctx, `SELECT input_price_cny,cache_read_price_cny,output_price_cny,cache_write_price_cny
          FROM public_pricing_catalog WHERE model_id=$1`, model).Scan(&in, &read, &out, &write)
		if err != nil {
			return nil, 0, err
		}
		in, read, out, write = in/1e6, read/1e6, out/1e6, write/1e6
		return &service.ContextPricingSchedule{Tiers: []service.ContextPricingTier{{Input: &in, CacheRead: &read, Output: &out, CacheWrite: &write}}}, 1, nil
	}
	list := func(c *gin.Context) {
		if _, err := f.db.ExecContext(c.Request.Context(), `INSERT INTO ob_native_routes(model_id,group_id)
          SELECT model_id,1 FROM public_pricing_catalog ON CONFLICT DO NOTHING`); err != nil {
			f.t.Error(err)
		}
	}
	return func(c *gin.Context) {
		list(c)
		c.Next()
		list(c)
	}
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
			listed := f.listRecorded()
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
			h.RegisterModelAdmin(admin, listed)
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
