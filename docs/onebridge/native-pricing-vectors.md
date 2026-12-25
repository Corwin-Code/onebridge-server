# 渠道定价校验

`TestOneBridgePricingVectors` 用固定用量核对 Sub2API 计费引擎算出的三个金额。它只读一份 JSON，不连数据库，不发模型请求，不改变任何运行时行为。改渠道价、分组倍率、账号倍率之前，以及每次同步上游之后，用它确认金额没有变。

| 金额 | 取自用量记录 | 含义 |
|---|---|---|
| `list` | `total_cost` | 乘任何倍率之前的金额，含分档和时段倍率 |
| `charge` | `actual_cost` | 用户实扣。发给余额扣款的金额是它舍入到 8 位小数的结果 |
| `cost` | `COALESCE(account_stats_cost, total_cost) × account_rate_multiplier` | 上游账号的成本，与运营报表同一口径 |

每条用例把一份上游原样的 `usage` 对象交给网关自己的用量解析，再走 `RecordUsage`，最后比较用量记录和扣款指令。`gateway` 取 `messages` 时走 Anthropic 用量形状和 `GatewayService`，取 `responses` 时走 OpenAI 用量形状和 `OpenAIGatewayService`。

## 运行

```bash
cd backend && go test -tags=unit ./internal/service/ -run TestOneBridgePricingVectors -count=1
```

不带环境变量时读仓内样例 [`onebridge_pricing_vectors.json`](../../backend/internal/service/testdata/onebridge_pricing_vectors.json)，CI 的单元测试会一并执行。样例里的模型价取自仓内自带价格表，分组和账号倍率是编的。

真实的渠道价和倍率含采购信息，放在 Git 忽略的 `docs-local/`，用绝对路径指给测试：

```bash
cd backend && ONEBRIDGE_PRICING_VECTORS=/绝对路径/vectors.json go test -tags=unit ./internal/service/ -run TestOneBridgePricingVectors -count=1
```

失败时每条用例列出对不上的金额，`file` 是文件里写的，`computed` 是引擎算出的。

## 文件格式

价格一律按每百万 Token 填，与管理端渠道表单一致，测试按表单的换算规则转成每 Token 价。文件里出现未知字段会直接报错，避免拼错的价格键被当成“没填”。

| 段 | 字段 |
|---|---|
| `catalogs` | 每条用例对列出的每种价格表各跑一遍。`bundled` 加载仓内自带价格表，`none` 只留代码内置的兜底价。两种结果相同，说明这条渠道价不依赖价格表。线上的价格表会从远程刷新 |
| `groups` | `name`、`platform`、`rate_multiplier`、`long_context_pricing_enabled` |
| `accounts` | `name`、`platform`、`type`、`rate_multiplier`、`extra` |
| `channels` | `name`、`platform`、`groups`、`restrict_models`、`apply_pricing_to_account_stats`、`model_pricing` |
| `model_pricing` 的每项 | `models`、`input`、`output`、`cache_write`、`cache_write_1h`、`cache_write_12h`、`cache_read`、`intervals`、`time_pricing` |
| `intervals` 的每项 | `min_tokens`、`max_tokens`（`null` 表示不设上限），以及同一组价格字段 |
| `cases` | `name`、`gateway`、`group`、`account`、`model`、`at`（带时区的时刻，决定时段倍率）、`usage`、`list`、`charge`、`cost` |
| `unlisted` | `group`、`model`。断言该分组所在渠道拒绝这个模型 |

期望金额要独立算出来再填，不要从测试输出里抄。

## 样例固定下来的引擎行为

配置渠道时要按这些行为来写。上游同步后样例失败，先看是哪一条变了。

- 分档区间左开右闭。提示长度刚好等于上限时留在低档，多一个 Token 整笔进高档。
- 提示长度是输入、缓存写入、缓存读取三项之和，输出不计入。
- OpenAI 的 `input_tokens` 已含缓存读取和写入，计费时拆成互不重叠的几项。
- Claude 上游只报写入总数、不报 5 分钟和 1 小时各多少时，按 5 分钟价计。
- 渠道写了 `cache_write` 但没写 `cache_write_12h` 时，12 小时写入按 `cache_write` 计，不会自动取输入价的 2.5 倍。
- 分组关闭长上下文分档后，不论提示多长都按最低档计。
- 时段倍率按渠道配置的时区判断，时段左闭右开，可限定工作日。渠道打开“把定价应用到账号统计”时，成本跟着时段倍率走。
- 价格表里没有的模型，渠道价写全后完全按渠道价计。
- 渠道打开限制模型后，没有定价条目的模型被拒绝。

## 没有覆盖的

快速模式和优先档、按次计费的工具、图片与音视频、订阅额度和 API Key 配额、数据库里的余额变化都不在这份测试里。真实客户端与真实上游的联调另行安排。
