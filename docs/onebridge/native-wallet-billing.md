# 原生网关钱包计费

设备 Key 的请求可以交给 Sub2API 的原生网关处理：不再预先冻结额度，按上游回报的实际用量计价，请求结束后从 OneBridge 钱包扣款。这条路径由开关控制，默认关闭，打开后也只对名单内的账号和模型生效，其余请求仍走原来的预付冻结路径。

本页说明这条路径怎么开、钱怎么扣、同步上游时要核对什么。渠道价和各级倍率怎样算出金额见[渠道定价校验](native-pricing-vectors.md)。

## 哪些请求走这条路径

下面的条件全部满足时，请求交给原生网关。任何一条不满足，请求留在预付路径，行为与没有这项功能时相同。

| 条件 | 出处 |
|---|---|
| 配置 `onebridge.native_billing` 为 `true` | 启动配置 |
| Claude Code 的 `/v1/messages`，或 Codex 的 Responses 接口。控制台通用 Key 按请求的接口归入其中一种 | 入口 |
| 账号在 `ob_native_accounts` 里 | 灰度名单 |
| 请求的模型在 `ob_native_routes` 里，且在公开目录中处于已发布状态、适用工具包含当前工具 | 模型路由 |
| 路由指向的分组是启用中的标准（余额）分组 | `groups` |
| 这个设备绑定在该模型上没有独享线路 | 独享线路保留自己的预算 |

WorkBuddy 的 `/v1/chat/completions` 不走这条路径。

请求体按预付路径的同一套规则检查：允许的顶层字段、工具类型和内容块相同，不符合时返回 422，`reason` 为 `unsupported_budget_profile`。预付路径在此之外做的三件事，这条路径不做：

- 不要求请求带输出上限。输出上限按客户端写的原样转发，只有从未付过费账号的 Messages 请求会被改写，见“准入”。
- 不检查 `anthropic-version`。
- 不按名单筛选 `anthropic-beta`，`onebridge.blocked_anthropic_betas` 对这条路径不起作用。

后两项由原生网关按普通 Key 的方式处理。Codex 的 `client_metadata` 不转给上游，Responses 请求一律改为 `store: false`。

## 准入

按顺序检查，任何一步不通过都在入口结束，不会到达上游。

1. 钱包余额（实付加赠额）低于 `onebridge.native_minimum_balance` 时返回 402，`reason` 为 `insufficient_budget`。默认 1 元。
2. 从未付过费的账号，Messages 请求的 `max_tokens` 改写为不超过 `onebridge.native_unpaid_output_tokens`，默认 16000。已收现金（已入账的充值订单）大于已退款的账号视为付过费，第 2 步和第 4 步都不做。
3. 网关给不出这个模型的价格时返回 503。没有价格的模型放行后只能按 0 元记账，所以对所有账号都拒绝。
4. 从未付过费的账号，请求的花费上限不得超过余额，超过时返回 402。

### 从未付过费账号的输出上限

Claude Code 2.1.358 对现行模型每次都带 `max_tokens: 128000`。按这个上限估算，较贵模型的一次请求就超过试用赠额，账号一次都用不了。所以这类账号的 Messages 请求在转给上游之前改写 `max_tokens`：

- 请求自己带的上限是不超过配置值的正数时不动；缺省、0、负数、不是数字或超过配置值时，写成配置值。只改这一个字段，请求体其余部分和字段顺序不变。
- 请求带固定的 thinking 预算（`thinking.type` 为 `enabled`）且预算不小于配置值时返回 422，`reason` 为 `unsupported_budget_profile`：预算必须小于 `max_tokens`，改写之后上游会拒绝。`adaptive` 不受影响。
- 账号付过费之后，请求按客户端写的原样转发。

第 4 步的花费上限和原生网关的在途预留都从改写后的请求体里读输出上限，所以这类账号的 Messages 请求按配置值估算和预留，同时进行的几笔合计不超过余额。Redis 出错时预留不起作用，见下文。

这个上限由上游执行，网关自己不截断输出。上游不执行它时，实际输出可以超过估算，多出的部分记成欠费。接入一个上游之前要对它发一个很小的 `max_tokens`，确认回复的 `stop_reason` 是 `max_tokens` 并且输出停在上限处。thinking 用掉的 Token 也算在上限里。

回复停在上限处时，Claude Code 2.1.358 自己接着发下一笔请求把回复续完，用户看到的是一次正常结束的回答。两笔请求各自记账。这一点是用本地桩模拟截断验证的。

**Responses 请求不改写。** Codex 0.180.0 的请求不带输出上限，这条路径也不给它写：

- 回复停在上限处时，Codex 0.180.0 报 `Incomplete response returned, reason: max_output_tokens` 并结束整轮，被截断的那笔照常扣费。这也是用本地桩模拟截断验证的。
- 上游不一定执行 `max_output_tokens`。不执行时写了也不起作用。

所以从未付过费账号的 Codex 请求按没带上限处理：第 4 步的花费上限按最大输出估，见下文。请求自己带了 `max_output_tokens` 时按它估。

### 从未付过费账号的并发

这类账号同时进行的请求数上限是 `onebridge.native_unpaid_concurrency`，默认 2，付过费之后换成 `onebridge.native_concurrency`。超出的请求在网关排队，最多等 30 秒，等不到时以 429 的限流错误结束；排队的请求超过 20 笔时直接返回 429。流式请求在排队期间会收到心跳，这时响应已经以 200 开始，超时的错误在流里返回。

这一条不依赖上游是否执行输出上限。没带上限的请求在途预留只按 `default_max_tokens` 算，预留挡不住几笔同时进行的 Codex 请求，而并发上限把一次能同时花出去的钱限制在“并发数 × 单笔最坏情况”以内。

花费上限用在途预留的同一个估算：（请求体字节数 ÷ 4 × 输入价 + 输出上限 × 输出价）× 倍率。它与预留有两处不同：

- 输入 Token 数不封顶。预留默认封顶在 20 万。
- 请求没带输出上限（缺省、0 或负数）时，按 `billing.inflight_reservation.max_output_tokens` 算，默认 128000。预留在这种情况下按 `default_max_tokens` 算，默认 8192。这个配置项要不小于已路由模型里最大的输出上限。从未付过费账号的 Messages 请求到这一步都已带上限，这一条实际只落在 Codex 的请求上。

它仍然是估算，不是严格的上界：输入按基础输入价计，不含缓存写入的加价；字节数折算 Token 对中文偏低。差额记成欠费。

通过之后，原生网关照常做自己的余额检查和在途预留，读到的余额是钱包余额。付过费的账号同时进行的请求数上限是 `onebridge.native_concurrency`，默认 10，超出的请求排队等待。

在途预留在下面三种情况下不拦，几笔同时进行的请求合计因此可以超过余额，超出的部分记成欠费：

- 账号没有其他在途请求时，第一笔不论估算多大都放行。从未付过费的账号，这一笔已经过了第 4 步的检查。
- 读不到钱包或 Redis 出错时放行。
- 没带输出上限的请求只按 `default_max_tokens` 预留。Codex 的请求都是这样，所以从未付过费的账号同时发的两笔 Codex 请求合计仍可能超过余额，上界是两笔各自输出到模型上限。

其余情况下预留不够就拒绝，付过费的账号也一样：新请求的估算加上在途请求的预留超过余额时返回 403，消息是 `insufficient balance`。付过费账号的一笔大请求在途时，同账号的下一笔大请求可能因此被拒绝，前一笔结束后再发即可通过。`billing.inflight_reservation.max_reservation_usd` 可以给单笔预留封顶，它对所有账号生效，封顶之后从未付过费账号的预留也会低于估算。

## 扣款

- 扣款写成一条钱包流水，`kind` 为 `usage`，`operation_id` 为 `usage:<api_keys 行号>:<请求号>`。先扣赠额，赠额不够的部分扣实付。
- 实付可以被用量流水扣成负数，这就是欠费。只有用量流水可以做到，其他流水让实付低于 0 时数据库会拒绝。欠费记在钱包里，下一次充值先补上。
- 欠费期间：新请求在准入第 1 步被拒绝；预付路径也冻结不了额度；退款因为可退额不足被拒绝；账户页的可用额显示为 0。
- 同一个请求号只扣一次。请求号由服务端生成，客户端带不进来。
- 金额是用量记录里的 `actual_cost`，按 1 元等于 10⁸ 钱包单位换算。计费引擎把金额舍入到 8 位小数，换算没有余数。
- `users.balance` 不参与。没有钱包的账号（原生 API Key 用户）仍然扣 `users.balance`，行为不变。

### 扣款失败

请求结束之后才扣款，做不到先扣后放。扣款失败时重试，最多执行 3 次，几次合计不超过上游给单次扣款的 15 秒：数据库挂住时第一次就会用完这段时间，不再重试。重做结果一样的失败不重试，包括请求号缺失、指纹冲突、流水被数据库约束拒绝。重试对网关的每一笔扣款都生效，包括没有钱包的账号，也不看总开关。

仍然失败的，用量记录照常写入但 `actual_cost` 为 0，同时写一条错误日志 `usage billing failed, usage recorded without a charge`，带 `user_id`、`api_key_id`、`request_id`、`model` 和 `balance_cost`。补扣的金额以这条日志里的 `balance_cost` 为准，用量记录里已经是 0。

进程在响应结束之后、记账任务执行之前退出时，用量记录和扣款都不会写入，事后没有可以对账的记录。这是上游记账方式本身的性质，对所有 Key 都一样。

打开 `onebridge.native_billing` 时，下面三项不满足服务会拒绝启动，下一节表里的取值范围也在启动时检查：

- `gateway.usage_record.overflow_policy` 为 `sync`。其他策略在队列满时丢任务，丢掉的任务就是没人付费的请求。
- `run_mode` 为 `standard`。`simple` 模式整个跳过计费。
- `billing.inflight_reservation.enabled` 为 `true`。

## 配置与灰度

| 配置项 | 环境变量 | 默认 | 含义 |
|---|---|---|---|
| `onebridge.native_billing` | `ONEBRIDGE_NATIVE_BILLING` | `false` | 总开关 |
| `onebridge.native_minimum_balance` | `ONEBRIDGE_NATIVE_MINIMUM_BALANCE` | `1` | 准入的最低余额，单位元，必须大于 0 |
| `onebridge.native_concurrency` | `ONEBRIDGE_NATIVE_CONCURRENCY` | `10` | 付过费账号的并发上限，至少为 1 |
| `onebridge.native_unpaid_concurrency` | `ONEBRIDGE_NATIVE_UNPAID_CONCURRENCY` | `2` | 从未付过费账号的并发上限，至少为 1，不得大于 `native_concurrency` |
| `onebridge.native_unpaid_output_tokens` | `ONEBRIDGE_NATIVE_UNPAID_OUTPUT_TOKENS` | `16000` | 从未付过费账号的 Messages 请求的 `max_tokens` 上限，单位 Token，至少为 1024 |

`native_unpaid_output_tokens` 乘以已路由的 Messages 模型里最高的输出价和倍率，就是这类账号一次请求在输出上最多花的钱。它要明显小于试用赠额，否则赠额用掉一部分之后较贵的模型就发不出请求。

名单是两张表，迁移建表时都是空的。改动立即生效，不用重启。

```sql
-- 让一个账号走原生路径（账号必须已有钱包）
INSERT INTO ob_native_accounts(user_id) VALUES (1001);

-- 把一个目录模型指到它的零售分组
INSERT INTO ob_native_routes(model_id, group_id) VALUES ('example-model', 12);
```

一个模型只对应一个分组。同时给 Claude Code 和 Codex 用的模型也只要一行，原生网关会按分组平台转换协议。

加路由之前要确认三件事：分组所在的渠道给这个模型写了价格；分组下有可调度的上游账号；分组是标准分组且已启用。

**回退。** 从 `ob_native_accounts` 删掉账号，或关掉总开关，请求就回到预付路径。已经写入的用量流水是有效扣款，不用回滚。

## 内部身份

原生网关按 `api_keys` 的行号归集用量和去重，所以每个设备绑定在第一次走原生路径时会得到一行 `api_keys`，行号记在 `ob_device_bindings.api_key_id`。这一行不是凭据：状态是 `disabled`，密钥是随机生成的，不在任何地方出现。钱包账号不能自己创建网关 Key 的限制没有放开，只有 OneBridge 在事务里设置 `onebridge.managed_key` 之后才能写这一行。

请求上下文里的身份由入口当场构造，内容与原生鉴权写入的一致：Key、用户、分组、并发上限和角色。分组取自模型路由，所以一个设备可以用到所有已路由的模型。

## 同步上游时要核对的地方

这项功能改动了 Sub2API 的几处核心代码。每次同步上游后逐项核对，并跑下一节的测试。

| 文件 | 改动 | 核对什么 |
|---|---|---|
| `backend/internal/repository/usage_billing_repo.go` | 扣余额之前先尝试扣钱包 | 余额扣款的入口是否还在同一处，有没有新增第二条扣余额的路径 |
| `backend/internal/repository/usage_billing_batch_repo.go` | 批量扣款同样先尝试扣钱包 | 同上 |
| `backend/internal/service/billing_cache_service.go` | `GetUserBalance` 开头读钱包 | 网关路径上读余额是否仍然只经过这一个函数 |
| `backend/internal/service/gateway_usage_billing.go` | 扣款改为带重试的调用 | 扣款失败后的处理有没有变化 |
| `backend/internal/server/routes/gateway.go` | 已交给原生网关的设备 Key 跳过 Key 鉴权 | 鉴权之后的中间件链有没有新增依赖鉴权结果的环节 |
| `backend/internal/server/middleware/onebridge_identity.go` | 对照 `api_key_auth.go` 写入请求上下文 | 上游鉴权新写入上下文的内容要在这里补上 |

上游的测试改了五处断言：`usage_billing_repo_unit_test.go` 里三处多了一次查钱包的预期，`gateway_record_usage_test.go` 和 `openai_gateway_record_usage_test.go` 里扣款失败的调用次数从 1 改为重试次数。

## 测试

整条链路的测试启动完整的服务，连真实的 PostgreSQL 和 Redis，上游用本地桩代替，不发任何真实模型请求。它需要 Docker。

```bash
cd backend && go test -count=1 -tags=integration ./cmd/server/ -run TestOneBridgeNativeGateway
```

它覆盖：赠额先扣、流式与非流式金额一致、欠费后下一次请求被拒绝、从未付费账号按花费上限拦截、从未付费账号的 `max_tokens` 上限写进转给上游的请求而付费后原样转发、没带输出上限的请求按最大输出估算且转发时不加上限、在途请求的预留计入余额、未定价模型不放行、扣款失败后重试且只扣一次、并行请求各扣一次、付过费与从未付费账号各自的并发上限、通用 Key 两种协议共用一个身份、设备绑定的 `api_keys` 行不能当 Key 用、未入名单的账号留在预付路径。

钱包扣款本身的测试也用 Testcontainers：

```bash
cd backend && go test -count=1 -tags=integration ./internal/repository/ -run 'TestOneBridgeWalletUsage|TestUsageBillingRepository'
```

入口的判断和交接用一个现成的 PostgreSQL，通过 `ONEBRIDGE_TEST_DATABASE_URL` 指给测试，每个测试在自己的 schema 里建表。没有这个变量时测试会跳过。CI 里的连接串见 [OneBridge 专项 CI](../../.github/workflows/onebridge-contract.yml)。

```bash
cd backend && ONEBRIDGE_TEST_DATABASE_URL=postgresql://... go test -count=1 -tags=integration ./internal/clientbridge/ -run '^TestNative'
```

```bash
cd backend && ONEBRIDGE_TEST_DATABASE_URL=postgresql://... go test -count=1 -tags=integration ./internal/handler/ -run '^TestManagedGatewayNative'
```

余额读取、花费上限估算（含没带输出上限时按最大输出估）、扣款重试和配置项的取值检查是单元测试，随 `make -C backend test-unit` 执行。

## 还没有做的

- 原生路径的请求体仍按预付路径的规则拒绝，功能还没有放开。Claude Code 2.1.358 的默认请求带 `context_management`（清理 thinking 的上下文编辑），会被拒绝两次，之后客户端自己去掉这个字段和对应的 beta 再发，请求才通过。
- 输出上限靠上游执行。上游不执行时，从未付费账号的实际花费可以超过估算，网关目前不会自己截断输出。
- 从未付费账号的 Codex 请求靠并发上限约束，不靠预留：没带输出上限的请求预留只按 `default_max_tokens` 算，同时进行的两笔合计可以超过余额。逐笔的检查仍按最大输出估算。
- 回复停在输出上限处之后两个工具的表现，只用本地桩模拟过，还没有对真实上游跑过。
- 用量流水还没有进入运营收入报表，账户页也还不展示欠费金额。
- 扣款最终失败后的补扣工具和每日欠费清单。
- 真实工具的验证只做了一部分。Claude Code 2.1.358 和 Codex 0.180.0 已经对真实上游跑通流式回复、5 分钟缓存的写入与读取和多轮工具调用，每笔扣款与按上游用量手算的金额一致。还没有覆盖 1 小时缓存写入、非流式回复、长回复和长 thinking。
