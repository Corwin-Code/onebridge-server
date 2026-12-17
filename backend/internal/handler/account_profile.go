package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	_ "golang.org/x/image/webp"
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
	c.Header("Cache-Control", "private, no-store")
	response.Success(c, gin.H{"nickname": profile.Username, "avatar": profile.AvatarURL, "bindings": result})
}

// Match the desktop's 32 UTF-16 code unit input limit. Reject controls,
// markup and direction overrides even when surrounded by whitespace.
var accountName = regexp.MustCompile("^[\\pL\\pN][\\pL\\pN\\pM ._·-]*$")

func validAccountAvatar(value string) bool {
	if value == "" {
		return true
	}
	prefix, raw, ok := strings.Cut(value, ",")
	if !ok || strings.ContainsAny(raw, "\r\n") {
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || len(data) > 100*1024 {
		return false
	}
	mime := http.DetectContentType(data)
	if prefix != "data:"+mime+";base64" || (mime != "image/png" && mime != "image/jpeg" && mime != "image/webp") {
		return false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || mime != "image/"+format || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 512 || cfg.Height > 512 {
		return false
	}
	_, _, err = image.Decode(bytes.NewReader(data))
	return err == nil
}

func (h *UserHandler) SaveAccountProfile(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var in struct {
		Nickname json.RawMessage `json:"nickname"`
		Avatar   json.RawMessage `json:"avatar"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 150*1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || (in.Nickname == nil && in.Avatar == nil) {
		response.BadRequest(c, "Invalid profile")
		return
	}
	var update service.UpdateProfileRequest
	if in.Nickname != nil || c.Request.Method == http.MethodPut {
		var name string
		if json.Unmarshal(in.Nickname, &name) != nil {
			response.BadRequest(c, "Invalid display name")
			return
		}
		name = strings.Trim(name, " ")
		if len(utf16.Encode([]rune(name))) > 32 || !accountName.MatchString(name) {
			response.BadRequest(c, "Invalid display name")
			return
		}
		update.Username = &name
	}
	if in.Avatar != nil {
		// JSON null and the legacy empty string both restore the initial.
		var value string
		if json.Unmarshal(in.Avatar, &value) != nil || !validAccountAvatar(value) {
			response.BadRequest(c, "Invalid avatar")
			return
		}
		update.AvatarURL = &value
	}
	if _, err := h.userService.UpdateProfile(c.Request.Context(), user, update); err != nil {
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
