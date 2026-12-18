//go:build unit

package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const webpAvatar = "data:image/webp;base64,UklGRiQAAABXRUJQVlA4TBgAAAAv/8A/AAdQmXq0pf8BAEX6/58i+p/6338="

func TestSurfaceProfileRoundTrip(t *testing.T) {
	repo := &userHandlerRepoStub{user: &service.User{ID: 31, Username: "Lin", Email: "lin@example.test", Role: service.RoleUser, Status: service.StatusActive}}
	users := service.NewUserService(repo, nil, nil, nil)
	user := &UserHandler{userService: users}
	auth := &AuthHandler{userService: users}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		switch c.GetHeader("Authorization") {
		case "Bearer browser", "Bearer second-client":
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 31})
		}
	})
	const profile = "/api/v1/client/account/profile"
	const me = "/api/v1/auth/me"
	const alias = "/api/v1/user/profile"
	r.PATCH(profile, user.SaveAccountProfile)
	r.PATCH(alias, user.SaveAccountProfile)
	r.GET(profile, user.AccountProfile)
	r.GET(me, auth.GetCurrentUser)
	server := httptest.NewServer(r)
	defer server.Close()
	request := func(session, method, path, body string, status int) map[string]any {
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+session)
		req.Header.Set("Content-Type", "application/json")
		res, err := server.Client().Do(req)
		require.NoError(t, err)
		defer func() { _ = res.Body.Close() }()
		require.Equal(t, status, res.StatusCode)
		if status != 200 {
			return nil
		}
		require.Contains(t, res.Header.Get("Cache-Control"), "no-store")
		var result struct{ Data map[string]any }
		require.NoError(t, json.NewDecoder(res.Body).Decode(&result))
		return result.Data
	}
	request("unknown", "GET", profile, "", 401)
	request("browser", "PATCH", profile, `{"nickname":" 林晓-1 ","avatar":"`+webpAvatar+`"}`, 204)
	other := request("second-client", "GET", me, "", 200)
	require.Equal(t, "林晓-1", other["nickname"])
	require.Equal(t, webpAvatar, other["avatar"])
	request("second-client", "PATCH", alias, `{"nickname":"Alex"}`, 204)
	require.Equal(t, webpAvatar, request("browser", "GET", profile, "", 200)["avatar"])
	request("second-client", "PATCH", alias, `{"avatar":null}`, 204)
	reset := request("browser", "GET", profile, "", 200)
	require.Equal(t, "Alex", reset["nickname"])
	require.Equal(t, "", reset["avatar"])
	for _, body := range []string{`{}`, `{"nickname":null}`, `{"nickname":"  "}`, `{"nickname":"a<b"}`, `{"nickname":"a\nb"}`, `{"nickname":"` + strings.Repeat("字", 33) + `"}`, `{"nickname":"ab","role":"admin"}`, `{"avatar":"data:image/svg+xml;base64,PHN2Zy8+"}`, `{"avatar":"https://example.test/a.png"}`, `{"avatar":42}`, `{"nickname":"ab"} {}`, `{"nickname":"` + strings.Repeat("a", 154000) + `"}`} {
		request("browser", "PATCH", profile, body, 400)
	}
}

func TestSurfaceAvatarValidation(t *testing.T) {
	var buf bytes.Buffer
	bitmap := image.NewRGBA(image.Rect(0, 0, 256, 256))
	data := func(format string) string {
		return "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	}
	require.NoError(t, png.Encode(&buf, bitmap))
	require.True(t, validAccountAvatar(data("png")))
	require.False(t, validAccountAvatar(data("jpeg")))
	buf.Truncate(42)
	require.False(t, validAccountAvatar(data("png")))
	buf.Reset()
	require.NoError(t, jpeg.Encode(&buf, bitmap, nil))
	require.True(t, validAccountAvatar(data("jpeg")))
	_, err := io.Copy(&buf, strings.NewReader(strings.Repeat("X", 102400)))
	require.NoError(t, err)
	require.False(t, validAccountAvatar(data("jpeg")))
	buf.Reset()
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 513, 1))))
	require.False(t, validAccountAvatar(data("png")))
	require.True(t, validAccountAvatar(webpAvatar))
	require.False(t, validAccountAvatar(strings.Replace(webpAvatar, "webp", "png", 1)))
}
