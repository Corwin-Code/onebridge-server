package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type desktopLogin struct {
	store     *authflow.Store
	origin    string
	mailReady func(context.Context) bool
	deliver   func(context.Context, string, string, string) error
	// deliverPassword mails the code that confirms a new password.
	deliverPassword func(context.Context, string, string, string) error
	verifiedProfile func(context.Context, string, config.EmailOAuthProviderConfig, string) (*emailOAuthProfile, error)
	// human checks the proof of human verification a request carries, with
	// the provider the site has switched on.
	human func(context.Context, service.CaptchaProof, string) error
}

func (h *AuthHandler) AttachDesktopLogin(makeStore func([]byte) *authflow.Store) {
	if h.bridge == nil || makeStore == nil || h.cfg == nil || h.authService == nil {
		return
	}
	key, err := base64.StdEncoding.DecodeString(h.cfg.OneBridge.BindingReplayKey)
	if err == nil && len(key) == 32 {
		h.desktopAuth = &desktopLogin{store: makeStore(key), origin: h.bridge.origin, mailReady: h.authService.LoginEmailAvailable, deliver: h.authService.SendDesktopLoginEmail, deliverPassword: h.authService.SendPasswordCodeEmail, verifiedProfile: verifiedDesktopProfile, human: h.authService.VerifyCaptcha}
	}
}

var validNativeNonce = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
var validEmailCode = regexp.MustCompile(`^[0-9]{6}$`)

func desktopError(c *gin.Context, status int, reason string) {
	c.JSON(status, gin.H{"code": status, "message": strings.ReplaceAll(reason, "_", " "), "reason": reason})
}
func desktopStoreError(c *gin.Context, err error) {
	var limited *authflow.Limited
	switch {
	case errors.As(err, &limited):
		c.Header("Retry-After", strconv.FormatInt(limited.After, 10))
		desktopError(c, 429, "rate_limited")
	case errors.Is(err, authflow.ErrInvalid):
		desktopError(c, 401, "invalid_or_expired_proof")
	default:
		desktopError(c, 503, "auth_unavailable")
	}
}
func (h *AuthHandler) desktopReady(c *gin.Context) bool {
	if h.desktopAuth == nil || h.settingSvc == nil || h.authService == nil {
		desktopError(c, 503, "auth_unavailable")
		return false
	}
	return true
}

// humanVerification reports whether the site asks for an interactive human
// verification. Only a page of the site can show one, so with it switched on
// a native window has no first factor of its own left: the web form presents
// the proof when it asks for an email code, and a desktop signs in through
// the browser.
func (h *AuthHandler) humanVerification(ctx context.Context) (bool, error) {
	policy, err := h.settingSvc.GetCaptchaProviderConfig(ctx)
	return policy.TurnstileEnabled || policy.Tencent.Enabled || policy.Aliyun.Enabled, err
}

// unattendedPermitted guards the sign-in a native window starts by itself with
// GitHub or Google. It is refused while the site asks for human verification.
func (h *AuthHandler) unattendedPermitted(c *gin.Context) bool {
	human, err := h.humanVerification(c.Request.Context())
	if err != nil {
		desktopError(c, 503, "auth_unavailable")
		return false
	}
	if human {
		desktopError(c, 403, "browser_verification_required")
		return false
	}
	return true
}

// authContract is what the sign-in endpoints told every client before they
// had more to say. A client that asks for the current contract is told more.
const authContract = "0.1.0-draft.3"

func (h *AuthHandler) DesktopMethods(c *gin.Context) {
	if !h.desktopReady(c) {
		return
	}
	ctx := c.Request.Context()
	human, err := h.humanVerification(ctx)
	if err != nil {
		desktopError(c, 503, "auth_unavailable")
		return
	}
	providers := []string{}
	if !human {
		for _, provider := range []string{"github", "google"} {
			if _, e := h.desktopProvider(ctx, provider); e == nil {
				providers = append(providers, provider)
			}
		}
	}
	mail := h.desktopAuth.mailReady(ctx)
	methods := gin.H{"auth_contract_version": authContract, "email_code": !human && mail, "password": true, "oauth_providers": providers,
		"invitation_required_for_registration": h.settingSvc.IsInvitationCodeEnabled(ctx)}
	// The three above are what a client can do without presenting a human
	// verification. The current contract also says what is left when it cannot.
	if c.GetHeader("OneBridge-Contract") == deviceContract {
		methods["auth_contract_version"] = deviceContract
		methods["password"] = !human
		methods["verified_email_code"] = human && mail
		methods["browser_login"] = true
	}
	response.Success(c, methods)
}
func desktopMailbox(raw string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(raw))
	address, err := mail.ParseAddress(email)
	return email, err == nil && len(email) <= 254 && address.Address == email && address.Name == ""
}
func (h *AuthHandler) DesktopEmailSend(c *gin.Context) {
	if !h.desktopReady(c) {
		return
	}
	var in struct {
		Email string `json:"email"`
		// The proof of human verification, under the names the web forms of
		// the site already send it by.
		TurnstileToken        string `json:"turnstile_token"`
		TencentCaptchaTicket  string `json:"tencent_captcha_ticket"`
		TencentCaptchaRandstr string `json:"tencent_captcha_randstr"`
	}
	// The proof of one provider runs to a few kilobytes.
	if !decodeBridgeWithin(c, &in, false, 32<<10) {
		return
	}
	email, ok := desktopMailbox(in.Email)
	if !ok {
		desktopError(c, 400, "invalid_email")
		return
	}
	ctx := c.Request.Context()
	human, err := h.humanVerification(ctx)
	if err != nil {
		desktopError(c, 503, "auth_unavailable")
		return
	}
	proof := captchaProof(in.TurnstileToken, in.TencentCaptchaTicket, in.TencentCaptchaRandstr)
	// A request without a proof comes from a native window, which is told to
	// take the sign-in to a browser.
	if human && proof == (service.CaptchaProof{}) {
		desktopError(c, 403, "browser_verification_required")
		return
	}
	if !h.desktopAuth.mailReady(ctx) {
		desktopError(c, 503, "email_unavailable")
		return
	}
	if human {
		if err = h.desktopAuth.human(ctx, proof, ip.GetClientIP(c)); err != nil {
			// The provider turned the proof down, or could not be asked.
			if infraerrors.Code(err) >= 500 {
				desktopError(c, 503, "auth_unavailable")
				return
			}
			desktopError(c, 403, "verification_failed")
			return
		}
	}
	id, code, err := h.desktopAuth.store.IssueEmail(ctx, email, service.NormalizeEmailForAliasDedup(email), ip.GetTrustedClientIP(c))
	if err != nil {
		desktopStoreError(c, err)
		return
	}
	if err = h.desktopAuth.deliver(ctx, email, code, c.GetHeader("Accept-Language")); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = h.desktopAuth.store.CancelEmail(cleanup, email, id)
		desktopError(c, http.StatusServiceUnavailable, "email_unavailable")
		return
	}
	response.Accepted(c, gin.H{"challenge_id": id, "expires_in": int(authflow.TransactionTTL.Seconds()), "resend_after_seconds": authflow.CooldownSeconds})
}

// A challenge exists only for a send that was let through, so the code is
// checked without asking for the human verification again.
func (h *AuthHandler) DesktopEmailVerify(c *gin.Context) {
	if !h.desktopReady(c) {
		return
	}
	var in struct {
		Email      string `json:"email"`
		Challenge  string `json:"challenge_id"`
		Code       string `json:"code"`
		Invitation string `json:"invitation_code"`
		Affiliate  string `json:"aff_code"`
	}
	if !decodeBridge(c, &in, false) {
		return
	}
	email, ok := desktopMailbox(in.Email)
	if !ok || !validNativeNonce.MatchString(in.Challenge) || !validEmailCode.MatchString(in.Code) || len(in.Invitation) > 128 || len(in.Affiliate) > 32 {
		desktopError(c, 400, "invalid_request")
		return
	}
	ctx := c.Request.Context()
	if err := h.desktopAuth.store.VerifyEmail(ctx, email, in.Challenge, in.Code); err != nil {
		desktopStoreError(c, err)
		return
	}
	user, err := h.authService.ResolveDesktopEmail(ctx, email, in.Invitation, in.Affiliate, !h.isBackendModeEnabled(ctx))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.finishLogin(c, user)
}
