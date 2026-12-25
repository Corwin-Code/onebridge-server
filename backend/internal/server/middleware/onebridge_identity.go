package middleware

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// AdmitManagedAPIKey 把 OneBridge 已认证的设备身份写进请求上下文，写入内容与
// apiKeyAuthWithSubscription 鉴权成功后写入的一致，后面的原生中间件和处理器不需要区分来源。
//
// 同步上游时对照 api_key_auth.go：那里新增的上下文内容要在这里补上。订阅不写，
// 因为 OneBridge 的账号不持有订阅；最近使用时间由设备绑定自己记录。
func AdmitManagedAPIKey(c *gin.Context, apiKey *service.APIKey) {
	SetOpsFallbackAPIKey(c, apiKey)
	ctx := context.WithValue(c.Request.Context(), ctxkey.UserID, apiKey.User.ID)
	ctx = service.WithHeaderOverrideRequestScope(ctx, apiKey.User.ID, apiKey.ID, apiKey.GroupID)
	c.Request = c.Request.WithContext(ctx)
	c.Set(string(ContextKeyAPIKey), apiKey)
	c.Set(string(ContextKeyUser), AuthSubject{
		UserID:      apiKey.User.ID,
		Concurrency: apiKey.User.Concurrency,
	})
	c.Set(string(ContextKeyUserRole), apiKey.User.Role)
	setGroupContext(c, apiKey.Group)
}
