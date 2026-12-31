package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// RegisterUserRoutes 注册用户相关路由（需要认证）
func RegisterUserRoutes(
	v1 *gin.RouterGroup,
	h *handler.Handlers,
	jwtAuth middleware.JWTAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
	settingService *service.SettingService,
	panelRateLimiter *middleware.PanelRateLimiter,
) {
	authenticated := v1.Group("")
	authenticated.Use(gin.HandlerFunc(jwtAuth))
	authenticated.Use(middleware.BackendModeUserGuard(settingService))
	// 面板全局按用户限流：防止单个账号高频刷接口打爆数据库
	authenticated.Use(panelRateLimiter.Global())
	// 用户管理面变更类操作入审计（含 TOTP 启用/禁用、step-up 验证、密码修改等安全事件）
	authenticated.Use(gin.HandlerFunc(auditLog))
	if b := h.ClientBridge; b != nil {
		client := authenticated.Group("/client")
		client.Use(b.GiveSignupGift)
		client.GET("/announcements", h.Announcement.ConsoleList)
		client.POST("/announcements/:id/read", h.Announcement.MarkRead)
		client.POST("/announcements/read-all", h.Announcement.ReadAllConsole)
		client.GET("/devices", b.List)
		client.GET("/api-keys", b.ListAPIKeys)
		client.POST("/api-keys", b.IssueAPIKey)
		client.POST("/api-keys/:binding_id/rotate", b.RotateAPIKey)
		client.GET("/account/profile", h.User.AccountProfile)
		client.PUT("/account/profile", h.User.SaveAccountProfile)
		client.PATCH("/account/profile", h.User.SaveAccountProfile)
		authenticated.PATCH("/user/profile", h.User.SaveAccountProfile)
		inbox := b.Notifications(h.Announcement)
		client.GET("/notifications", inbox)
		client.POST("/notifications/:id/read", inbox)
		client.POST("/notifications/read-all", inbox)
		client.DELETE("/notifications", inbox)
		client.GET("/account/balance-alert", b.BalanceAlert)
		client.PUT("/account/balance-alert", b.SaveBalanceAlert)
		client.DELETE("/account/bindings/:provider", h.User.UnlinkAccountProvider)
		client.POST("/account/bindings/:provider/start", h.Auth.StartAccountBinding)
		client.POST("/account/bindings/complete", h.Auth.CompleteAccountBinding)
		// The signed-in account sets or changes its password after a code sent to its mailbox.
		client.POST("/account/password/code", panelRateLimiter.Heavy(), h.Auth.SendAccountPasswordCode)
		client.PUT("/account/password", panelRateLimiter.Heavy(), h.Auth.SetAccountPassword)
		// The signed-in account answers a desktop that asks to sign in as it.
		client.POST("/auth/browser/approve", panelRateLimiter.Heavy(), h.Auth.ApproveDesktopLogin)
		client.POST("/devices/bind", b.Bind)
		client.DELETE("/devices/:binding_id", b.Revoke)
		client.GET("/profile", b.Profile)
		client.GET("/billing/activity", b.ConsoleActivity)
		client.GET("/billing/orders", b.BillingOrders)
		client.POST("/codes/redeem", panelRateLimiter.Heavy(), b.RedeemConsoleCode)
		client.GET("/codes/history", b.RedemptionHistory)
		client.POST("/topups/quote", panelRateLimiter.Heavy(), b.CouponQuote)
		client.GET("/billing/denominations", b.TopupDenominations)
		client.POST("/topups/:order_id/invoice", b.RequestInvoice)
		client.GET("/topups/:order_id/invoice/document", b.InvoiceDocument)
		client.GET("/referrals/balance", b.ReferralBalance)
		client.GET("/referrals/invite", h.User.ConsoleInvitation)
		client.POST("/referrals/transfer", b.TransferReferral)
		client.GET("/billing/summary", b.Summary)
		client.GET("/wallet-status", b.WalletStatus)
		client.GET("/billing/usage.csv", b.ExportUsage)
		client.POST("/diagnostics/ping", b.Ping)
		client.POST("/auth/trial", b.Trial)
		client.POST("/topups", b.Topup)
		client.GET("/topups/:order_id", b.GetTopup)
		client.POST("/topups/:order_id/refund-requests", b.RequestRefund)
	}
	{
		// 用户接口
		user := authenticated.Group("/user")
		{
			nativeUser := user.Group("")
			if h.ClientBridge != nil {
				nativeUser.Use(h.ClientBridge.OperatorOnly)
			}
			nativeUser.GET("/profile", h.User.GetProfile)
			if h.MCPOAuth != nil {
				user.GET("/mcp/config", h.MCPOAuth.ConnectionConfig)
				user.GET("/mcp/grants", h.MCPOAuth.ListGrants)
				user.DELETE("/mcp/grants/:id", h.MCPOAuth.RevokeGrant)
				user.GET("/mcp/authorize", h.MCPOAuth.Preview)
				user.POST("/mcp/authorize", h.MCPOAuth.Decide)
			}
			user.PUT("/password", h.User.ChangePassword)
			user.PUT("", h.User.UpdateProfile)
			nativeUser.GET("/aff", h.User.GetAffiliate)
			nativeUser.POST("/aff/transfer", h.User.TransferAffiliateQuota)
			user.POST("/account-bindings/email/send-code", h.User.SendEmailBindingCode)
			user.POST("/account-bindings/email", h.User.BindEmailIdentity)
			user.DELETE("/account-bindings/:provider", h.User.UnbindIdentity)
			user.POST("/auth-identities/bind/start", h.User.StartIdentityBinding)
			nativeUser.GET("/api-keys/:id/usage/daily", panelRateLimiter.Heavy(), h.Usage.GetMyAPIKeyDailyUsage)
			nativeUser.GET("/platform-quotas", h.User.GetMyPlatformQuotas)

			// 通知邮箱管理
			notifyEmail := user.Group("/notify-email")
			{
				notifyEmail.POST("/send-code", h.User.SendNotifyEmailCode)
				notifyEmail.POST("/verify", h.User.VerifyNotifyEmail)
				notifyEmail.PUT("/toggle", h.User.ToggleNotifyEmail)
				notifyEmail.DELETE("", h.User.RemoveNotifyEmail)
			}

			// TOTP 双因素认证
			totp := user.Group("/totp")
			{
				totp.GET("/status", h.Totp.GetStatus)
				totp.GET("/verification-method", h.Totp.GetVerificationMethod)
				totp.POST("/send-code", h.Totp.SendVerifyCode)
				totp.POST("/setup", h.Totp.InitiateSetup)
				totp.POST("/enable", h.Totp.Enable)
				totp.POST("/disable", h.Totp.Disable)
				// 敏感操作二次验证：授予当前会话一段时间的 step-up 权限
				totp.POST("/step-up", h.Totp.StepUp)
			}

			passkeys := user.Group("/passkeys")
			{
				passkeys.GET("", h.Passkey.List)
				passkeys.POST("/register/begin", h.Passkey.BeginRegistration)
				passkeys.POST("/register/finish", h.Passkey.FinishRegistration)
				passkeys.PATCH("/:id", h.Passkey.Rename)
				passkeys.DELETE("/:id", h.Passkey.Delete)
			}
		}

		// The managed console exposes its own device, usage and price DTOs. Keep
		// historical account/routing metadata on the operator side of that boundary.
		legacy := authenticated.Group("")
		if b := h.ClientBridge; b != nil {
			legacy.Use(b.OperatorOnly)
		}

		// API Key管理
		keys := legacy.Group("/keys")
		{
			keys.GET("", h.APIKey.List)
			keys.GET("/:id", h.APIKey.GetByID)
			keys.POST("", h.APIKey.Create)
			keys.PUT("/:id", h.APIKey.Update)
			keys.DELETE("/:id", h.APIKey.Delete)
		}

		// 用户可用分组（非管理员接口）
		groups := legacy.Group("/groups")
		{
			groups.GET("/available", h.APIKey.GetAvailableGroups)
			groups.GET("/rates", h.APIKey.GetUserGroupRates)
		}

		// 用户可用渠道（非管理员接口）
		channels := legacy.Group("/channels")
		{
			channels.GET("/available", h.AvailableChannel.List)
		}

		// 使用记录（聚合统计属重查询，叠加更严格的按用户限流）
		usage := legacy.Group("/usage")
		usage.Use(panelRateLimiter.Heavy())
		{
			usage.GET("", h.Usage.List)
			usage.GET("/errors", h.Usage.ListErrors)
			usage.GET("/errors/:id", h.Usage.GetErrorDetail)
			usage.GET("/:id", h.Usage.GetByID)
			usage.GET("/stats", h.Usage.Stats)
			// User dashboard endpoints
			usage.GET("/dashboard/stats", h.Usage.DashboardStats)
			usage.GET("/dashboard/trend", h.Usage.DashboardTrend)
			usage.GET("/dashboard/models", h.Usage.DashboardModels)
			usage.GET("/dashboard/snapshot-v2", h.Usage.DashboardSnapshotV2)
			usage.POST("/dashboard/api-keys-usage", h.Usage.DashboardAPIKeysUsage)
		}

		// 公告（用户可见）
		announcements := legacy.Group("/announcements")
		{
			announcements.GET("", h.Announcement.List)
			announcements.POST("/:id/read", h.Announcement.MarkRead)
		}

		// 卡密兑换
		redeem := legacy.Group("/redeem")
		{
			redeem.POST("", h.Redeem.Redeem)
			redeem.GET("/history", h.Redeem.GetHistory)
		}

		// 用户订阅
		subscriptions := legacy.Group("/subscriptions")
		{
			subscriptions.GET("", h.Subscription.List)
			subscriptions.GET("/active", h.Subscription.GetActive)
			subscriptions.GET("/progress", h.Subscription.GetProgress)
			subscriptions.GET("/summary", h.Subscription.GetSummary)
		}

		// 渠道监控（用户只读）
		monitors := legacy.Group("/channel-monitors")
		{
			monitors.GET("", h.ChannelMonitor.List)
			monitors.GET("/:id/status", h.ChannelMonitor.GetStatus)
		}

		// V2 passive views require feature on + mode=v2.
		monitorV2 := legacy.Group("/channel-monitor-v2")
		monitorV2.Use(panelRateLimiter.Heavy())
		monitorV2.Use(channelMonitorModeV2Guard(settingService))
		{
			monitorV2.GET("/dimensions", h.ChannelMonitorV2.Dimensions)
			monitorV2.GET("/snapshot", h.ChannelMonitorV2.Snapshot)
			monitorV2.GET("/models", h.ChannelMonitorV2.Models)
			monitorV2.GET("/matrix", h.ChannelMonitorV2.Matrix)
			monitorV2.GET("/errors", h.ChannelMonitorV2.Errors)
			monitorV2.GET("/users", h.ChannelMonitorV2.Users)
		}
	}
}
