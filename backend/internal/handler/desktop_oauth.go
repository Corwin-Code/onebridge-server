package handler

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const desktopRedirect = "onebridge://auth/callback"
const desktopStatePrefix = "obd."
const desktopCookie = "__Host-onebridge-auth"

var validVerifier = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

type desktopStart struct {
	Provider  string `json:"provider"`
	Redirect  string `json:"redirect_uri"`
	State     string `json:"state"`
	Challenge string `json:"code_challenge"`
	Method    string `json:"code_challenge_method"`
}
type desktopTransaction struct {
	Owner    int64 `json:",omitempty"`
	Start    desktopStart
	Browser  string                           `json:",omitempty"`
	Identity *service.EmailOAuthIdentityInput `json:",omitempty"`
}

func (h *AuthHandler) desktopProvider(ctx context.Context, p string) (config.EmailOAuthProviderConfig, error) {
	if p != "github" && p != "google" {
		return config.EmailOAuthProviderConfig{}, authflow.ErrInvalid
	}
	cfg, err := h.getEmailOAuthConfig(ctx, p)
	if err != nil {
		return cfg, err
	}
	if h.desktopAuth == nil || cfg.RedirectURL != h.desktopAuth.origin+"/api/v1/auth/oauth/"+p+"/callback" ||
		!strings.HasPrefix(cfg.AuthorizeURL, "https://") || !strings.HasPrefix(cfg.TokenURL, "https://") ||
		!strings.HasPrefix(cfg.UserInfoURL, "https://") || (p == "github" && !strings.HasPrefix(cfg.EmailsURL, "https://")) {
		return cfg, authflow.ErrInvalid
	}
	return cfg, nil
}
func (h *AuthHandler) saveDesktopTxn(c *gin.Context, stage string, t desktopTransaction) (string, bool) {
	id, err := authflow.Nonce()
	if err != nil {
		desktopStoreError(c, err)
		return "", false
	}
	bytes, err := json.Marshal(t)
	if err != nil {
		desktopStoreError(c, err)
		return "", false
	}
	ttl := authflow.TransactionTTL
	switch stage {
	case "handoff":
		ttl = authflow.HandoffTTL
	case "approval":
		ttl = authflow.ApprovalTTL
	}
	if err = h.desktopAuth.store.Put(c.Request.Context(), stage, id, bytes, ttl); err != nil {
		desktopStoreError(c, err)
		return "", false
	}
	return id, true
}
func (h *AuthHandler) readDesktopTxn(c *gin.Context, stage, id string) (desktopTransaction, []byte, bool) {
	var t desktopTransaction
	if !validNativeNonce.MatchString(id) {
		desktopError(c, 400, "invalid_request")
		return t, nil, false
	}
	b, err := h.desktopAuth.store.Read(c.Request.Context(), stage, id)
	if err != nil {
		desktopStoreError(c, err)
		return t, nil, false
	}
	if err = json.Unmarshal(b, &t); err != nil {
		desktopStoreError(c, err)
		return t, nil, false
	}
	return t, b, true
}
func (h *AuthHandler) consumeDesktopTxn(c *gin.Context, stage, id string, b []byte) bool {
	if err := h.desktopAuth.store.Consume(c.Request.Context(), stage, id, b); err != nil {
		desktopStoreError(c, err)
		return false
	}
	return true
}
func (h *AuthHandler) DesktopOAuthStart(c *gin.Context) {
	if !h.desktopReady(c) {
		return
	}
	var in desktopStart
	if !decodeBridge(c, &in, false) {
		return
	}
	if in.Redirect != desktopRedirect || in.Method != "S256" || !validNativeNonce.MatchString(in.Challenge) || !validNativeNonce.MatchString(in.State) ||
		(in.Provider != "github" && in.Provider != "google" && in.Provider != browserProvider) {
		desktopError(c, 400, "invalid_request")
		return
	}
	// The stages still ahead of a sign-in, each with its own lifetime.
	completes := authflow.TransactionTTL + authflow.ApprovalTTL + authflow.HandoffTTL
	if in.Provider != browserProvider {
		if !h.unattendedPermitted(c) {
			return
		}
		if _, err := h.desktopProvider(c.Request.Context(), in.Provider); err != nil {
			desktopError(c, 403, "provider_unavailable")
			return
		}
		completes = 2*authflow.TransactionTTL + authflow.HandoffTTL
	}
	id, ok := h.saveDesktopTxn(c, "launch", desktopTransaction{Start: in})
	if !ok {
		return
	}
	started := gin.H{"authorize_path": "/api/v1/client/auth/oauth/authorize?ticket=" + id, "expires_in": int(authflow.TransactionTTL.Seconds())}
	// expires_in is how long the ticket can be opened in a browser. A client of
	// the current contract is also told how long the whole sign-in may take.
	if c.GetHeader("OneBridge-Contract") == deviceContract {
		started["completes_in"] = int(completes.Seconds())
	}
	response.Success(c, started)
}
func desktopBrowserCookie(c *gin.Context, value string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: desktopCookie, Value: value, Path: "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}
func (h *AuthHandler) DesktopOAuthAuthorize(c *gin.Context) {
	if !h.desktopReady(c) {
		return
	}
	id := c.Query("ticket")
	if len(c.Request.URL.Query()["ticket"]) != 1 {
		desktopError(c, 400, "invalid_request")
		return
	}
	t, b, ok := h.readDesktopTxn(c, "launch", id)
	if !ok {
		return
	}
	if t.Start.Provider == browserProvider {
		h.desktopBrowserAuthorize(c, id, t, b)
		return
	}
	if !h.unattendedPermitted(c) {
		return
	}
	cfg, err := h.desktopProvider(c.Request.Context(), t.Start.Provider)
	if err != nil {
		desktopError(c, 403, "provider_unavailable")
		return
	}
	if !h.consumeDesktopTxn(c, "launch", id, b) {
		return
	}
	t.Browser, err = authflow.Nonce()
	if err != nil {
		desktopStoreError(c, err)
		return
	}
	state, ok := h.saveDesktopTxn(c, "browser", t)
	if !ok {
		return
	}
	uri, err := buildEmailOAuthAuthorizeURL(cfg, desktopStatePrefix+state)
	if err != nil {
		desktopStoreError(c, err)
		return
	}
	desktopBrowserCookie(c, t.Browser, int(authflow.TransactionTTL.Seconds()))
	c.Redirect(http.StatusFound, uri)
}
func (h *AuthHandler) desktopOAuthCallback(c *gin.Context, provider string) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	if !h.desktopReady(c) || !h.unattendedPermitted(c) {
		return
	}
	q := c.Request.URL.Query()
	if len(q["state"]) != 1 || (len(q["code"])+len(q["error"]) != 1) {
		desktopError(c, 400, "invalid_provider_callback")
		return
	}
	id := strings.TrimPrefix(q.Get("state"), desktopStatePrefix)
	t, b, ok := h.readDesktopTxn(c, "browser", id)
	if !ok {
		return
	}
	cookie, err := c.Cookie(desktopCookie)
	if err != nil || t.Start.Provider != provider || !validNativeNonce.MatchString(cookie) || subtle.ConstantTimeCompare([]byte(t.Browser), []byte(cookie)) != 1 {
		desktopError(c, 400, "invalid_provider_callback")
		return
	}
	if !h.consumeDesktopTxn(c, "browser", id, b) {
		return
	}
	desktopBrowserCookie(c, "", -1)
	callback := url.Values{"state": {t.Start.State}}
	if q.Get("error") == "access_denied" {
		callback.Set("error", "access_denied")
		c.Redirect(http.StatusFound, desktopRedirect+"?"+callback.Encode())
		return
	}
	if q.Get("code") == "" {
		desktopError(c, 400, "provider_authorization_failed")
		return
	}
	cfg, err := h.desktopProvider(c.Request.Context(), provider)
	if err != nil {
		desktopError(c, 403, "provider_unavailable")
		return
	}
	profile, err := h.desktopAuth.verifiedProfile(c.Request.Context(), provider, cfg, q.Get("code"))
	if err != nil || profile == nil || !profile.EmailVerified || profile.Subject == "" {
		desktopError(c, 403, "verified_identity_required")
		return
	}
	t.Browser = ""
	t.Identity = &service.EmailOAuthIdentityInput{ProviderType: provider, ProviderKey: provider, ProviderSubject: profile.Subject, Email: profile.Email, EmailVerified: true, Username: profile.Username, DisplayName: profile.DisplayName}
	handoff, ok := h.saveDesktopTxn(c, "handoff", t)
	if !ok {
		return
	}
	callback.Set("code", handoff)
	c.Redirect(http.StatusFound, desktopRedirect+"?"+callback.Encode())
}

func verifiedDesktopProfile(ctx context.Context, provider string, cfg config.EmailOAuthProviderConfig, code string) (*emailOAuthProfile, error) {
	token, err := exchangeEmailOAuthCode(ctx, cfg, code)
	if err != nil {
		return nil, err
	}
	return fetchEmailOAuthProfile(ctx, provider, cfg, token)
}

type desktopExchange struct {
	Provider   string `json:"provider"`
	Redirect   string `json:"redirect_uri"`
	State      string `json:"state"`
	Code       string `json:"code"`
	Verifier   string `json:"code_verifier"`
	Invitation string `json:"invitation_code"`
}

func (t desktopTransaction) matches(in desktopExchange) bool {
	// A handoff carries the identity a provider verified, or the account that
	// approved the sign-in in a browser. It never carries both.
	verified := t.Start.Provider != browserProvider && t.Owner == 0 && t.Identity != nil && t.Identity.EmailVerified
	approved := t.Start.Provider == browserProvider && t.Owner > 0 && t.Identity == nil
	if (!verified && !approved) || in.Redirect != desktopRedirect || t.Start.Provider != in.Provider ||
		t.Start.Redirect != in.Redirect || t.Start.State != in.State || t.Start.Method != "S256" || !validVerifier.MatchString(in.Verifier) {
		return false
	}
	digest := sha256.Sum256([]byte(in.Verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	return subtle.ConstantTimeCompare([]byte(challenge), []byte(t.Start.Challenge)) == 1
}
func (h *AuthHandler) DesktopOAuthExchange(c *gin.Context) {
	if !h.desktopReady(c) {
		return
	}
	var in desktopExchange
	if !decodeBridge(c, &in, false) {
		return
	}
	if !validNativeNonce.MatchString(in.State) || len(in.Invitation) > 128 {
		desktopError(c, 400, "invalid_request")
		return
	}
	if in.Provider != browserProvider && !h.unattendedPermitted(c) {
		return
	}
	t, b, ok := h.readDesktopTxn(c, "handoff", in.Code)
	if !ok {
		return
	}
	if !t.matches(in) {
		desktopStoreError(c, authflow.ErrInvalid)
		return
	}
	if in.Provider == browserProvider {
		h.desktopBrowserExchange(c, in.Code, t, b)
		return
	}
	ctx := c.Request.Context()
	if _, err := h.desktopProvider(ctx, in.Provider); err != nil {
		desktopError(c, 403, "provider_unavailable")
		return
	}
	if h.isBackendModeEnabled(ctx) {
		fresh, err := h.emailOAuthShouldCreatePendingRegistration(ctx, *t.Identity)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if fresh {
			response.ErrorFrom(c, h.ensureBackendModeAllowsNewUserLogin(ctx))
			return
		}
	}
	if !h.consumeDesktopTxn(c, "handoff", in.Code, b) {
		return
	}
	user, err := h.authService.ResolveVerifiedEmailOAuth(ctx, *t.Identity, in.Invitation, "", "")
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.finishLogin(c, user)
}
