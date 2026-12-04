# PR 2 增量实施计划 · 桌面登录与 Web 页面

桌面仍与 Web 共用 Sub2API 账号。本次变更把已批准的 draft.2 保存为兼容基线，在独立的 draft.3 快照增补桌面登录操作。钱包/设备通过 profile 继续报告 draft.2。匿名 methods 以 auth_contract_version 报告 draft.3，两个快照各有固定摘要。旧客户端继续使用密码、已开启账户的 TOTP、刷新和相同的账本接口。只有服务器实现并启用的方式才出现在登录能力响应中。[draft.3 契约](../../contracts/onebridge/v1/draft.3/openapi.json) · [draft.2 契约](../../contracts/onebridge/v1/openapi.json)

## 交付顺序

| 批次 | 代码入口与职责 | 可观察的完成条件 |
| --- | --- | --- |
| 2B.1 兼容与发现 | 在 `backend/internal/server/routes/auth.go` 挂匿名 `GET /api/v1/client/auth/methods`。返回 `email_code`、`password`、`oauth_providers`。校验 SMTP 和对应 OAuth 配置及站点策略。 | 未配置的提供方有明确不可用状态。旧服务器的 404 可回到密码。超时或服务故障可重试，禁止将请求悄悄换成注册或其他提供方。 |
| 2B.2 邮箱身份验证 | 新增 `email/send`、`email/verify`。扩展 `service/auth_service.go` 的注册事务和 `email_service.go` 的邮件投递。保留原 `send-verify-code` 的注册用途。使用规范化邮箱查已有账号。 | 同一收件箱先登录、后重发、正确码并发使用、尝试超限、失效、SMTP 故障和缓存故障全覆盖。成功验证的新邮箱依站点注册/邀请/域名配额政策原子建一个账户，唯一冲突重新读同一邮箱；已有账号在注册关闭时仍可登录。 |
| 2B.3 GitHub / Google | 在同一登录路由组实现 `oauth/start`、`oauth/authorize`、`oauth/exchange`。由 `handler/auth_email_oauth.go` 复用提供方配置、HTTPS 换码与已验证身份读取。复用已验证身份与用户绑定逻辑，拆出“识别用户”和“签发会话”。 | 系统浏览器验证提供方；深链仅携带一次性授权码和原 state，取消只带固定错误和 state。通过 PKCE 后按账号安全策略签发会话。两家提供方各以测试身份走完整单。 |
| 2B.4 统一第二因素 | 密码、邮箱验证码及 OAuth 归入相同的第一因素完成逻辑，执行账号状态、后台模式与 TOTP 检查。已有 `/api/v1/auth/login/2fa` 完成挑战。 | 未开启 TOTP 的账号看不到二次输入。已开启的账号拿到 `requires_2fa` 临时挑战，完成验证前不能取得可用会话。验证服务不可用时安全失败。冻结用户和停用账号在三种入口行为一致。 |
| 2D Web 增量页面 | 以 `frontend/src/views/public/OneBridgeView.vue` 及现有用户/管理路由为入口，对照新版 Web 原型搭建下载、公开价目、订单退款、流水/CSV、设备与支持入口。 | 游客看到相同生效零售价，登录后只能查询本人的订单/流水，¥100 的入账和展示一致。桌面和 Web 对缓存“未知”、付款待入账和已到账有相同文案含义。 |

## 邮箱与会话边界

- 使用独立的桌面登录用途。每个验证码由安全随机数生成，作为六位 ASCII 字符串处理。默认有效 5 分钟，重发冷却 60 秒，每个挑战最多 5 次尝试；每个归一化收件箱（含支持的别名）每小时最多 5 封，每 IP 每小时最多 30 封。限频和计数在多实例间共享，跨代理时只信部署声明的代理。429 带 `Retry-After`。按用途、邮箱及 challenge ID 校验，以带服务端密钥的摘要存储验证码，原子消费和淘汰前码。
- 发码用相同的 202 数据结构。返回 challenge ID、有效秒数和冷却秒数，账号是否存在、账号是否受限均不通过发码响应泄露。SMTP 不可用时返回 503 并清除对应挑战；限频继续生效。注册邮箱别名防滥用与登录身份查找分开，别名匹配不能用来接管其他账号。
- 新建仅在验证成功后执行。注册开关、域名策略、邀请与试用资格仍由原业务事务判定。邮件登录既不生成可见的初始密码，也不自动发放多份赠额。已有 TOTP 用户在所有第一因素之后进入同一挑战。启用交互式 CAPTCHA 的站点继续使用已有的 Web 验证流程；当前桌面 discovery 关闭相应原生入口，直调同样拒绝。
- 发送、查找身份、开户、签发会话有各自的失败结果。认证请求体、邮件验证码、verifier、回调查询、临时挑战及令牌从日志、追踪与诊断包剔除。审计保留事件类别、结果及请求 ID。

## 系统浏览器与 PKCE

1. 桌面原生进程生成随机 state 与 RFC 7636 verifier，将必要状态、提供方和过期时间写入独立系统凭据库。只提交 `BASE64URL(SHA256(verifier))`、`S256`、原 state、provider 与精确注册的 `onebridge://auth/callback`。
2. 服务端下发短期一次性相对路径。桌面仅允许固定 HTTPS 网关及已知 authorize 路径，使用操作系统打开。服务端绑定独立的浏览器 CSRF state、provider、Secure/HttpOnly/SameSite=Lax cookie。启动事务默认 5 分钟。提供方只接受已注册的网关 HTTPS 回调。
3. 回调根据浏览器事务区分 Web 和桌面，先校验再读取提供方已验证身份。桌面不经过旧 Web 流程拼接 access/refresh token 的片段。授权码由网关生成，有效 60 秒，携带身份引用，绑定原 state、provider、challenge、固定 redirect URI。在登录者需要邀请时，完成开户前执行同一邀请规则。
4. 原生进程检查深链 scheme、authority、path 及参数唯一性，核对原 state，再通过 HTTPS 提交一次性 code 与 verifier。服务端事务性消费，复查账户状态，返回与密码一致的 tokens 或临时 TOTP 挑战。错 verifier、错 state、过期、取消和重放均不能取得会话。无活动事务的回调不进入 Provider 导入器。用户可以重新发起登录。

原生客户端是公共客户端，GitHub/Google 的服务端密钥只在网关配置。桌面本地偏好与批量按钮无需新增资金或绑定接口。[RFC 8252](https://www.rfc-editor.org/rfc/rfc8252) · [RFC 7636](https://www.rfc-editor.org/rfc/rfc7636)

## 设计基准与放行

Web 原始 HTML 作为本仓私有 `docs-local/onebridge/` 下的“完整版商业网页控制台原型”留存，SHA-256 为 `27a08c5f6f725698952a3c8897d3367bd6749f072c337bffe6014644e997f3b0`。布局、导航、表格与空态用于页面施工。原型的模拟订单、推广返佣和毛利数据各自以已放行的业务阶段为准。缓存未知显示未知，实付与赠额由服务端账本得出。

先在 CI 并行验证 draft.2 与 draft.3 的 schema、旧客户端和全新客户端，再用合成邮箱/提供方、真实测试 PostgreSQL 与 Redis 覆盖并发领取、复用邮箱、TOTP、重启、回调重放和签发失败。最后用部署方配置的 SMTP 与两家提供方的测试账号在 macOS、Windows 完成系统浏览器往返。记录版本与请求 ID。商用线路、实付和签名放行继续使用各自的验收记录。
