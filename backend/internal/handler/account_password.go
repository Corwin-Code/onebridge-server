package handler

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// An account opened by a code, or by GitHub or Google, holds a random password
// nobody knows, and nothing records whether its owner chose one since. So the
// console has one way to set or change it: the signed-in account proves its
// mailbox again with a code, and is asked for no old password.

// accountMailbox is the mailbox a code for the signed-in account goes to.
func (h *AuthHandler) accountMailbox(c *gin.Context) (int64, string, bool) {
	owner, ok := bridgeUser(c)
	if !ok || !h.desktopReady(c) {
		return 0, "", false
	}
	user, err := h.userService.GetByID(c.Request.Context(), owner)
	if err != nil {
		desktopError(c, 503, "auth_unavailable")
		return 0, "", false
	}
	email, ok := desktopMailbox(user.Email)
	if !ok {
		desktopError(c, 503, "email_unavailable")
		return 0, "", false
	}
	return owner, email, true
}

// SendAccountPasswordCode mails the code that confirms a new password. The
// account is signed in already, so it is asked for no human verification.
func (h *AuthHandler) SendAccountPasswordCode(c *gin.Context) {
	_, email, ok := h.accountMailbox(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if !h.desktopAuth.mailReady(ctx) {
		desktopError(c, 503, "email_unavailable")
		return
	}
	id, code, err := h.desktopAuth.store.IssueEmailFor(ctx, authflow.PasswordChange, email, service.NormalizeEmailForAliasDedup(email), ip.GetTrustedClientIP(c))
	if err != nil {
		desktopStoreError(c, err)
		return
	}
	if err = h.desktopAuth.deliverPassword(ctx, email, code, c.GetHeader("Accept-Language")); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = h.desktopAuth.store.CancelEmailFor(cleanup, authflow.PasswordChange, email, id)
		desktopError(c, 503, "email_unavailable")
		return
	}
	response.Accepted(c, gin.H{"challenge_id": id, "expires_in": int(authflow.TransactionTTL.Seconds()), "resend_after_seconds": authflow.CooldownSeconds})
}

// SetAccountPassword ends every session of the account, because its sign-in
// tokens are bound to the password, and signs the page that asked back in.
func (h *AuthHandler) SetAccountPassword(c *gin.Context) {
	owner, email, ok := h.accountMailbox(c)
	if !ok {
		return
	}
	var in struct {
		Challenge string `json:"challenge_id"`
		Code      string `json:"code"`
		Password  string `json:"new_password"`
	}
	if !decodeBridge(c, &in, false) {
		return
	}
	if !validNativeNonce.MatchString(in.Challenge) || !validEmailCode.MatchString(in.Code) {
		desktopError(c, 400, "invalid_request")
		return
	}
	// A password that cannot be taken costs the code none of its tries.
	if !service.ValidNewPassword(in.Password) {
		desktopError(c, 400, "invalid_password")
		return
	}
	ctx := c.Request.Context()
	if err := h.desktopAuth.store.VerifyEmailFor(ctx, authflow.PasswordChange, email, in.Challenge, in.Code); err != nil {
		// The account is signed in. A wrong code is not a reason for its page to sign in again.
		if errors.Is(err, authflow.ErrInvalid) {
			desktopError(c, 422, "invalid_or_expired_code")
			return
		}
		desktopStoreError(c, err)
		return
	}
	user, err := h.authService.SetVerifiedPassword(ctx, owner, in.Password)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// The owner of the mailbox chose this password: wrong guesses at the old one no longer count.
	_ = h.desktopAuth.store.ForgetPasswordMisses(ctx, email)
	h.respondWithTokenPair(c, user)
}

// passwordMailbox is how a mailbox is counted, however the form spelled it.
func passwordMailbox(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// passwordPaused answers a password sign-in for a mailbox that waits after too
// many wrong passwords, and reports whether it did. Another address is no way
// around it, as it is around the limit of requests an address may make.
func (h *AuthHandler) passwordPaused(c *gin.Context, email string) bool {
	if h.desktopAuth == nil {
		return false
	}
	left, err := h.desktopAuth.store.PasswordPaused(c.Request.Context(), passwordMailbox(email))
	if err != nil || left == 0 {
		// While the store is away the limit in front of this route refuses the request.
		return false
	}
	c.Header("Retry-After", strconv.FormatInt(left, 10))
	response.ErrorFrom(c, infraerrors.TooManyRequests("PASSWORD_LOGIN_PAUSED", "too many wrong passwords, try again later or sign in with an email code"))
	return true
}

// passwordTried counts a wrong password. With no error it forgets the count
// and the pause: the right password was given, or a new one was chosen.
func (h *AuthHandler) passwordTried(c *gin.Context, email string, err error) {
	if h.desktopAuth == nil {
		return
	}
	switch {
	case err == nil:
		_ = h.desktopAuth.store.ForgetPasswordMisses(c.Request.Context(), passwordMailbox(email))
	case errors.Is(err, service.ErrInvalidCredentials):
		_ = h.desktopAuth.store.MissPassword(c.Request.Context(), passwordMailbox(email))
	}
}
