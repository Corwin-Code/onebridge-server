package handler

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *UserHandler) AccountProfile(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	profile, e := h.userService.GetProfile(ctx, user)
	if e != nil {
		response.ErrorFrom(c, e)
		return
	}
	bindings, e := h.userService.GetProfileIdentitySummaries(ctx, user, profile)
	if e != nil {
		response.ErrorFrom(c, e)
		return
	}
	result := map[string]gin.H{}
	for name, b := range map[string]service.UserIdentitySummary{"google": bindings.Google, "github": bindings.GitHub} {
		result[name] = gin.H{"bound": b.Bound, "can_unbind": b.CanUnbind}
	}
	response.Success(c, gin.H{"nickname": profile.Username, "avatar": profile.AvatarURL, "bindings": result})
}

func (h *UserHandler) SaveAccountProfile(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 150*1024)
	var in struct {
		Nickname string  `json:"nickname"`
		Avatar   *string `json:"avatar"`
	}
	if c.ShouldBindJSON(&in) != nil {
		response.BadRequest(c, "Invalid profile")
		return
	}
	name := strings.TrimSpace(in.Nickname)
	if name == "" || utf8.RuneCountInString(name) > 60 {
		response.BadRequest(c, "Invalid display name")
		return
	}
	if in.Avatar != nil && *in.Avatar != "" {
		prefix, raw, ok := strings.Cut(*in.Avatar, ",")
		img, err := base64.StdEncoding.DecodeString(raw)
		if !ok || err != nil || len(img) > 100*1024 {
			response.BadRequest(c, "Invalid avatar")
			return
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(img))
		if err != nil || (format != "png" && format != "jpeg") || prefix != "data:image/"+format+";base64" || cfg.Width > 512 || cfg.Height > 512 {
			response.BadRequest(c, "Invalid avatar")
			return
		}
		if _, _, err := image.Decode(bytes.NewReader(img)); err != nil {
			response.BadRequest(c, "Invalid avatar")
			return
		}
	}
	_, err := h.userService.UpdateProfile(c.Request.Context(), user, service.UpdateProfileRequest{Username: &name, AvatarURL: in.Avatar})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *UserHandler) UnlinkAccountProvider(c *gin.Context) {
	owner, ok := bridgeUser(c)
	if !ok {
		return
	}
	p := c.Param("provider")
	if p != "github" && p != "google" {
		response.BadRequest(c, "Unsupported sign-in method")
		return
	}
	_, changed, err := h.userService.UnbindUserAuthProviderWithResult(c.Request.Context(), owner, p)
	if err == nil && changed {
		err = h.authService.RevokeAllUserTokens(c.Request.Context(), owner)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
