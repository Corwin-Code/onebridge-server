//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const nativeOrigin = "https://gateway.example.test"

type nativeFixture struct {
	handler *AuthHandler
	router  *gin.Engine
	db      *dbent.Client
	cache   *miniredis.Miniredis
	mailed  map[string]string
	// passwordMailed holds the codes that confirm a new password.
	passwordMailed map[string]string
	resets         service.EmailCache
	mailLocale     string
	bindingOwner   int64
}

func newNativeFixture(t *testing.T) *nativeFixture { return newNativeFixtureWith(t, nil) }

// humanProof is the one proof of human verification the fixture's provider accepts.
const humanProof = "human-fixture"

func newNativeFixtureWith(t *testing.T, site map[string]string) *nativeFixture {
	t.Helper()
	cfg := map[string]string{
		service.SettingKeyGitHubOAuthEnabled: "true", service.SettingKeyGitHubOAuthClientID: "fixture", service.SettingKeyGitHubOAuthClientSecret: "fixture", service.SettingKeyGitHubOAuthRedirectURL: nativeOrigin + "/api/v1/auth/oauth/github/callback",
		service.SettingKeyGoogleOAuthEnabled: "true", service.SettingKeyGoogleOAuthClientID: "fixture", service.SettingKeyGoogleOAuthClientSecret: "fixture", service.SettingKeyGoogleOAuthRedirectURL: nativeOrigin + "/api/v1/auth/oauth/google/callback",
		service.SettingKeyTotpEnabled: "true",
	}
	for key, value := range site {
		cfg[key] = value
	}
	cache, server := testutil.NewTestRedis(t)
	// Password reset links are kept where the gateway keeps them, so that a test can follow one.
	resets := repository.NewEmailCache(cache)
	h, db := newOAuthPendingFlowTestHandlerWithDependencies(t, oauthPendingFlowTestHandlerOptions{settingValues: cfg, totpCache: &oauthPendingFlowTotpCacheStub{}, emailCache: resets})
	f := &nativeFixture{router: gin.New(), db: db, cache: server, mailed: map[string]string{}, passwordMailed: map[string]string{}, handler: h, resets: resets}
	h.desktopAuth = &desktopLogin{origin: nativeOrigin, store: authflow.New(cache, []byte("test-key")), mailReady: func(context.Context) bool { return true },
		deliver: func(_ context.Context, email, code, locale string) error {
			f.mailed[email] = code
			f.mailLocale = locale
			return nil
		},
		deliverPassword: func(_ context.Context, email, code, locale string) error {
			f.passwordMailed[email] = code
			f.mailLocale = locale
			return nil
		},
		verifiedProfile: func(_ context.Context, provider string, _ config.EmailOAuthProviderConfig, code string) (*emailOAuthProfile, error) {
			require.Equal(t, "provider-fixture", code)
			return &emailOAuthProfile{Subject: provider + "-user", Email: provider + "@example.test", EmailVerified: true, Username: provider}, nil
		},
		human: func(_ context.Context, proof service.CaptchaProof, _ string) error {
			switch proof.TurnstileToken {
			case humanProof:
				return nil
			case "provider-down":
				return service.ErrTurnstileNotConfigured
			}
			return service.ErrTurnstileVerificationFailed
		}}
	auth := f.router.Group("/api/v1/client/auth")
	auth.GET("/methods", h.DesktopMethods)
	auth.POST("/email/send", h.DesktopEmailSend)
	auth.POST("/email/verify", h.DesktopEmailVerify)
	auth.POST("/oauth/start", h.DesktopOAuthStart)
	auth.GET("/oauth/authorize", h.DesktopOAuthAuthorize)
	auth.POST("/oauth/exchange", h.DesktopOAuthExchange)
	f.router.GET("/api/v1/auth/oauth/github/callback", h.GitHubOAuthCallback)
	f.router.GET("/api/v1/auth/oauth/google/callback", h.GoogleOAuthCallback)
	signedIn := func(c *gin.Context) {
		if f.bindingOwner > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: f.bindingOwner})
		}
		c.Next()
	}
	f.router.POST("/api/v1/client/auth/browser/approve", signedIn, h.ApproveDesktopLogin)
	bindings := f.router.Group("/api/v1/client/account/bindings", signedIn)
	bindings.POST("/:provider/start", h.StartAccountBinding)
	bindings.POST("/complete", h.CompleteAccountBinding)
	f.router.POST("/api/v1/client/account/password/code", signedIn, h.SendAccountPasswordCode)
	f.router.PUT("/api/v1/client/account/password", signedIn, h.SetAccountPassword)
	f.router.POST("/api/v1/auth/login", h.Login)
	f.router.POST("/api/v1/auth/reset-password", h.ResetPassword)
	return f
}

// resetLink stands in for the mail of a password reset: it keeps a fresh token
// the way the mailer does and returns the query that the mailed link carries.
func (f *nativeFixture) resetLink(email string) (url.Values, error) {
	token, err := authflow.Nonce()
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(token))
	err = f.resets.SetPasswordResetToken(context.Background(), email,
		&service.PasswordResetTokenData{Token: hex.EncodeToString(sum[:]), CreatedAt: time.Now()}, 30*time.Minute)
	return url.Values{"email": {email}, "token": {token}}, err
}

func TestConsoleAccountBinding(t *testing.T) {
	for _, provider := range []string{"github", "google"} {
		t.Run(provider, func(t *testing.T) {
			f := newNativeFixture(t)
			ctx := context.Background()
			user, err := f.db.User.Create().SetEmail("owner@example.test").SetPasswordHash("unused").Save(ctx)
			require.NoError(t, err)
			f.bindingOwner = user.ID
			start := f.call(t, "/api/v1/client/account/bindings/"+provider+"/start", gin.H{}, nil)
			authorize, err := url.Parse(testData(t, start, 200)["authorize_url"].(string))
			require.NoError(t, err)
			cookies := start.Result().Cookies()
			require.Len(t, cookies, 1)
			require.True(t, cookies[0].Secure && cookies[0].HttpOnly)
			callback := f.call(t, "/api/v1/auth/oauth/"+provider+"/callback?code=provider-fixture&state="+url.QueryEscape(authorize.Query().Get("state")), nil, cookies[0])
			require.Equal(t, http.StatusSeeOther, callback.Code)
			require.Equal(t, accountPage+"&binding=complete", callback.Header().Get("Location"))
			var handoff *http.Cookie
			for _, c := range callback.Result().Cookies() {
				if c.Name == bindingCookie && c.Value != "" {
					handoff = c
				}
			}
			require.NotNil(t, handoff)
			complete := "/api/v1/client/account/bindings/complete"
			f.bindingOwner = user.ID + 1
			require.Equal(t, http.StatusForbidden, f.call(t, complete, gin.H{}, handoff).Code)
			f.bindingOwner = user.ID
			require.Equal(t, http.StatusNoContent, f.call(t, complete, gin.H{}, handoff).Code)
			identity, err := f.db.AuthIdentity.Query().Only(ctx)
			require.NoError(t, err)
			require.Equal(t, user.ID, identity.UserID)
			require.Equal(t, provider, identity.ProviderType)
			require.NotEqual(t, http.StatusNoContent, f.call(t, complete, gin.H{}, handoff).Code)
		})
	}
}
func (f *nativeFixture) call(t *testing.T, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	method := http.MethodGet
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		require.NoError(t, err)
		method = http.MethodPost
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, r)
	return rec
}
func testData(t *testing.T, r *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	require.Equal(t, status, r.Code, r.Body.String())
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &envelope))
	return envelope.Data
}
func TestDesktopEmailRequestLanguage(t *testing.T) {
	f := newNativeFixture(t)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/client/auth/email/send", strings.NewReader(`{"email":"local@example.test"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept-Language", "en-US,zh;q=0.5")
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, r)
	data := testData(t, rec, http.StatusAccepted)
	require.Equal(t, "en-US,zh;q=0.5", f.mailLocale)
	require.Equal(t, authflow.TransactionTTL.Seconds(), data["expires_in"])
}

func TestDesktopEmailAccountAndOptionalTOTP(t *testing.T) {
	f := newNativeFixture(t)
	methods := testData(t, f.call(t, "/api/v1/client/auth/methods", nil, nil), 200)
	require.Equal(t, true, methods["email_code"])
	require.Equal(t, "0.1.0-draft.3", methods["auth_contract_version"])
	email := "new@example.test"
	send := gin.H{"email": email}
	id := testData(t, f.call(t, "/api/v1/client/auth/email/send", send, nil), 202)["challenge_id"]
	require.Regexp(t, `^[0-9]{6}$`, f.mailed[email])
	verify := gin.H{"email": email, "challenge_id": id, "code": f.mailed[email]}
	data := testData(t, f.call(t, "/api/v1/client/auth/email/verify", verify, nil), 200)
	require.NotEmpty(t, data["access_token"])
	require.Nil(t, data["requires_2fa"])
	require.Equal(t, 401, f.call(t, "/api/v1/client/auth/email/verify", verify, nil).Code)
	user, e := f.db.User.Query().Only(context.Background())
	require.NoError(t, e)
	_, e = user.Update().SetTotpEnabled(true).Save(context.Background())
	require.NoError(t, e)
	f.cache.FastForward(time.Minute)
	verify["challenge_id"] = testData(t, f.call(t, "/api/v1/client/auth/email/send", send, nil), 202)["challenge_id"]
	verify["code"] = f.mailed[email]
	factor := testData(t, f.call(t, "/api/v1/client/auth/email/verify", verify, nil), 200)
	require.Equal(t, true, factor["requires_2fa"])
	require.NotEmpty(t, factor["temp_token"])
	require.Nil(t, factor["access_token"])
	count, e := f.db.User.Query().Count(context.Background())
	require.NoError(t, e)
	require.Equal(t, 1, count)
}
func TestDesktopBrowserHandoff(t *testing.T) {
	for _, provider := range []string{"github", "google"} {
		t.Run(provider, func(t *testing.T) {
			f := newNativeFixture(t)
			state := strings.Repeat("a", 43)
			const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
			req := gin.H{"provider": provider, "redirect_uri": desktopRedirect, "state": state, "code_challenge_method": "S256", "code_challenge": "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}
			start := testData(t, f.call(t, "/api/v1/client/auth/oauth/start", req, nil), 200)
			browser := f.call(t, start["authorize_path"].(string), nil, nil)
			require.Equal(t, 302, browser.Code, browser.Body.String())
			authorized, e := url.Parse(browser.Header().Get("Location"))
			require.NoError(t, e)
			providerState := authorized.Query().Get("state")
			require.NotEqual(t, state, providerState)
			require.Equal(t, nativeOrigin+"/api/v1/auth/oauth/"+provider+"/callback", authorized.Query().Get("redirect_uri"))
			cookies := browser.Result().Cookies()
			require.Len(t, cookies, 1)
			require.True(t, cookies[0].Secure && cookies[0].HttpOnly)
			callback := "/api/v1/auth/oauth/" + provider + "/callback?code=provider-fixture&state=" + providerState
			require.Equal(t, 400, f.call(t, callback, nil, nil).Code)
			back := f.call(t, callback, nil, cookies[0])
			require.Equal(t, 302, back.Code, back.Body.String())
			u, e := url.Parse(back.Header().Get("Location"))
			require.NoError(t, e)
			require.Equal(t, desktopRedirect, u.Scheme+"://"+u.Host+u.Path)
			require.Empty(t, u.Fragment)
			require.Len(t, u.Query(), 2)
			require.Equal(t, state, u.Query().Get("state"))
			require.NotEqual(t, "provider-fixture", u.Query().Get("code"))
			exchange := gin.H{"code": u.Query().Get("code"), "state": state, "redirect_uri": desktopRedirect, "provider": provider, "code_verifier": strings.Repeat("x", 43)}
			require.Equal(t, 401, f.call(t, "/api/v1/client/auth/oauth/exchange", exchange, nil).Code)
			exchange["code_verifier"] = verifier
			data := testData(t, f.call(t, "/api/v1/client/auth/oauth/exchange", exchange, nil), 200)
			require.NotEmpty(t, data["access_token"])
			require.Nil(t, data["requires_2fa"])
			require.Equal(t, 401, f.call(t, "/api/v1/client/auth/oauth/exchange", exchange, nil).Code)
		})
	}
}
