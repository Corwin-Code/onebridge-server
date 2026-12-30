//go:build unit

package handler

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"net/http/httptest"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Serve the compiled Vue app on loopback with the gateway's own sign-in,
// password and reset handlers behind its own session check, and let a browser
// walk them. The mailer, the clock, the public settings and the account data
// that the console draws around its password row are fixtures.
func TestAccountPasswordBrowser(t *testing.T) {
	dist := os.Getenv("ONEBRIDGE_MODEL_E2E_DIST")
	if dist == "" {
		t.Skip("set ONEBRIDGE_MODEL_E2E_DIST to the offline Vue build")
	}
	require.FileExists(t, filepath.Join(dist, "index.html"))
	f := newNativeFixtureWith(t, map[string]string{service.SettingKeyEmailVerifyEnabled: "true", service.SettingKeyPasswordResetEnabled: "true"})
	h := f.handler
	engine := gin.New()
	signedIn := gin.HandlerFunc(middleware.NewJWTAuthMiddleware(h.authService, h.userService, h.settingSvc, nil))
	v1 := engine.Group("/api/v1")
	v1.GET("/client/auth/methods", h.DesktopMethods)
	v1.POST("/client/auth/email/send", h.DesktopEmailSend)
	v1.POST("/client/auth/email/verify", h.DesktopEmailVerify)
	v1.POST("/auth/login", h.Login)
	v1.POST("/auth/reset-password", h.ResetPassword)
	v1.GET("/auth/me", signedIn, h.GetCurrentUser)
	v1.POST("/client/account/password/code", signedIn, h.SendAccountPasswordCode)
	v1.PUT("/client/account/password", signedIn, h.SetAccountPassword)
	// The gateway hands the reset mail to a queue this fixture does not run.
	// It answers the same whether or not the mailbox has an account.
	v1.POST("/auth/forgot-password", func(c *gin.Context) {
		var asked ForgotPasswordRequest
		if err := c.ShouldBindJSON(&asked); err != nil {
			response.BadRequest(c, "Invalid request: "+err.Error())
			return
		}
		response.Success(c, ForgotPasswordResponse{Message: "queued"})
	})
	// The mailbox: the last code of each kind and the link of a reset mail.
	engine.GET("/fixture/mail", func(c *gin.Context) {
		to := c.Query("to")
		link, err := f.resetLink(to)
		if err != nil {
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		c.JSON(http.StatusOK, gin.H{"sign_in": f.mailed[to], "password": f.passwordMailed[to], "reset": "/reset-password?" + link.Encode()})
	})
	// The clock: the minute between two mails of a kind passes at once.
	engine.POST("/fixture/minute", func(c *gin.Context) {
		f.cache.FastForward(time.Minute)
		c.Status(http.StatusNoContent)
	})
	shell := http.FileServer(http.Dir(dist))
	engine.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/fixture/") {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		if _, err := os.Stat(filepath.Join(dist, filepath.FromSlash(path))); err != nil || path == "/" {
			http.ServeFile(c.Writer, c.Request, filepath.Join(dist, "index.html"))
			return
		}
		shell.ServeHTTP(c.Writer, c.Request)
	})
	server := httptest.NewServer(engine)
	defer server.Close()
	output, err := exec.Command("node", "../../../deploy/onebridge-site/account-password-test.mjs", server.URL).CombinedOutput()
	t.Logf("%s", output)
	require.NoError(t, err)
	// The browser left the account with the password of the reset link.
	_, _, err = h.authService.Login(context.Background(), "owner@example.test", "reset to this one")
	require.NoError(t, err)
	_, _, err = h.authService.Login(context.Background(), "owner@example.test", "correct horse battery")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
}
