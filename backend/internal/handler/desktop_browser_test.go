//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const (
	signInMethods  = "/api/v1/client/auth/methods"
	signInStart    = "/api/v1/client/auth/oauth/start"
	signInExchange = "/api/v1/client/auth/oauth/exchange"
	signInApprove  = "/api/v1/client/auth/browser/approve"
	// The S256 pair of RFC 7636, appendix B.
	pkceVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	pkceChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
)

var humanSite = map[string]string{service.SettingKeyTurnstileEnabled: "true", service.SettingKeyTurnstileSecretKey: "fixture"}

// ask is a request that names the contract it was written for.
func (f *nativeFixture) ask(t *testing.T, path string, body any, contract string) *httptest.ResponseRecorder {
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
	r.Header.Set("OneBridge-Contract", contract)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, r)
	return rec
}

func refusal(t *testing.T, r *httptest.ResponseRecorder, status int) string {
	t.Helper()
	require.Equal(t, status, r.Code, r.Body.String())
	var body struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &body))
	return body.Reason
}

// browserSignIn starts a sign-in on a desktop and opens its ticket in a
// browser. It returns the request the approval page is given and the cookie
// that browser now holds.
func (f *nativeFixture) browserSignIn(t *testing.T, state string) (string, *http.Cookie) {
	t.Helper()
	start := gin.H{"provider": browserProvider, "redirect_uri": desktopRedirect, "state": state, "code_challenge_method": "S256", "code_challenge": pkceChallenge}
	started := testData(t, f.call(t, signInStart, start, nil), 200)
	ticket := started["authorize_path"].(string)
	opened := f.call(t, ticket, nil, nil)
	require.Equal(t, http.StatusFound, opened.Code, opened.Body.String())
	page, err := url.Parse(opened.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, desktopApprovalPage, page.Path)
	require.Empty(t, page.Host)
	require.Len(t, page.Query(), 1)
	request := page.Query().Get("request")
	require.Regexp(t, `^[A-Za-z0-9_-]{43}$`, request)
	cookies := opened.Result().Cookies()
	require.Len(t, cookies, 1)
	require.Equal(t, approvalCookie, cookies[0].Name)
	require.True(t, cookies[0].Secure && cookies[0].HttpOnly)
	require.Equal(t, http.SameSiteLaxMode, cookies[0].SameSite)
	// A ticket opens once.
	require.Equal(t, http.StatusUnauthorized, f.call(t, ticket, nil, nil).Code)
	return request, cookies[0]
}

func exchangeOf(callback, state string) gin.H {
	return gin.H{"code": callback, "state": state, "redirect_uri": desktopRedirect, "provider": browserProvider, "code_verifier": pkceVerifier}
}

func TestSignInUnderHumanVerification(t *testing.T) {
	f := newNativeFixtureWith(t, humanSite)
	// A released desktop is told what it always was: nothing of its own is left.
	require.Equal(t, map[string]any{"auth_contract_version": "0.1.0-draft.3", "email_code": false, "password": true, "oauth_providers": []any{},
		"invitation_required_for_registration": false}, testData(t, f.ask(t, signInMethods, nil, previousDeviceContract), 200))
	// The current contract says what there is instead.
	require.Equal(t, map[string]any{"auth_contract_version": deviceContract, "email_code": false, "verified_email_code": true, "browser_login": true, "password": false,
		"oauth_providers": []any{}, "invitation_required_for_registration": false}, testData(t, f.ask(t, signInMethods, nil, deviceContract), 200))

	const send, email = "/api/v1/client/auth/email/send", "person@example.test"
	// A native window has no proof to present and is sent to a browser.
	require.Equal(t, "browser_verification_required", refusal(t, f.call(t, send, gin.H{"email": email}, nil), 403))
	require.Equal(t, "verification_failed", refusal(t, f.call(t, send, gin.H{"email": email, "turnstile_token": "made-up"}, nil), 403))
	require.Equal(t, "verification_failed", refusal(t, f.call(t, send, gin.H{"email": email, "tencent_captcha_ticket": "ticket", "tencent_captcha_randstr": "rand"}, nil), 403))
	require.Equal(t, "auth_unavailable", refusal(t, f.call(t, send, gin.H{"email": email, "turnstile_token": "provider-down"}, nil), 503))
	require.Equal(t, 400, f.call(t, send, gin.H{"email": email, "captcha": humanProof}, nil).Code)
	require.Empty(t, f.mailed)
	// The web form presents one, and the code it is mailed signs in as before.
	id := testData(t, f.call(t, send, gin.H{"email": email, "turnstile_token": humanProof}, nil), 202)["challenge_id"]
	require.Regexp(t, `^[0-9]{6}$`, f.mailed[email])
	signedIn := testData(t, f.call(t, "/api/v1/client/auth/email/verify", gin.H{"email": email, "challenge_id": id, "code": f.mailed[email]}, nil), 200)
	require.NotEmpty(t, signedIn["access_token"])

	// A desktop cannot start GitHub or Google by itself. It can start the browser.
	start := gin.H{"provider": "github", "redirect_uri": desktopRedirect, "state": strings.Repeat("a", 43), "code_challenge_method": "S256", "code_challenge": pkceChallenge}
	require.Equal(t, "browser_verification_required", refusal(t, f.call(t, signInStart, start, nil), 403))
	exchange := exchangeOf(strings.Repeat("c", 43), strings.Repeat("a", 43))
	exchange["provider"] = "github"
	require.Equal(t, "browser_verification_required", refusal(t, f.call(t, signInExchange, exchange, nil), 403))
	start["provider"] = browserProvider
	require.Equal(t, 200, f.call(t, signInStart, start, nil).Code)
}

func TestSignInMethodsWithoutHumanVerification(t *testing.T) {
	f := newNativeFixture(t)
	providers := []any{"github", "google"}
	require.Equal(t, map[string]any{"auth_contract_version": "0.1.0-draft.3", "email_code": true, "password": true, "oauth_providers": providers,
		"invitation_required_for_registration": false}, testData(t, f.ask(t, signInMethods, nil, ""), 200))
	require.Equal(t, map[string]any{"auth_contract_version": deviceContract, "email_code": true, "verified_email_code": false, "browser_login": true, "password": true,
		"oauth_providers": providers, "invitation_required_for_registration": false}, testData(t, f.ask(t, signInMethods, nil, deviceContract), 200))
	// A proof nobody asked for is not checked.
	require.Equal(t, 202, f.call(t, "/api/v1/client/auth/email/send", gin.H{"email": "person@example.test", "turnstile_token": "made-up"}, nil).Code)
}

func TestDesktopBrowserSignIn(t *testing.T) {
	for name, site := range map[string]map[string]string{"open site": nil, "human verification": humanSite} {
		t.Run(name, func(t *testing.T) {
			f := newNativeFixtureWith(t, site)
			ctx := context.Background()
			owner, err := f.db.User.Create().SetEmail("owner@example.test").SetPasswordHash("unused").Save(ctx)
			require.NoError(t, err)
			state := strings.Repeat("a", 43)

			// Only a client of the current contract is told how long the whole sign-in may take.
			start := gin.H{"provider": browserProvider, "redirect_uri": desktopRedirect, "state": state, "code_challenge_method": "S256", "code_challenge": pkceChallenge}
			told := testData(t, f.ask(t, signInStart, start, deviceContract), 200)
			require.Equal(t, authflow.TransactionTTL.Seconds(), told["expires_in"])
			require.Equal(t, (authflow.TransactionTTL + authflow.ApprovalTTL + authflow.HandoffTTL).Seconds(), told["completes_in"])
			require.NotContains(t, testData(t, f.ask(t, signInStart, start, previousDeviceContract), 200), "completes_in")

			request, cookie := f.browserSignIn(t, state)
			allow := gin.H{"request": request, "allow": true}
			// Nobody is signed in to the site yet.
			require.Equal(t, http.StatusUnauthorized, f.call(t, signInApprove, allow, cookie).Code)
			f.bindingOwner = owner.ID
			// The link was passed on: this browser never opened the ticket, or opened another.
			require.Equal(t, "approval_browser_mismatch", refusal(t, f.call(t, signInApprove, allow, nil), 403))
			_, other := f.browserSignIn(t, strings.Repeat("b", 43))
			require.Equal(t, "approval_browser_mismatch", refusal(t, f.call(t, signInApprove, allow, other), 403))
			// An answer has to be given.
			require.Equal(t, 400, f.call(t, signInApprove, gin.H{"request": request}, cookie).Code)
			require.Equal(t, 400, f.call(t, signInApprove, gin.H{"request": "short", "allow": true}, cookie).Code)

			// The person may take longer than a ticket lives to sign in to the site.
			f.cache.FastForward(authflow.ApprovalTTL - time.Second)
			allowed := f.call(t, signInApprove, allow, cookie)
			back, err := url.Parse(testData(t, allowed, 200)["callback_url"].(string))
			require.NoError(t, err)
			require.Equal(t, desktopRedirect, back.Scheme+"://"+back.Host+back.Path)
			require.Empty(t, back.Fragment)
			require.Len(t, back.Query(), 2)
			require.Equal(t, state, back.Query().Get("state"))
			code := back.Query().Get("code")
			require.Regexp(t, `^[A-Za-z0-9_-]{43}$`, code)
			require.NotEqual(t, request, code)
			cleared := allowed.Result().Cookies()
			require.Len(t, cleared, 1)
			require.True(t, cleared[0].Name == approvalCookie && cleared[0].Value == "" && cleared[0].MaxAge < 0)
			// An approval is given once.
			require.Equal(t, "request_expired", refusal(t, f.call(t, signInApprove, allow, cookie), http.StatusGone))

			// Only the desktop that started holds the verifier, and it says what it started.
			exchange := exchangeOf(code, state)
			for field, value := range map[string]string{"code_verifier": strings.Repeat("x", 43), "state": strings.Repeat("b", 43), "redirect_uri": desktopRedirect + "/"} {
				wrong := exchangeOf(code, state)
				wrong[field] = value
				require.Equal(t, http.StatusUnauthorized, f.call(t, signInExchange, wrong, nil).Code, field)
			}
			if site == nil {
				wrong := exchangeOf(code, state)
				wrong["provider"] = "github"
				require.Equal(t, http.StatusUnauthorized, f.call(t, signInExchange, wrong, nil).Code)
			}
			data := testData(t, f.call(t, signInExchange, exchange, nil), 200)
			require.NotEmpty(t, data["access_token"])
			require.Nil(t, data["requires_2fa"])
			require.Equal(t, "owner@example.test", data["user"].(map[string]any)["email"])
			require.Equal(t, http.StatusUnauthorized, f.call(t, signInExchange, exchange, nil).Code)
			count, err := f.db.User.Query().Count(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, count)
		})
	}
}

func TestDesktopBrowserSignInIsAFirstFactor(t *testing.T) {
	f := newNativeFixtureWith(t, humanSite)
	ctx := context.Background()
	owner, err := f.db.User.Create().SetEmail("owner@example.test").SetPasswordHash("unused").Save(ctx)
	require.NoError(t, err)
	f.bindingOwner = owner.ID
	approved := func(state string) gin.H {
		request, cookie := f.browserSignIn(t, state)
		back, e := url.Parse(testData(t, f.call(t, signInApprove, gin.H{"request": request, "allow": true}, cookie), 200)["callback_url"].(string))
		require.NoError(t, e)
		return exchangeOf(back.Query().Get("code"), state)
	}

	// The account's second factor is still asked for on the desktop.
	_, err = owner.Update().SetTotpEnabled(true).Save(ctx)
	require.NoError(t, err)
	factor := testData(t, f.call(t, signInExchange, approved(strings.Repeat("a", 43)), nil), 200)
	require.Equal(t, true, factor["requires_2fa"])
	require.NotEmpty(t, factor["temp_token"])
	require.Nil(t, factor["access_token"])

	// An account that was switched off after it approved does not sign in.
	exchange := approved(strings.Repeat("b", 43))
	_, err = owner.Update().SetTotpEnabled(false).SetStatus(service.StatusDisabled).Save(ctx)
	require.NoError(t, err)
	refused := f.call(t, signInExchange, exchange, nil)
	require.Equal(t, http.StatusForbidden, refused.Code, refused.Body.String())
	require.NotContains(t, refused.Body.String(), "access_token")
	// The code is spent all the same.
	_, err = owner.Update().SetStatus(service.StatusActive).Save(ctx)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, f.call(t, signInExchange, exchange, nil).Code)
}

func TestDesktopBrowserSignInRefusedOrLeftWaiting(t *testing.T) {
	f := newNativeFixture(t)
	owner, err := f.db.User.Create().SetEmail("owner@example.test").SetPasswordHash("unused").Save(context.Background())
	require.NoError(t, err)
	f.bindingOwner = owner.ID
	state := strings.Repeat("a", 43)

	// A refusal goes back to the desktop as a provider's does, with nothing to exchange.
	request, cookie := f.browserSignIn(t, state)
	deny := gin.H{"request": request, "allow": false}
	back, err := url.Parse(testData(t, f.call(t, signInApprove, deny, cookie), 200)["callback_url"].(string))
	require.NoError(t, err)
	require.Equal(t, url.Values{"state": {state}, "error": {"access_denied"}}, back.Query())
	require.Equal(t, "request_expired", refusal(t, f.call(t, signInApprove, gin.H{"request": request, "allow": true}, cookie), http.StatusGone))

	// A request nobody answered in time is gone. So is the code of an approval nobody exchanged.
	request, cookie = f.browserSignIn(t, state)
	f.cache.FastForward(authflow.ApprovalTTL + time.Second)
	require.Equal(t, "request_expired", refusal(t, f.call(t, signInApprove, gin.H{"request": request, "allow": true}, cookie), http.StatusGone))
	request, cookie = f.browserSignIn(t, state)
	back, err = url.Parse(testData(t, f.call(t, signInApprove, gin.H{"request": request, "allow": true}, cookie), 200)["callback_url"].(string))
	require.NoError(t, err)
	f.cache.FastForward(authflow.HandoffTTL + time.Second)
	require.Equal(t, http.StatusUnauthorized, f.call(t, signInExchange, exchangeOf(back.Query().Get("code"), state), nil).Code)
}

func TestDesktopHandoffCarriesOneKindOfProof(t *testing.T) {
	start := desktopStart{Provider: browserProvider, Redirect: desktopRedirect, State: "fixture", Method: "S256", Challenge: pkceChallenge}
	in := desktopExchange{Provider: browserProvider, Redirect: desktopRedirect, State: "fixture", Verifier: pkceVerifier}
	verified := &service.EmailOAuthIdentityInput{EmailVerified: true}
	require.True(t, desktopTransaction{Start: start, Owner: 7}.matches(in))
	// Not yet approved, or carrying what a provider would have verified.
	require.False(t, desktopTransaction{Start: start}.matches(in))
	require.False(t, desktopTransaction{Start: start, Identity: verified}.matches(in))
	require.False(t, desktopTransaction{Start: start, Owner: 7, Identity: verified}.matches(in))
	// An approval is no identity for GitHub or Google, and theirs is no approval.
	start.Provider, in.Provider = "github", "github"
	require.False(t, desktopTransaction{Start: start, Owner: 7}.matches(in))
	require.False(t, desktopTransaction{Start: start, Owner: 7, Identity: verified}.matches(in))
	require.True(t, desktopTransaction{Start: start, Identity: verified}.matches(in))
}
