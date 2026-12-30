//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func (f *nativeFixture) put(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPut, path, strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, r)
	return rec
}

func reason(t *testing.T, r *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &body), r.Body.String())
	return body.Reason
}

// An account that was opened by a code holds a password nobody knows. Its
// owner sets one in the console after a second code, and signs in with it.
func TestAccountPasswordIsSetAfterAMailedCode(t *testing.T) {
	f := newNativeFixture(t)
	ctx := context.Background()
	const email, codePath, setPath = "owner@example.test", "/api/v1/client/account/password/code", "/api/v1/client/account/password"
	const chosen = "correct horse"
	signIn := gin.H{"email": email}
	signIn["challenge_id"] = testData(t, f.call(t, "/api/v1/client/auth/email/send", signIn, nil), 202)["challenge_id"]
	signIn["code"] = f.mailed[email]
	testData(t, f.call(t, "/api/v1/client/auth/email/verify", signIn, nil), 200)
	user, err := f.db.User.Query().Only(ctx)
	require.NoError(t, err)
	opened := user.PasswordHash
	login := func(password string) *httptest.ResponseRecorder {
		return f.call(t, "/api/v1/auth/login", gin.H{"email": email, "password": password}, nil)
	}
	require.Equal(t, 401, login(chosen).Code)

	// Nobody is signed in.
	require.Equal(t, 401, f.call(t, codePath, gin.H{}, nil).Code)
	require.Equal(t, 401, f.put(t, setPath, gin.H{}).Code)
	f.bindingOwner = user.ID

	// The mailbox was just sent a sign-in code. That does not keep its owner
	// waiting for this one; asking for it twice within a minute does.
	sent := testData(t, f.call(t, codePath, gin.H{}, nil), 202)
	require.Equal(t, authflow.TransactionTTL.Seconds(), sent["expires_in"])
	waiting := f.call(t, codePath, gin.H{}, nil)
	require.Equal(t, 429, waiting.Code)
	require.NotEmpty(t, waiting.Header().Get("Retry-After"))
	code := f.passwordMailed[email]
	require.Regexp(t, `^[0-9]{6}$`, code)
	set := func(code, password string) *httptest.ResponseRecorder {
		return f.put(t, setPath, gin.H{"challenge_id": sent["challenge_id"], "code": code, "new_password": password})
	}

	// The code is no sign-in, and a sign-in code confirms no password.
	require.Equal(t, 401, f.call(t, "/api/v1/client/auth/email/verify", gin.H{"email": email, "challenge_id": sent["challenge_id"], "code": code}, nil).Code)
	require.Equal(t, 422, f.put(t, setPath, gin.H{"challenge_id": signIn["challenge_id"], "code": signIn["code"], "new_password": chosen}).Code)

	// A password that cannot be taken costs the code none of its five tries.
	for _, refused := range []string{"", "seven77", strings.Repeat("x", 73)} {
		for range 6 {
			tried := set(code, refused)
			require.Equal(t, 400, tried.Code, refused)
			require.Equal(t, "invalid_password", reason(t, tried))
		}
	}
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	mistaken := set(wrong, chosen)
	require.Equal(t, 422, mistaken.Code)
	require.Equal(t, "invalid_or_expired_code", reason(t, mistaken))
	unchanged, err := f.db.User.Get(ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, opened, unchanged.PasswordHash)

	// Eight characters, counted as a person counts them.
	data := testData(t, set(code, "八个字的密码很长"), 200)
	require.NotEmpty(t, data["access_token"])
	require.NotEmpty(t, data["refresh_token"])
	require.Equal(t, 422, set(code, chosen).Code)
	testData(t, login("八个字的密码很长"), 200)
	require.Equal(t, 401, login(chosen).Code)

	// Changing it takes another code and asks for no old password.
	f.cache.FastForward(time.Minute)
	sent = testData(t, f.call(t, codePath, gin.H{}, nil), 202)
	testData(t, set(f.passwordMailed[email], chosen), 200)
	testData(t, login(chosen), 200)
	require.Equal(t, 401, login("八个字的密码很长").Code)

	// Another account cannot spend the code.
	other, err := f.db.User.Create().SetEmail("other@example.test").SetPasswordHash("unused").Save(ctx)
	require.NoError(t, err)
	f.cache.FastForward(time.Minute)
	sent = testData(t, f.call(t, codePath, gin.H{}, nil), 202)
	f.bindingOwner = other.ID
	require.Equal(t, 422, set(f.passwordMailed[email], "another one").Code)
	testData(t, login(chosen), 200)
}

func TestAccountPasswordCodeIsNotKeptWhenTheMailFails(t *testing.T) {
	f := newNativeFixture(t)
	user, err := f.db.User.Create().SetEmail("owner@example.test").SetPasswordHash("unused").Save(context.Background())
	require.NoError(t, err)
	f.bindingOwner = user.ID
	h := f.handler
	deliver := h.desktopAuth.deliverPassword
	h.desktopAuth.deliverPassword = func(context.Context, string, string, string) error { return service.ErrServiceUnavailable }
	failed := f.call(t, "/api/v1/client/account/password/code", gin.H{}, nil)
	require.Equal(t, 503, failed.Code)
	require.Equal(t, "email_unavailable", reason(t, failed))
	for _, key := range f.cache.Keys() {
		require.NotContains(t, key, ":email:")
	}
	h.desktopAuth.deliverPassword = deliver
	h.desktopAuth.mailReady = func(context.Context) bool { return false }
	require.Equal(t, 503, f.call(t, "/api/v1/client/account/password/code", gin.H{}, nil).Code)
}

// Ten wrong passwords for one mailbox pause its password sign-in, from
// whatever address they came. A code sent to the mailbox still signs in.
func TestPasswordSignInPausesAfterWrongPasswords(t *testing.T) {
	f := newNativeFixture(t)
	ctx := context.Background()
	const email, password = "owner@example.test", "correct horse"
	var owner service.User
	require.NoError(t, owner.SetPassword(password))
	_, err := f.db.User.Create().SetEmail(email).SetPasswordHash(owner.PasswordHash).Save(ctx)
	require.NoError(t, err)
	login := func(who, password string) *httptest.ResponseRecorder {
		return f.call(t, "/api/v1/auth/login", gin.H{"email": who, "password": password}, nil)
	}
	miss := func(who string, times int) {
		t.Helper()
		for range times {
			tried := login(who, "a wrong guess")
			require.Equal(t, 401, tried.Code)
			require.Equal(t, "INVALID_CREDENTIALS", reason(t, tried))
		}
	}
	miss(email, authflow.PasswordMisses-1)
	// The right password in between starts the count again.
	testData(t, login(email, password), 200)
	miss(email, authflow.PasswordMisses-1)
	testData(t, login(email, password), 200)

	// However the mailbox is spelled, it is one mailbox.
	miss("Owner@Example.Test", 1)
	miss(email, authflow.PasswordMisses-1)
	paused := login(email, password)
	require.Equal(t, 429, paused.Code)
	require.Equal(t, "PASSWORD_LOGIN_PAUSED", reason(t, paused))
	require.Equal(t, strconv.Itoa(int(authflow.PasswordPause.Seconds())), paused.Header().Get("Retry-After"))
	require.Equal(t, 429, login(email, "a wrong guess").Code)

	// Another mailbox is not held up, and this one still takes a code.
	require.Equal(t, 401, login("other@example.test", password).Code)
	send := gin.H{"email": email}
	send["challenge_id"] = testData(t, f.call(t, "/api/v1/client/auth/email/send", send, nil), 202)["challenge_id"]
	send["code"] = f.mailed[email]
	require.NotEmpty(t, testData(t, f.call(t, "/api/v1/client/auth/email/verify", send, nil), 200)["access_token"])

	f.cache.FastForward(authflow.PasswordPause - time.Second)
	require.Equal(t, 429, login(email, password).Code)
	f.cache.FastForward(time.Second)
	testData(t, login(email, password), 200)

	// A mailbox without an account answers the same way, so the pause tells nothing about who has one.
	miss("nobody@example.test", authflow.PasswordMisses)
	require.Equal(t, 429, login("nobody@example.test", password).Code)
}

// Linking a GitHub, Google or other third-party sign-in to an account that
// exists takes the password of that account. It counts as sign-in does, or it
// would be a way to keep guessing.
func TestLinkingByPasswordCountsTowardsThePause(t *testing.T) {
	f := newNativeFixture(t)
	ctx := context.Background()
	const email, password = "owner@example.test", "correct horse"
	var owner service.User
	require.NoError(t, owner.SetPassword(password))
	user, err := f.db.User.Create().SetEmail(email).SetPasswordHash(owner.PasswordHash).Save(ctx)
	require.NoError(t, err)
	pending, err := f.db.PendingAuthSession.Create().SetSessionToken("link-session").SetBrowserSessionKey("link-browser").
		SetIntent("adopt_existing_user_by_email").SetProviderType("oidc").SetProviderKey("https://issuer.example.test").SetProviderSubject("subject").
		SetTargetUserID(user.ID).SetResolvedEmail(email).SetExpiresAt(time.Now().UTC().Add(10 * time.Minute)).Save(ctx)
	require.NoError(t, err)
	f.router.POST("/api/v1/auth/oauth/pending/bind-login", f.handler.BindPendingOAuthLogin)
	link := func(password string) *httptest.ResponseRecorder {
		raw, err := json.Marshal(gin.H{"email": email, "password": password})
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/bind-login", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue("link-session")})
		r.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("link-browser")})
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, r)
		return rec
	}
	login := func(password string) *httptest.ResponseRecorder {
		return f.call(t, "/api/v1/auth/login", gin.H{"email": email, "password": password}, nil)
	}
	// Wrong passwords from either door add up to one count.
	for range authflow.PasswordMisses - 1 {
		tried := link("a wrong guess")
		require.Equal(t, 401, tried.Code)
		require.Equal(t, "INVALID_CREDENTIALS", reason(t, tried))
	}
	require.Equal(t, 401, login("a wrong guess").Code)
	for _, paused := range []*httptest.ResponseRecorder{link(password), login(password)} {
		require.Equal(t, 429, paused.Code)
		require.Equal(t, "PASSWORD_LOGIN_PAUSED", reason(t, paused))
		require.NotEmpty(t, paused.Header().Get("Retry-After"))
	}
	// The refusals spent nothing: the link is still there to finish after the pause.
	kept, err := f.db.PendingAuthSession.Get(ctx, pending.ID)
	require.NoError(t, err)
	require.Nil(t, kept.ConsumedAt)
	f.cache.FastForward(authflow.PasswordPause)
	require.NotEqual(t, 429, link(password).Code)
	testData(t, login(password), 200)
}

// The owner of a paused mailbox who chooses a new password signs in with it at once.
func TestChoosingAPasswordEndsThePause(t *testing.T) {
	f := newNativeFixture(t)
	ctx := context.Background()
	const email = "owner@example.test"
	user, err := f.db.User.Create().SetEmail(email).SetPasswordHash("unused").Save(ctx)
	require.NoError(t, err)
	login := func(password string) *httptest.ResponseRecorder {
		return f.call(t, "/api/v1/auth/login", gin.H{"email": email, "password": password}, nil)
	}
	for range authflow.PasswordMisses {
		require.Equal(t, 401, login("a wrong guess").Code)
	}
	require.Equal(t, 429, login("a wrong guess").Code)
	f.bindingOwner = user.ID
	sent := testData(t, f.call(t, "/api/v1/client/account/password/code", gin.H{}, nil), 202)
	testData(t, f.put(t, "/api/v1/client/account/password", gin.H{"challenge_id": sent["challenge_id"], "code": f.passwordMailed[email], "new_password": "correct horse"}), 200)
	testData(t, login("correct horse"), 200)
}

// The link of a password reset mail sets a password of eight characters or
// more, once, and ends the pause of the mailbox like the console does.
func TestPasswordResetLinkEndsThePause(t *testing.T) {
	f := newNativeFixtureWith(t, map[string]string{service.SettingKeyEmailVerifyEnabled: "true", service.SettingKeyPasswordResetEnabled: "true"})
	const email = "owner@example.test"
	_, err := f.db.User.Create().SetEmail(email).SetPasswordHash("unused").Save(context.Background())
	require.NoError(t, err)
	login := func(password string) *httptest.ResponseRecorder {
		return f.call(t, "/api/v1/auth/login", gin.H{"email": email, "password": password}, nil)
	}
	reset := func(link url.Values, password string) *httptest.ResponseRecorder {
		return f.call(t, "/api/v1/auth/reset-password", gin.H{"email": link.Get("email"), "token": link.Get("token"), "new_password": password}, nil)
	}
	for range authflow.PasswordMisses {
		require.Equal(t, 401, login("a wrong guess").Code)
	}
	require.Equal(t, 429, login("a wrong guess").Code)

	link, err := f.resetLink(email)
	require.NoError(t, err)
	require.Equal(t, 400, reset(link, "seven77").Code)
	require.Equal(t, 400, reset(url.Values{"email": {email}, "token": {"not the mailed one"}}, "correct horse").Code)
	// Neither refusal spent the link or lifted the pause.
	require.Equal(t, 429, login("correct horse").Code)
	testData(t, reset(link, "correct horse"), 200)
	testData(t, login("correct horse"), 200)
	require.Equal(t, 400, reset(link, "another one").Code)
	require.Equal(t, 401, login("another one").Code)
}
