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

请求体的校验规则与预付路径是同一套，同一个请求在两条路径上被拒绝的原因相同。Codex 的 `client_metadata` 不转给上游，Responses 请求一律改为 `store: false`。

## 准入

按顺序检查，任何一步不通过都在入口结束，不会到达上游。

1. 钱包余额（实付加赠额）低于 `onebridge.native_minimum_balance` 时返回 402，`reason` 为 `insufficient_budget`。默认 1 元。
2. 网关给不出这个模型的价格时返回 503。没有价格的模型放行后只能按 0 元记账，所以对所有账号都拒绝。
3. 从未付过费的账号，请求的花费上限不得超过余额，超过时返回 402。花费上限用在途预留的同一个估算，只是输入 Token 数不封顶。已收现金（已入账的充值订单）大于已退款的账号视为付过费，不做这项检查。

通过之后，原生网关照常做自己的余额检查和在途预留，读到的余额是钱包余额。同一账号同时进行的请求数上限是 `onebridge.native_concurrency`，默认 10，超出的请求排队等待。

## 扣款

- 扣款写成一条钱包流水，`kind` 为 `usage`，`operation_id` 为 `usage:<api_keys 行号>:<请求号>`。先扣赠额，赠额不够的部分扣实付。
- 实付可以被用量流水扣成负数，这就是欠费。只有用量流水可以做到，其他流水让实付低于 0 时数据库会拒绝。欠费记在钱包里，下一次充值先补上。
- 欠费期间：新请求在准入第 1 步被拒绝；预付路径也冻结不了额度；退款因为可退额不足被拒绝；账户页的可用额显示为 0。
- 同一个请求号只扣一次。请求号由服务端生成，客户端带不进来。
- 金额是用量记录里的 `actual_cost`，按 1 元等于 10⁸ 钱包单位换算。计费引擎把金额舍入到 8 位小数，换算没有余数。
- `users.balance` 不参与。没有钱包的账号（原生 API Key 用户）仍然扣 `users.balance`，行为不变。

### 扣款失败

请求结束之后才扣款，做不到先扣后放。扣款失败时重试，一共执行 3 次。仍然失败的，用量记录照常写入但 `actual_cost` 为 0，同时写一条错误日志 `usage billing failed, usage recorded without a charge`，带 `user_id`、`api_key_id`、`request_id`、`model` 和 `balance_cost`。对账时按“用量记录有、钱包流水没有”找出来补扣。

用量记录队列的溢出策略只有 `sync` 不丢任务。打开 `onebridge.native_billing` 时，`gateway.usage_record.overflow_policy` 不是 `sync` 服务会拒绝启动。

## 配置与灰度

| 配置项 | 环境变量 | 默认 | 含义 |
|---|---|---|---|
| `onebridge.native_billing` | `ONEBRIDGE_NATIVE_BILLING` | `false` | 总开关 |
| `onebridge.native_minimum_balance` | `ONEBRIDGE_NATIVE_MINIMUM_BALANCE` | `1` | 准入的最低余额，单位元，必须大于 0 |
| `onebridge.native_concurrency` | `ONEBRIDGE_NATIVE_CONCURRENCY` | `10` | 单个账号的并发上限，至少为 1 |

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

它覆盖：赠额先扣、流式与非流式金额一致、欠费后下一次请求被拒绝、从未付费账号按花费上限拦截、未定价模型不放行、扣款失败后重试且只扣一次、并行请求各扣一次、并发上限、通用 Key 两种协议共用一个身份、未入名单的账号留在预付路径。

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

余额读取、花费上限估算和扣款重试是单元测试，随 `make -C backend test-unit` 执行。

## 还没有做的

- 原生路径上的功能准入（哪些请求字段和 beta 放行）仍沿用预付路径的规则。
- 用量流水还没有进入运营收入报表，账户页也还不展示欠费金额。
- 扣款最终失败后的补扣工具和每日欠费清单。
- 用真实的 Claude Code 和 Codex 走一遍。
