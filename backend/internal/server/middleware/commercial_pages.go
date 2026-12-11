package middleware

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
)

// Browser document navigation carries no bearer header. Serve the commercial shell
// first; the Vue guard resolves native destinations only after an operator capability check.
// JSON endpoints independently enforce the same operator through authenticated middleware.
func CommercialPageEntry() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Next()
			return
		}
		p := strings.ToLower(path.Clean(c.Request.URL.Path))
		if !nativeDocument(p) {
			c.Next()
			return
		}
		target := "/dashboard"
		if p == "/profile" || p == "/settings/account" || p == "/account/security" || p == "/user/profile" || p == "/settings/profile" || p == "/settings/connections" || p == "/account/settings" {
			target += "?tab=account"
		} else if p == "/onebridge" {
			target += "?tab=ledger"
		} else {
			target += "?operations=" + url.QueryEscape(c.Request.URL.RequestURI())
		}
		c.Header("Cache-Control", "private, no-store")
		c.Redirect(http.StatusFound, target)
		c.Abort()
	}
}

func nativeDocument(p string) bool {
	if strings.HasPrefix(p, "/admin/") {
		return p != "/admin/dashboard"
	}
	for _, parent := range []string{"/custom/", "/payment/"} {
		if strings.HasPrefix(p, parent) {
			return true
		}
	}
	switch p {
	case "/keys", "/usage", "/redeem", "/affiliate", "/available-channels", "/subscriptions", "/purchase", "/orders", "/batch-image", "/docs/batch-image",
		"/model-plaza", "/monitor", "/key-usage", "/settings/mcp", "/profile", "/user/profile", "/settings/profile", "/settings/connections", "/settings/account", "/account/security", "/account/settings", "/onebridge":
		return true
	}
	return false
}
