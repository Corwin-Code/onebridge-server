# 官网、网页会话、咨询与价目发布

官网 `/pricing`、控制台公开价目和首页估算器读取同一份发布数据。价目页和控制台公开价目并列展示输入、缓存读取、缓存写入和输出四项单价，按用量后付的模型在行下另列保留更久的缓存写入价、长提示词分档和加价时段。首页估算器只按输入、缓存读取和输出估算。空目录保持为空，只有运营人员明确发布才会产生可调用模型。

## 统一价目表

迁移 269 保留 `public_pricing_catalog` 中的模型身份和历史发布凭证，软删除缺少计费快照的旧展示行。公开列表要求已发布、存在本版计费快照，且至少一个绑定分组具有可用账号。下架和删除立即停止新请求。同名重建复用身份，清空旧绑定和价格，已经结算的账目按原版本查询。

[目录接口契约](../../contracts/onebridge/model-catalog.openapi.json)使用人民币元／百万 Token，金额为十进制字符串。输入、缓存读取、输出和缓存写入分别计价，新增和编辑时四项都要填写。输入与输出大于零，缓存读取和缓存写入可以填 0，缺少任何一项返回 422 `invalid_model_price`，运营控制台也不再代填。缓存写入按所填单价计费，5 分钟与 1 小时两档写入同价，定价时以上游较高的一档为准。旧版 `GET /api/public/pricing` 和 `GET /api/v1/onebridge/prices` 继续从同一目录生成。`?view=website` 也只返回可调用项。

以上是预付路径的模型。按用量后付的模型（列入原生线路、总开关打开）在公开目录里的价格由计费引擎现算，手填的四个单价不再展示：金额至多六位小数，两档写入价分开列出，并带分档和时段。目录契约为 2.0.0，取价方式和要留意的几点见[原生网关钱包计费](native-wallet-billing.md#公开价目)。

已保存的价格不会被改写。升级后用只读查询列出缓存写入单价为 0 的已上架模型，逐个确认是否有意为之，需要调整的在控制台改价后重新发布。

```sql
SELECT model_id, tools, input_price_cny, cache_write_price_cny
FROM public_pricing_catalog
WHERE status = 'published' AND cache_write_price_cny = 0
ORDER BY model_id;
```

下面各条里的冻结、待核、封顶、并发和回收规则针对预付路径。按用量后付的请求不冻结，请求结束后按实际用量扣款，准入、并发和欠费规则见[原生网关钱包计费](native-wallet-billing.md)。

- `GET /api/v1/public/models` 返回 `data.catalog_version` 与 `data.items`，响应带 `Cache-Control: no-cache` 和 `ETag`。复用缓存时发送 `If-None-Match`，未变化返回空体 304。可用账号变化也会改变 ETag。官网、用户控制台和桌面端在启动时拉取，默认每 10 分钟刷新，重新激活时距离上次拉取至少 5 分钟才刷新，也可手动刷新。
- `GET /api/v1/public/models/events` 是匿名事件流，首次连接和发布版本变化时只发送版本号。接收方发现版本变化后立即重新校验价目。连接中断时保留定时刷新并重连。下架或删除后，网关依据当前发布状态拒绝新调用，在途请求沿用已冻结的价格。
- 运营席位可从 `GET /api/admin/models` 读取版本与草稿，从 `GET /api/admin/model-route-options` 读取可用分组。`POST /api/admin/models` 新增，`PUT /api/admin/models/{id}` 编辑，`PUT /api/admin/models/{id}/routes` 替换绑定。优先级 1 为主力，其他按数字升序备用。每条映射可记录内部成本，仅运营席位可见。
- `POST /api/admin/models/publish` 提交 `expected_version`，指定 `model_ids` 时上架选中模型，省略时按草稿状态统一发布。发布在单个事务中生成绑定和价格快照、递增版本并在提交后通知各实例清理内存缓存。版本过期返回 409。`POST /api/admin/models/{id}/unpublish` 与 `DELETE /api/admin/models/{id}` 在查询参数中传入 `expected_version`。
- 商业请求先冻结余额，按发起时的价格与最终 usage 结算。冻结额是预估上界，不是扣款上限。回执金额超过冻结额时，超出部分只从尚未冻结的可用余额补扣，赠额仅在开放试用的线路上动用，其他在途请求的冻结不受影响。可用余额不足时差额由平台承担，线路继续服务，预留记 `insufficient_available_balance` 并写入 `ob_receipt_discrepancies`。补扣额记入 `additional_units`，回执原值记入 `reported_units`，单笔由平台承担的差额为 `reported_units - captured_units`。回执缺失的请求单独保留冻结，其他请求可用剩余余额。独享验证线路仍隔离运行，扣款封顶于冻结额，回执超界时停用线路。[独享线路的结算](private-routes.md)
- 预付路径的目录线路每个模型只有一档价格。Claude Code 请求的 `anthropic-beta` 中，名称以 `onebridge.blocked_anthropic_betas` 所列前缀开头的项不转发给上游，其余原样转发，请求照常进行。默认前缀为 `context-1m-` 和 `fast-mode-`，对应上游另行定价的长上下文与加速输出。请求头分多行发送时逐行处理，匹配不区分大小写。环境变量 `ONEBRIDGE_BLOCKED_ANTHROPIC_BETAS` 用逗号分隔多个前缀。上游新增按请求头另行定价的能力时，先把对应前缀加入列表再开放。
- Messages 请求的 `thinking` 按 V1 契约接受三种写法：`enabled` 带不低于 1024 的 `budget_tokens`，`disabled`，以及不带预算的 `adaptive`。思考内容计入输出，受 `max_tokens` 限制，冻结额已经覆盖。固定预算会抬高输出上限的下限，另外两种不改变上限。`adaptive` 同时带 `budget_tokens` 返回 422 `unsupported_budget_profile`。
- 客户端中途断开不取消已派发的上游调用。网关停止向客户端转发，继续读取到终态 usage 并照常结算。断开后最多再读 10 分钟（`orphanedSendLimit`），到时仍无终态才转入待核。同一账户最多 10 个商业请求同时在途（`openSendLimit`），超出时在冻结前返回 429 `concurrency_limited`。在途只统计近一小时内创建、尚未结束的预留，待核预留不占名额。
- Redis 按用户、模型和会话绑定分组与账号，优先采用 `prompt_cache_key`，其次采用会话标识，缺省按用户与模型区分。两级绑定每次续期 15 分钟。先在组内更换繁忙账号，分组连续 3 次 5xx、429、超时或连接失败后冷却 60 秒。对应配置为 `onebridge.breaker_failures` 和 `onebridge.breaker_cooldown_seconds`。未输出且无副作用的请求允许安全重试，多个发送记录共用一次冻结。冷却结束后已有会话保持原绑定。
- 未能发出的请求不进入待核。网关把取得上游连接或开始读取请求体视为已发出，域名解析、主机校验、拨号和 TLS 握手阶段的失败都早于这两个信号。这类失败计入分组熔断并换账号重发，带 `store` 的请求同样可以重发。无线路可换时发送记录标为 `failed`，冻结立即释放。已发出但响应丢失的请求也计入熔断，但不重发，冻结保留待核。网关自己结束的发送不计入熔断。
- 回收任务每 2 秒运行一次，到核账期限的预留照常释放。创建超过 15 分钟（`idleHoldLimit`）且没有在途请求的预留提前释放，包括从未派发的预留，以及目录线路上全部发送记录都是 `failed` 或 `retryable` 的预留。待核预留仍等到期限。单条预留释放失败不影响同批其余预留，错误汇总后返回。

离线验收使用独立 PostgreSQL 和 Redis。`.github/workflows/onebridge-contract.yml` 包含空库和升级迁移、目录生命周期、粘性与故障切换、在途改价、钱包与营收回归。网关测试使用合成的本地响应，不向真实模型发送请求。

四端浏览器验收使用 `ONEBRIDGE_MODEL_E2E_DIST` 指向 Vue 构建目录，`ONEBRIDGE_E2E_SITE` 指向官网构建目录，`ONEBRIDGE_E2E_DESKTOP` 指向桌面渲染器构建目录。设置上述变量和临时测试库后，在 `backend` 运行 `go test -race -count=1 -tags=integration ./internal/handler -run '^TestOperatorModelsBrowser$' -v`。可指定 `ONEBRIDGE_E2E_EVIDENCE` 保存截图。Playwright 通过回环地址访问真实管理、价目、版本通知和计费接口，模拟登录外壳、桌面原生通信和模型响应。桌面原生 HTTP 读取、条件请求和通知接收另由 Rust 测试覆盖。

## 会话与权限

| 类型 | 有效期和撤销 |
| --- | --- |
| 官网与控制台 | 访问 JWT 为 15 分钟，Redis 将同一登录会话的闲置期限维护为 30 天。有效账户操作或用户交互续期，后台查询状态、咨询轮询和单纯换取 JWT 沿用原期限。 |
| 桌面登录 | 刷新凭据由原有系统钥匙串托管，使用同一 30 天闲置策略。 |
| 工具专用密钥 | 有效绑定无自动到期时间，用户可轮换或吊销。过去已失效和已吊销的绑定保留原状态。 |

官网通过 API 域的同源会话页取得登录状态。消息通道校验父窗口与来源，身份结果只包含展示需要的字段。退出时服务端先撤销当前会话和其刷新令牌，API 域清除认证存储及 OAuth Cookie，官网清除本域认证存储。另一台设备的独立会话继续可用。

运营席位由 `ob_console_operator` 的单条记录指定。部署时按已核实的活动管理员用户 ID 配置。管理模板、客服收件箱和价目草稿均在服务端验证该席位和管理员角色。技术支持邮箱统一为 `superagi.ai@gmail.com`。

### 访客咨询与续期失败

在 API 域的会话页完成身份确认后再读取咨询记录。访问凭据被拒且无续期凭据，或续期也返回 401 时，只清理仍与请求前一致的失效登录信息。遇到超时、限流、5xx 或其他标签页刚完成登录时，不清理该登录。禁止把会员的待发消息自动改用访客身份重发。

首次打开抽屉时，浏览器生成 32 字节随机访客凭据，保存在 API 域的本地存储。浏览器禁用存储时只能在当前页面内使用。首次发消息时，服务端在同一事务写入会话和消息，避免空会话占用客服收件箱。访客刷新页面后沿用同一凭据，管理员只看到访客编号。排查时只汇总请求路径和状态码，不记录凭据或会话正文。

## 接口与数据边界

| 接口 | 调用身份与行为 |
| --- | --- |
| `GET /api/public/pricing` | 匿名可读。返回 `pricing_version` 和已开放的 `items`，每个模型只有一行，内容与 `GET /api/v1/public/models` 相同。单价是十进制字符串，预付模型两位小数，按用量后付的模型至多六位，单位为人民币元／百万 Token。 |
| `GET/POST /api/support/messages` | 已登录用户绑定服务端邮箱，访客凭浏览器生成的随机凭据找回对话。数据库只存访客凭据摘要。提交消息使用 `operation_id` 幂等，读取使用 `after` 游标。 |
| `GET /api/admin/support/sessions` | 运营席位按最近活动读取会话，列表包含未读数和最新消息预览。读写消息、已读、关闭、重新打开分别使用 `/:session/messages`、`/:session/read`、`/:session/close`、`/:session/reopen`。 |
| `GET /api/admin/models` | 运营席位读取可编辑行。`published_model_ids` 来自当前生效快照，`pending_model_ids` 标记有待发布修改的模型。同一模型可能同时出现在两个集合。 |
| `GET /api/admin/model-route-options` | 返回可绑定分组、协议类型与可用账号数。 |
| `POST /api/admin/models/workbuddy` | [指定分组发布或按版本撤回 Gemini 和 DeepSeek](workbuddy-models.md)，不修改其他模型。 |
| `POST /api/admin/models/publish` | 使用列表的 `catalog_version` 作为 `expected_version`，一次提交所有待发布修改。版本过期返回 `409`，需刷新后重新核对。 |

输入、缓存读取、输出分别按启用分组去重计算。美元采购价按计费版本锁定汇率换算，人民币采购价按面值计算。每项以十进制定点数求均值、乘二，再四舍五入到分。管理员确认价格后，数据库在同一事务写入展示价与发布版本，并为开放且具备可售线路的模型写入实际计费快照，账本继续使用每元一亿单位。冻结、流式结算与历史对账引用各自的不可变计费版本。暂停或隐藏模型保留历史账目。

## 控制台账号与密钥

- 账号编辑和历史个人设置书签进入 `/dashboard?tab=account`。网页会话通过 `GET/PUT /api/v1/client/account/profile` 读取或更改昵称与头像。头像上传使用有大小和尺寸上限的 PNG 或 JPEG。
- Google、GitHub 绑定从已登录的 `POST /api/v1/client/account/bindings/:provider/start` 开始。浏览器用同一个一次性状态进入供应商回调，回到控制台后，由发起绑定的账号调用 `POST /api/v1/client/account/bindings/complete`。解除绑定使用同一资源的 DELETE，保留最后一种登录方式。
- `GET/PUT /api/v1/client/account/balance-alert` 使用人民币分保存阈值。用户开启后，控制台在可用余额低于阈值时显示提醒。默认阈值为 5,000 分。
- `POST /api/v1/client/api-keys` 需要用途名称和 UUID 幂等键。签发结果只在确认窗口显示，列表只读元数据。通用密钥按最终请求协议进入同样的冻结、封顶、结算和吊销检查。原桌面绑定接口继续按工具隔离。
- 单笔扣除已成功退款的实付金额满 50,000 分即可登记开票，退款在途时等渠道回执。官网提供悬浮客服；控制台用户从侧栏打开咨询，运营席位在收件箱回复。

## 发布复验

1. 运行 OneBridge PostgreSQL 集成作业，从空库和已有库执行迁移，复验价目并发发布、旧预留结算和 Redis 闲置／登出语义。
2. 用浏览器在 1440×900 与 1280×800 下比较两份已批准原型。以游客、会员和运营席位分别打开双域名页面，核对七列表头、账户菜单、两层页脚和静态状态标签。
3. 在隔离环境发送一条咨询，确认后台未读、已读、回复、关闭、拒绝向已关闭会话发信和重新打开，记录浏览器实收到达时间。使用至少两条可开通模型，修改一项单价并隐藏另一项，核对公开 API、官网与计费快照。
4. 生产切换前备份数据库和 Caddyfile，验证候选镜像、HTTPS、OAuth 路由和 `session_id`。对外价目只发布经核价的真实记录。生产验证保留 HTTP 状态、版本、数量和耗时，不保存凭据或会话内容。

## 管理员端验收

「模型与价目管理」在右侧抽屉中编辑。试算使用主力成本，或逐项选取各启用组的最高成本，倍数可在 1.6 至 2.0 间按 0.1 调整，结果按分四舍五入。没有填写的写入成本保留原有写入价。试算后可以手工改价。保存变更后再点击「保存并发布生效」。下架和确认删除立即生效。

`deploy/onebridge-site/console/` 保存源文件。构建后用 `console-assets.py` 核对 `frontend/public/site-assets/` 的离线副本。`portal_operator.html` 由受保护的管理接口提供。控制台内层通过 MessagePort 请求 Vue 宿主调用管理接口。

在隔离的本机测试副本中先构建控制台资产和 Vue 应用。设置 `ONEBRIDGE_TEST_DATABASE_URL` 指向可创建临时 schema 的测试库，`ONEBRIDGE_MODEL_E2E_DIST` 指向 Vue 构建输出的绝对路径。可用 `ONEBRIDGE_E2E_EVIDENCE` 指定临时截图目录。进入 `backend` 运行以下命令。

```sh
go test -count=1 -race -tags=integration ./internal/handler -run '^TestOperatorModelsBrowser$' -v
```

两种视口各用独立的 PostgreSQL schema。浏览器使用合成身份和外围页面数据，真实执行 Vue 宿主、控制台、管理员权限检查、模型读写、发布和公开目录查询。验证从空目录到同名重建的五次版本变更，并检查滚动宽度、输入框聚焦、金额间距及控制台错误。
