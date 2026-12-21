package service

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge/authflow"
)

//go:embed login_email.html
var loginEmailHTML string

var loginTemplate = template.Must(template.New("login").Parse(loginEmailHTML))

type loginEmailCopy struct {
	Lang, Title, Greeting, Before, Validity, After, Notice, Code string
}

func buildLoginEmail(config *SMTPConfig, to, code, locale string) (smtpMessage, error) {
	// Preserve Outlook conditional markup. The only non-literal substitution besides
	// the integer TTL is the six-digit challenge. Never interpolate raw headers.
	if config == nil || len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return smtpMessage{}, errors.New("invalid login message")
	}
	// Keep the original Chinese default for clients that send no language preference.
	minutes := int(authflow.TransactionTTL / time.Minute)
	content := loginEmailCopy{
		Lang: "zh-CN", Title: "登录验证码", Greeting: "你好，", Code: code,
		Before: "验证码有效期为 ", Validity: fmt.Sprintf("%d 分钟", minutes), After: "，请使用以下验证码完成登录。",
		Notice: "此邮件由系统自动发送，无需回复。如非本人操作，请忽略此邮件。",
	}
	if strings.TrimSpace(locale) != "" && normalizeNotificationLocale(locale) == "en" {
		content = loginEmailCopy{
			Lang: "en", Title: "Verification Code", Greeting: "Hello,", Code: code,
			Before: "This code is valid for ", Validity: fmt.Sprintf("%d minutes", minutes), After: ". Use it to sign in to OneBridge.",
			Notice: "This is an automated email. Please do not reply. If you didn’t request this code, you can ignore this email.",
		}
	}
	var html bytes.Buffer
	if err := loginTemplate.Execute(&html, content); err != nil {
		return smtpMessage{}, err
	}
	subject := "OneBridge " + content.Title
	plain := strings.Join([]string{subject, content.Greeting, content.Before + content.Validity + content.After, code, content.Notice, "© 2026 OneBridge. All rights reserved."}, "\n\n")
	sender := *config
	sender.FromName = "OneBridge"
	return buildSMTPAlternatives(&sender, to, subject, plain, html.String())
}
