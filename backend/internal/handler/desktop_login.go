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
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type desktopLogin struct {
	store           *authflow.Store
	origin          string
	mailReady       func(context.Context) bool
	deliver         func(context.Context, string, string, string) error
	verifiedProfile func(context.Context, string, config.EmailOAuthProviderConfig, string) (*emailOAuthProfile, error)
}

func (h *AuthHandler) AttachDesktopLogin(makeStore func([]byte) *authflow.Store) {
	if h.bridge == nil || makeStore == nil || h.cfg == nil || h.authService == nil {
		return
	}
	key, err := base64.StdEncoding.DecodeString(h.cfg.OneBridge.BindingReplayKey)
	if err == nil && len(key) == 32 {
		h.desktopAuth = &desktopLogin{store: makeStore(key), origin: h.bridge.origin, mailReady: h.authService.LoginEmailAvailable, deliver: h.authService.SendDesktopLoginEmail, verifiedProfile: verifiedDesktopProfile}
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

// Sites with an interactive CAPTCHA keep their existing browser policy. Native
// auth is advertised only when its unattended first factor is permitted.
func (h *AuthHandler) nativeLoginPermitted(ctx context.Context) (bool, error) {
	policy, err := h.settingSvc.GetCaptchaProviderConfig(ctx)
	return !policy.TurnstileEnabled && !policy.Tencent.Enabled && !policy.Aliyun.Enabled, err
}
func (h *AuthHandler) desktopPermitted(c *gin.Context) bool {
	if !h.desktopReady(c) {
		return false
	}
	ok, err := h.nativeLoginPermitted(c.Request.Context())
	if err != nil {
		desktopError(c, 503, "auth_unavailable")
		return false
	}
	if !ok {
		desktopError(c, 403, "browser_verification_required")
		return false
	}
	return true
}
func (h *AuthHandler) DesktopMethods(c *gin.Context) {
	if !h.desktopReady(c) {
		return
	}
	ctx := c.Request.Context()
	ok, err := h.nativeLoginPermitted(ctx)
	if err != nil {
		desktopError(c, 503, "auth_unavailable")
		return
	}
	providers := []string{}
	if ok {
		for _, provider := range []string{"github", "google"} {
			if _, e := h.desktopProvider(ctx, provider); e == nil {
				providers = append(providers, provider)
			}
		}
	}
	response.Success(c, gin.H{"auth_contract_version": "0.1.0-draft.3", "email_code": ok && h.desktopAuth.mailReady(ctx), "password": true, "oauth_providers": providers,
		"invitation_required_for_registration": h.settingSvc.IsInvitationCodeEnabled(ctx)})
}
func desktopMailbox(raw string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(raw))
	address, err := mail.ParseAddress(email)
	return email, err == nil && len(email) <= 254 && address.Address == email && address.Name == ""
}
func (h *AuthHandler) DesktopEmailSend(c *gin.Context) {
	if !h.desktopPermitted(c) {
		return
	}
	var in struct {
		Email string `json:"email"`
	}
	if !decodeBridge(c, &in, false) {
		return
	}
	email, ok := desktopMailbox(in.Email)
	if !ok {
		desktopError(c, 400, "invalid_email")
		return
	}
	ctx := c.Request.Context()
	if !h.desktopAuth.mailReady(ctx) {
		desktopError(c, 503, "email_unavailable")
		return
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
func (h *AuthHandler) DesktopEmailVerify(c *gin.Context) {
	if !h.desktopPermitted(c) {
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
