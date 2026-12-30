//go:build unit

package service

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoginEmailAlternatives(t *testing.T) {
	cfg := &SMTPConfig{From: "login@example.test", FromName: "Example"}
	type build func(*SMTPConfig, string, string, string) (smtpMessage, error)
	for _, tt := range []struct {
		build                           build
		locale, title, validity, notice string
	}{
		{buildLoginEmail, "zh-CN,en;q=0.3", "登录验证码", "5 分钟", "无需回复"},
		{buildLoginEmail, "en-US,zh;q=0.8", "Verification Code", "5 minutes", "Please do not reply"},
		{buildLoginEmail, "", "登录验证码", "5 分钟", "无需回复"},
		{buildPasswordEmail, "zh-CN,en;q=0.3", "设置密码验证码", "5 分钟", "你的密码不会改变"},
		{buildPasswordEmail, "en-US,zh;q=0.8", "Password Verification Code", "5 minutes", "your password stays the same"},
		{buildPasswordEmail, "", "设置密码验证码", "5 分钟", "确认设置登录密码"},
	} {
		t.Run(tt.title+" "+tt.locale, func(t *testing.T) {
			message, err := tt.build(cfg, "recipient@example.test", "042038", tt.locale)
			require.NoError(t, err)
			require.Equal(t, "Example", cfg.FromName)
			m, err := mail.ReadMessage(bytes.NewReader(message.data))
			require.NoError(t, err)
			subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
			require.NoError(t, err)
			require.Equal(t, "OneBridge "+tt.title, subject)
			require.Contains(t, m.Header.Get("From"), "OneBridge")
			kind, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
			require.NoError(t, err)
			require.Equal(t, "multipart/alternative", kind)
			reader := multipart.NewReader(m.Body, params["boundary"])
			for _, want := range []string{"text/plain", "text/html"} {
				part, err := reader.NextPart()
				require.NoError(t, err)
				require.Equal(t, want+"; charset=UTF-8", part.Header.Get("Content-Type"))
				data, err := io.ReadAll(part)
				require.NoError(t, err)
				body := string(data)
				for _, text := range []string{tt.title, tt.validity, tt.notice, "042038", "© 2026 OneBridge. All rights reserved."} {
					require.Contains(t, body, text)
				}
				require.NotContains(t, body, "@")
				if want == "text/plain" {
					require.NotContains(t, body, "<")
				} else {
					for _, text := range []string{"#F5F4F0", "max-width:520px", "#D97757", "#0F766E", "#FAF3E4", "letter-spacing:6px", "<!--[if mso]>"} {
						require.Contains(t, body, text)
					}
					require.NotContains(t, body, "<img")
				}
			}
			_, err = reader.NextPart()
			require.ErrorIs(t, err, io.EOF)
		})
	}
	_, err := buildLoginEmail(cfg, "recipient@example.test", "<code>", "en")
	require.Error(t, err)
}
