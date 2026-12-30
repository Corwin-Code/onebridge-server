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
- 新建仅在验证成功后执行。注册开关、域名策略、邀请与试用资格仍由原业务事务判定。邮件登录既不生成可见的初始密码，也不自动发放多份赠额。已有 TOTP 用户在所有第一因素之后进入同一挑战。站点启用人机验证后的规则见[人机验证与登录并存](#人机验证与登录并存)。
- 发送、查找身份、开户、签发会话有各自的失败结果。认证请求体、邮件验证码、verifier、回调查询、临时挑战及令牌从日志、追踪与诊断包剔除。审计保留事件类别、结果及请求 ID。

## 系统浏览器与 PKCE

1. 桌面原生进程生成随机 state 与 RFC 7636 verifier，将必要状态、提供方和过期时间写入独立系统凭据库。只提交 `BASE64URL(SHA256(verifier))`、`S256`、原 state、provider 与精确注册的 `onebridge://auth/callback`。
2. 服务端下发短期一次性相对路径。桌面仅允许固定 HTTPS 网关及已知 authorize 路径，使用操作系统打开。服务端绑定独立的浏览器 CSRF state、provider、Secure/HttpOnly/SameSite=Lax cookie。启动事务默认 5 分钟。提供方只接受已注册的网关 HTTPS 回调。
3. 回调根据浏览器事务区分 Web 和桌面，先校验再读取提供方已验证身份。桌面不经过旧 Web 流程拼接 access/refresh token 的片段。授权码由网关生成，有效 60 秒，携带身份引用，绑定原 state、provider、challenge、固定 redirect URI。在登录者需要邀请时，完成开户前执行同一邀请规则。
4. 原生进程检查深链 scheme、authority、path 及参数唯一性，核对原 state，再通过 HTTPS 提交一次性 code 与 verifier。服务端事务性消费，复查账户状态，返回与密码一致的 tokens 或临时 TOTP 挑战。错 verifier、错 state、过期、取消和重放均不能取得会话。无活动事务的回调不进入 Provider 导入器。用户可以重新发起登录。

原生客户端是公共客户端，GitHub/Google 的服务端密钥只在网关配置。桌面本地偏好与批量按钮无需新增资金或绑定接口。[RFC 8252](https://www.rfc-editor.org/rfc/rfc8252) · [RFC 7636](https://www.rfc-editor.org/rfc/rfc7636)

## 人机验证与登录并存

站点可以在管理端开启 Turnstile、腾讯云或阿里云三种人机验证之一。验证控件只能在站点自己的网页里运行，桌面端的原生窗口出示不了证明。早先的做法是一开启就关掉全部无密码入口，网页和桌面端都拿不到邮箱验证码，而密码登录本身又要过人机验证，只有邮箱验证码一条路的账号就登不上了。[draft.6 契约](../../contracts/onebridge/v1/draft.6/openapi.json)改成两者并存，不开启人机验证的站点行为不变。

| 入口 | 站点开启人机验证后 |
| --- | --- |
| 网页取邮箱验证码 | `email/send` 的请求体带上证明，字段名与站点其他表单一致：Turnstile 和阿里云用 `turnstile_token`，腾讯云用 `tencent_captcha_ticket` 与 `tencent_captcha_randstr`。服务端用站点配置的提供方校验后才发码。没带证明返回 403 `browser_verification_required`，证明没通过返回 403 `verification_failed`，提供方不可用返回 503 `auth_unavailable`，三种情况都不发信也不占发码额度。一份证明只用一次，重发要重新验证。 |
| 校验邮箱验证码 | `email/verify` 不再要求证明。挑战只会发给通过了验证的请求。 |
| 桌面端自己发起 GitHub 或 Google | 仍然拒绝，返回 403 `browser_verification_required`。 |
| 桌面端经浏览器登录 | 可用，见下一节。站点没有开启人机验证时同样可用。 |

`GET /api/v1/client/auth/methods` 按请求头分两种应答。发送 `OneBridge-Contract: 0.1.0-draft.6` 的客户端得到 `auth_contract_version: 0.1.0-draft.6`，其中 `email_code`、`password`、`oauth_providers` 说的是不出示证明的请求能做什么，开启人机验证时分别是 `false`、`false` 和空数组；另有 `verified_email_code`（带证明的请求能否取得验证码）和 `browser_login`（能否经浏览器登录）。不发送或发送更早版本的客户端得到的应答与 draft.3 完全相同，已发布的桌面端按 draft.3 严格比对版本号，不受影响。网页的登录页按 draft.6 读取，`email_code` 或 `verified_email_code` 为真就显示邮箱验证码表单。

### 桌面端经浏览器登录

沿用 GitHub、Google 那一套 PKCE 往返，`provider` 取 `browser`，中间一步由第三方换成本站的确认页。

1. 桌面端生成 state 和 verifier，调用 `oauth/start`，`provider` 为 `browser`。应答的 `expires_in` 是 `authorize_path` 可被浏览器打开的时限（5 分钟）；发送了 draft.6 请求头的客户端还会得到 `completes_in`，是整个登录最长可用的秒数（16 分钟），桌面端把待完成的状态保留到这个时限。
2. 系统浏览器打开 `authorize_path`。服务端消费一次性票据，设置只在这个浏览器有效的 `__Host-onebridge-approve` cookie（HttpOnly、Secure、SameSite=Lax），跳转到本站的 `/auth/desktop?request=…`。待确认的请求有效 10 分钟，留出登录站点和收邮件的时间。
3. 浏览器没有登录站点时，路由守卫带着原地址转到登录页，登录后回到确认页。登录用站点现有的任何方式，人机验证在这一步完成。已经登录的直接看到确认页。
4. 确认页写明将以哪个账号登录，要用户点“允许”或“拒绝”，也可以换一个账号。页面调用需要站点会话的 `POST /api/v1/client/auth/browser/approve`。服务端核对 cookie 与请求里记下的浏览器标识，一致才原子消费请求。允许时生成 60 秒有效的一次性授权码，应答 `callback_url` 为 `onebridge://auth/callback?state=…&code=…`；拒绝时为 `…?state=…&error=access_denied`。页面只跟随以 `onebridge://auth/callback?` 开头的地址。
5. 桌面端核对 state，用 `oauth/exchange` 提交授权码和 verifier，`provider` 仍为 `browser`。服务端校验 PKCE 后重新读取账号，走与其他第一因素相同的收尾：账号状态、后台模式、TOTP。

几条边界：

- 确认只能在打开过票据的那个浏览器里做。把确认页的链接转发给别人或换一个浏览器打开，返回 403 `approval_browser_mismatch`，请求不被消费，原浏览器仍可答复。请求过期或已答复返回 410 `request_expired`。这个接口不用 401 表示请求失效，网页客户端把 401 当作站点会话过期。
- 授权码只有发起登录的桌面端能兑换，它绑定了那一次的 state 和 S256 challenge。授权码记的是确认时的账号编号，兑换时不带第三方身份，也不会新建账号。经浏览器确认的交接与第三方验证的交接互不通用，`provider` 对不上就拒绝。
- 这条路径的安全性与 GitHub、Google 的桌面登录相同：攻击者把自己发起的票据链接发给别人，对方即使点了允许，授权码也只会交给对方机器上的 `onebridge://` 处理程序，攻击者的桌面端拿不到。确认页的提示语针对的就是这种链接。
- 确认页在商业控制台的路由白名单里（`frontend/src/router/index.ts` 的 `consoleRoutes`）。不在名单里的登录后页面会被改去仪表盘，登录后就回不到确认页。
- 网页登录页在邮箱验证码模式下，腾讯云和阿里云的验证弹窗由验证码表单持有，页面上的 GitHub、Google 等按钮借它取得证明。

桌面端要做的是另一个仓库的一次发版：锁定 draft.6，请求带上新的版本头，`methods` 的 `browser_login` 为真时提供“在浏览器中登录”，`email_code` 为假时不显示原生的邮箱验证码表单，`password` 为假时不显示密码表单，放行 `provider` 为 `browser`，待完成状态按 `completes_in` 保留。服务端先发布，已发布的桌面端在此之前行为不变。

### 本地验证

```bash
cd backend && go test -count=1 -tags=unit ./internal/handler -run 'TestSignIn|TestDesktop'
python -B tools/onebridge/test_browser_login_contract.py -v
pnpm --dir frontend exec vitest run src/views/auth src/components/auth src/router
```

第一条用内存里的 Redis 和合成账号走完整条路径：发码前的证明、票据、cookie、确认、兑换、TOTP、过期和重放。第二条校验 draft.6 相对 draft.5 只改了登录接口，已发布客户端发的请求体仍然合法。第三条覆盖验证码表单、确认页和路由守卫。真实的人机验证控件只有在配置了提供方密钥的部署上才能走通，上线开启前要在那里用测试账号实测一遍。

## 账号密码

每个账号开户时都带一个没人知道的随机密码，用邮箱验证码开户和用 GitHub、Google 开户都一样，库里也不记账号有没有设过密码。密码是可选的第二种登录方式，注册时不要求设置。

| 入口 | 做法 |
| --- | --- |
| 网页登录页 | `/login` 和 `/register` 上有“邮箱验证码”和“密码”两个页签，默认是验证码。密码页签调用上游的 `POST /api/v1/auth/login`。站点开启了重置密码时，页签里显示“忘记密码，或还没设置？”，通向上游的 `/forgot-password` 和 `/reset-password`。没设过密码的人也可以从这里设第一个密码。 |
| 控制台“账号与安全” | 只有一个入口“设置 / 修改密码”，不问旧密码，所以忘了旧密码也能在这里改。`POST /api/v1/client/account/password/code` 向账号自己的登录邮箱发 6 位验证码，应答与 `email/send` 相同。`PUT /api/v1/client/account/password` 提交 `challenge_id`、`code` 和 `new_password`，成功后应答一组新的登录凭据，发起请求的页面保持登录。 |
| 桌面端 | 原生登录窗口原本就有密码页签，`methods` 的 `password` 为真时显示，调用同一个登录接口。设了密码就能用，不需要发版。 |

几条规则：

- 新密码至少 8 个字符，不超过 72 字节（bcrypt 的上限）。设置、重置、修改、注册和第三方登录补全资料时的新密码都按 8 位校验。登录表单仍按 6 位放行，早先 6 到 7 位的密码照常能登录。管理端替用户设密码的接口没有改，仍是上游的 6 位。
- 确认密码的验证码与登录验证码分开存放，互不通用（`authflow.PasswordChange`）。同一邮箱每小时 5 封的额度两者共用，两封之间的 60 秒间隔各算各的，刚用验证码登录的人可以立刻取确认密码的验证码。
- 验证码不对或已过期返回 422 `invalid_or_expired_code`。这个接口不用 401 表示验证码无效，网页客户端把 401 当作站点会话过期。密码不合规返回 400 `invalid_password`，不消耗验证码的尝试次数。发信失败返回 503 `email_unavailable`，这一次的验证码作废。
- 密码一变，这个账号此前的全部登录失效，包括其他浏览器和桌面端。这是上游的设计：登录凭据里的版本号由邮箱和密码哈希推出，另外撤销全部会话。接管工具用的设备 Key 不依赖它，不受影响。
- 同一邮箱的密码在 15 分钟内输错 10 次，这个邮箱的密码登录暂停 15 分钟，返回 429 `PASSWORD_LOGIN_PAUSED` 和 `Retry-After`。邮箱不分大小写；输对一次计数清零；没有账号的邮箱同样计数，应答看不出邮箱有没有注册。第三方登录绑定已有账号时同样要输这个账号的密码，那里的输错与登录页的合并计数，暂停期间也不受理。邮箱验证码登录不受暂停影响。经验证码设了新密码，或经重置链接重置之后，暂停立即解除。Redis 不可用时这一层不拦，路由前面按来源地址的限速照旧生效。
- `PUT /api/v1/client/account/password` 的请求体不进审计日志。

登录页的“忘记密码”链接由站点的“重置密码”开关控制，开关又要求先开启邮件验证。重置邮件里的链接只用站点配置的前端地址（`frontend_url`）拼接，不取请求头里的来源；没有配置时 `forgot-password` 返回 500。打开开关前先确认这一项已经配置。

### 本地验证

```bash
cd backend && go test -count=1 ./internal/clientbridge/authflow
cd backend && go test -count=1 -tags=unit ./internal/handler -run 'TestAccountPassword|TestPasswordSignIn|TestChoosingAPassword|TestPasswordResetLink'
pnpm --dir frontend exec vite build --outDir "$DIST" --emptyOutDir
cd backend && ONEBRIDGE_MODEL_E2E_DIST="$DIST" go test -count=1 -tags=unit ./internal/handler -run TestAccountPasswordBrowser -v
```

前两条用内存里的 Redis 和合成账号覆盖验证码的用途隔离、发信额度、设置与修改、输错暂停和重置链接。控制台里密码弹窗的各种提示由 `deploy/onebridge-site/console-v3-test.mjs` 覆盖，随[官网发布手册](public-site.md)的回归一起跑。

最后一条是浏览器实走，CI 不跑：在回环地址上用编译好的网页和网关自己的登录、设密码、重置处理函数走一遍，会话校验用正式的中间件。它依次做验证码开户、在控制台设密码、确认旧凭据失效而当前页面仍然登录、密码登录、输错后暂停而验证码照常能登、忘记密码页和重置页。邮件、时钟、公开设置和控制台里密码一行以外的账号数据是固定数据。真实的重置邮件要经过上游的邮件队列和发信服务，只能在配置了发信的部署上走通，上线打开开关后要用测试邮箱实测一遍。

## 设计基准与放行

Web 原始 HTML 作为本仓私有 `docs-local/onebridge/` 下的“完整版商业网页控制台原型”留存，SHA-256 为 `27a08c5f6f725698952a3c8897d3367bd6749f072c337bffe6014644e997f3b0`。布局、导航、表格与空态用于页面施工。原型的模拟订单、推广返佣和毛利数据各自以已放行的业务阶段为准。缓存未知显示未知，实付与赠额由服务端账本得出。

先在 CI 并行验证 draft.2 与 draft.3 的 schema、旧客户端和全新客户端，再用合成邮箱/提供方、真实测试 PostgreSQL 与 Redis 覆盖并发领取、复用邮箱、TOTP、重启、回调重放和签发失败。最后用部署方配置的 SMTP 与两家提供方的测试账号在 macOS、Windows 完成系统浏览器往返。记录版本与请求 ID。商用线路、实付和签名放行继续使用各自的验收记录。
