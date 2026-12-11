package handler

import (
	"crypto/subtle"
	"net/http"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const bindingStatePrefix = "obl."
const bindingCookie = "__Host-onebridge-link"
const accountPage = "/dashboard?tab=account"

func setBindingCookie(c *gin.Context, value string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: bindingCookie, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: age})
}

// A link requires the same signed-in account both before and after the provider callback.
func (h *AuthHandler) StartAccountBinding(c *gin.Context) {
	owner, ok := bridgeUser(c)
	if !ok {
		return
	}
	p := c.Param("provider")
	cfg, err := h.desktopProvider(c.Request.Context(), p)
	if err != nil {
		desktopError(c, 403, "provider_unavailable")
		return
	}
	browser, err := authflow.Nonce()
	if err != nil {
		desktopStoreError(c, err)
		return
	}
	txn := desktopTransaction{Owner: owner, Browser: browser, Start: desktopStart{Provider: p}}
	id, ok := h.saveDesktopTxn(c, "link-start", txn)
	if !ok {
		return
	}
	url, err := buildEmailOAuthAuthorizeURL(cfg, bindingStatePrefix+id)
	if err != nil {
		desktopStoreError(c, err)
		return
	}
	setBindingCookie(c, browser, int(authflow.TransactionTTL.Seconds()))
	c.Header("Cache-Control", "no-store")
	response.Success(c, gin.H{"authorize_url": url})
}

func (h *AuthHandler) accountBindingCallback(c *gin.Context, p string) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	if h.desktopAuth == nil {
		desktopError(c, 403, "provider_unavailable")
		return
	}
	q := c.Request.URL.Query()
	if len(q["state"]) != 1 || len(q["code"])+len(q["error"]) != 1 {
		desktopError(c, 400, "invalid_provider_callback")
		return
	}
	id := strings.TrimPrefix(q.Get("state"), bindingStatePrefix)
	txn, raw, ok := h.readDesktopTxn(c, "link-start", id)
	if !ok {
		return
	}
	browser, err := c.Cookie(bindingCookie)
	if err != nil || txn.Owner <= 0 || txn.Start.Provider != p || !validNativeNonce.MatchString(browser) || subtle.ConstantTimeCompare([]byte(browser), []byte(txn.Browser)) != 1 {
		desktopError(c, 400, "invalid_provider_callback")
		return
	}
	if !h.consumeDesktopTxn(c, "link-start", id, raw) {
		return
	}
	setBindingCookie(c, "", -1)
	if q.Get("code") == "" {
		c.Redirect(http.StatusSeeOther, accountPage+"&binding=cancelled")
		return
	}
	cfg, err := h.desktopProvider(c.Request.Context(), p)
	if err != nil {
		desktopError(c, 403, "provider_unavailable")
		return
	}
	profile, err := h.desktopAuth.verifiedProfile(c.Request.Context(), p, cfg, q.Get("code"))
	if err != nil || profile == nil || !profile.EmailVerified || profile.Subject == "" {
		desktopError(c, 403, "verified_identity_required")
		return
	}
	txn.Browser = ""
	txn.Identity = &service.EmailOAuthIdentityInput{ProviderType: p, ProviderKey: p, ProviderSubject: profile.Subject, Email: profile.Email, EmailVerified: true}
	receipt, ok := h.saveDesktopTxn(c, "link-complete", txn)
	if !ok {
		return
	}
	setBindingCookie(c, receipt, int(authflow.TransactionTTL.Seconds()))
	c.Redirect(http.StatusSeeOther, accountPage+"&binding=complete")
}

func (h *AuthHandler) CompleteAccountBinding(c *gin.Context) {
	owner, ok := bridgeUser(c)
	if !ok {
		return
	}
	if h.desktopAuth == nil || h.entClient() == nil {
		desktopError(c, 503, "provider_unavailable")
		return
	}
	id, _ := c.Cookie(bindingCookie)
	txn, raw, ok := h.readDesktopTxn(c, "link-complete", id)
	if !ok {
		return
	}
	if owner != txn.Owner || txn.Identity == nil || !txn.Identity.EmailVerified {
		desktopError(c, 403, "binding_account_mismatch")
		return
	}
	if !h.consumeDesktopTxn(c, "link-complete", id, raw) {
		return
	}
	setBindingCookie(c, "", -1)
	identity := txn.Identity
	session := dbent.PendingAuthSession{ProviderType: identity.ProviderType, ProviderKey: identity.ProviderKey, ProviderSubject: identity.ProviderSubject, UpstreamIdentityClaims: map[string]any{"email": identity.Email, "email_verified": true}}
	if err := applyPendingOAuthBinding(c.Request.Context(), h.entClient(), h.authService, h.userService, &session, nil, &owner, true, false); err != nil {
		respondPendingOAuthBindingApplyError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
