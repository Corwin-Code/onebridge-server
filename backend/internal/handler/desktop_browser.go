package handler

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// A desktop can sign in through the browser instead of in its own window. It
// starts as it does for GitHub or Google, naming this provider, and opens the
// ticket in the system browser. There the person signs in to the site by
// whatever the site offers, human verification included, and approves the
// desktop. The approval comes back to the desktop as a one-time code on its
// deep link, which only the desktop that started can exchange: the code is
// bound to its PKCE challenge.
//
// This is what is left to a desktop while the site asks for a human
// verification, and it works the same without one.
const browserProvider = "browser"

// The page of the site that asks the signed-in account for its approval.
const desktopApprovalPage = "/auth/desktop"

// The cookie that ties an approval to the browser the ticket was opened in.
// It is apart from the one of the GitHub and Google sign-in, so that neither
// overwrites the other.
const approvalCookie = "__Host-onebridge-approve"

func setApprovalCookie(c *gin.Context, value string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: approvalCookie, Value: value, Path: "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// desktopBrowserAuthorize takes the browser from the ticket to the approval
// page. The request it names there is of no use outside this browser.
func (h *AuthHandler) desktopBrowserAuthorize(c *gin.Context, id string, t desktopTransaction, raw []byte) {
	if !h.consumeDesktopTxn(c, "launch", id, raw) {
		return
	}
	var err error
	if t.Browser, err = authflow.Nonce(); err != nil {
		desktopStoreError(c, err)
		return
	}
	request, ok := h.saveDesktopTxn(c, "approval", t)
	if !ok {
		return
	}
	setApprovalCookie(c, t.Browser, int(authflow.ApprovalTTL.Seconds()))
	c.Redirect(http.StatusFound, desktopApprovalPage+"?"+url.Values{"request": {request}}.Encode())
}

// ApproveDesktopLogin is the answer of the signed-in account to a desktop that
// asks to sign in as it. It answers with the deep link to send the browser to:
// with a one-time code when the account allows it, and with the same refusal
// a provider gives when it does not.
//
// A request that is gone is not answered with 401. To the web client that
// status means its own session has ended.
func (h *AuthHandler) ApproveDesktopLogin(c *gin.Context) {
	c.Header("Referrer-Policy", "no-referrer")
	owner, ok := bridgeUser(c)
	if !ok {
		return
	}
	if h.desktopAuth == nil {
		desktopError(c, 503, "auth_unavailable")
		return
	}
	var in struct {
		Request string `json:"request"`
		Allow   *bool  `json:"allow"`
	}
	if !decodeBridge(c, &in, false) {
		return
	}
	if !validNativeNonce.MatchString(in.Request) || in.Allow == nil {
		desktopError(c, 400, "invalid_request")
		return
	}
	ctx := c.Request.Context()
	gone := func(err error) {
		if errors.Is(err, authflow.ErrInvalid) {
			desktopError(c, http.StatusGone, "request_expired")
			return
		}
		desktopStoreError(c, err)
	}
	raw, err := h.desktopAuth.store.Read(ctx, "approval", in.Request)
	if err != nil {
		gone(err)
		return
	}
	var t desktopTransaction
	if err = json.Unmarshal(raw, &t); err != nil {
		desktopStoreError(c, err)
		return
	}
	// The browser that opened the ticket holds the cookie. A link passed on to
	// another browser, or to another person, approves nothing.
	cookie, err := c.Cookie(approvalCookie)
	if err != nil || t.Start.Provider != browserProvider || !validNativeNonce.MatchString(cookie) ||
		subtle.ConstantTimeCompare([]byte(t.Browser), []byte(cookie)) != 1 {
		desktopError(c, 403, "approval_browser_mismatch")
		return
	}
	if err = h.desktopAuth.store.Consume(ctx, "approval", in.Request, raw); err != nil {
		gone(err)
		return
	}
	setApprovalCookie(c, "", -1)
	callback := url.Values{"state": {t.Start.State}}
	if !*in.Allow {
		callback.Set("error", "access_denied")
		response.Success(c, gin.H{"callback_url": desktopRedirect + "?" + callback.Encode()})
		return
	}
	t.Browser = ""
	t.Owner = owner
	handoff, ok := h.saveDesktopTxn(c, "handoff", t)
	if !ok {
		return
	}
	callback.Set("code", handoff)
	response.Success(c, gin.H{"callback_url": desktopRedirect + "?" + callback.Encode()})
}

// desktopBrowserExchange signs the desktop in as the account that approved it.
// The account is read again and goes through what every first factor goes
// through: its state, backend mode, and its second factor when it has one.
func (h *AuthHandler) desktopBrowserExchange(c *gin.Context, id string, t desktopTransaction, raw []byte) {
	if h.userService == nil {
		desktopError(c, 503, "auth_unavailable")
		return
	}
	if !h.consumeDesktopTxn(c, "handoff", id, raw) {
		return
	}
	user, err := h.userService.GetByID(c.Request.Context(), t.Owner)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.finishLogin(c, user)
}
