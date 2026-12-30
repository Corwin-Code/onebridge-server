# 原生网关钱包计费

Claude Code、Codex 和 WorkBuddy 的设备 Key 请求由 Sub2API 的原生网关处理：不预先冻结额度，按上游回报的实际用量计价，请求结束后从 OneBridge 钱包扣款。所有账号、三个工具都走这条路径，没有开关，也不用逐个开通。它是设备 Key 请求唯一的路径：早先先冻结后结算的预付路径和建在它上面的独享试点线路已经删除，见[预付路径留下的东西](#预付路径留下的东西)。

本页说明模型怎么上这条路径、钱怎么扣、同步上游时要核对什么。渠道价和各级倍率怎样算出金额见[渠道定价校验](native-pricing-vectors.md)。

## 哪些请求走这条路径

Claude Code 的 `/v1/messages`、`/v1/messages/count_tokens`，Codex 的 Responses 接口（含 `/responses/compact`），以及 WorkBuddy 的 `/v1/chat/completions`，都交给原生网关，每个账号都一样。控制台通用 Key 按请求的接口归入其中一种。

请求的模型要满足下表才提供。不满足时返回 503，`reason` 为 `service_unavailable`，三个工具都一样，没有别的路径接手。

| 条件 | 出处 |
|---|---|
| 模型在 `ob_native_routes` 里，且在公开目录中处于已发布状态、适用工具包含当前工具 | 模型路由 |
| 路由指向的分组是启用中的标准（余额）分组 | `groups` |
| 计费引擎给得出目录写得出的价格 | 见[公开价目](#公开价目) |

账户被授权了某个模型的专属分组时，这个模型从专属分组提供，上表里的分组指的就是它，见[专属分组](#专属分组)。

`/v1/messages/count_tokens` 和 `/responses/compact` 与普通请求一样提供。工具与接口对不上的请求（例如 Codex 的设备 Key 请求 `/v1/messages`）返回 403，`reason` 为 `wrong_device_tool`。Responses 的 WebSocket 和 `/responses/input_tokens` 两条路径都不提供。

入口对请求本身管得很少：

- 不要求请求带输出上限。输出上限按客户端写的原样转发，只有从未付过费账号的 Messages 请求会被改写，见“准入”。
- `anthropic-version` 和 `anthropic-beta` 由原生网关按普通 Key 的方式处理，入口不检查也不筛选。

### WorkBuddy 的聊天请求

WorkBuddy 说的是 Chat Completions。入口把请求原样交给原生网关的聊天接口，由网关按上游账号的能力决定怎么发：

- 上游账号有 Responses 接口时，网关把请求转换成 Responses 请求，再把回复转换回聊天格式。同时开给 Codex 的模型就是这样服务的，和 Codex 用同一个分组、同一个价。
- 上游账号只有聊天接口时，请求原样转发。多数只开给 WorkBuddy 的模型是这种情况，账号上要把“Responses API 支持”设成“强制 Chat Completions”，见[让一个模型上这条路径](#让一个模型上这条路径)。

入口对聊天请求只做三件事：过功能门的 `chat` 名单；客户端自己写了 `store` 时改成 `false`，没写的不加这个字段；读出输出上限用来估花费。`max_completion_tokens` 和 `max_tokens` 两个字段都可以写上限，两个都写时按较大的估。其余字段不看也不改，`thinking` 等字段一律原样转给上游。

客户端要留意两处：

- 流式回复的末尾总有一个带 `usage` 的块，客户端没要求（`stream_options.include_usage`）时也有。网关要靠它计费，向上游强制要了用量，并把它原样带给客户端。
- 被拒绝时的 `reason`：余额不足 402 `insufficient_budget`，功能门 422 `unsupported_feature`，模型没有列出或给不出价 503 `service_unavailable`。

**上游不回报用量时不扣费。** 网关按回复里的 `usage` 计费，上游没给时写一条 Token 为零的用量记录，这一笔不收钱，也不报错。所以一个模型列入之前，要对它的上游各发一笔流式和非流式的小请求，确认两种回复都带 `usage`；对不上的模型不列入。

聊天回复不报告上游执行了什么工具。客户端用顶层的 `web_search_options` 让上游搜索时，搜索次数只在供应商的账单里，[对账](#对账)的那张表记不到它。要禁掉时在 `chat` 名单的 `refuse` 里加 `web_search_options`。

## 功能门

请求不套用字段白名单。客户端要什么就原样转给上游，由上游决定提供不提供，入口不认识的新字段和新工具类型也一样。Claude Code 自带的网页搜索、服务端压缩、`fallbacks`、advisor、快速模式和优先档都在其中。功能门留下来当刹车：某一项的成本失控时，用名单把它单独禁掉，不用发版。

### 放行的代价

原生网关按上游回报的用量合计和模型单价计费。快速模式（`speed: fast`）和 `service_tier` 的各档，计费引擎按档位倍率计价，倍率可以在渠道定价里改；上游回报实际没用上那一档时按标准价。下面四样上游会向运营方收，却算不进用户的这一笔：

- 上游执行的工具按次数另收的钱，如网页搜索。
- 代码执行按容器时长收的钱。
- `usage.iterations` 里另起的模型调用：服务端压缩、`fallbacks` 里没被采用的那一次、advisor 的调用。其中按需压缩（顶层 `compaction`）整笔请求的合计是零，用量全在分项里，对用户等于不收费。
- 指定推理地区（`inference_geo`）的加价。

这部分成本由零售价的毛利覆盖，靠[对账](#对账)来看：用到这四样的请求每笔留一行记录，运营报表按天列出，拿去对照供应商的实扣。哪一项的差额超出预期，就照[禁掉一项功能](#禁掉一项功能)把它禁掉。

### 默认拒绝的

默认只拒绝一类：留在上游的状态。这条路径出站一律是 `store: false`，也不提供读回这些状态的接口，放过去只会换来上游的报错，所以在入口给出明确的拒绝。

| 协议 | 默认拒绝 |
|---|---|
| Messages | `thread` |
| Responses | `previous_response_id`；`conversation`；`prompt`；`background` 不为 `false`；`background_options`；`item_reference` 输入项和只有 id 的引用项 |
| Chat Completions | 没有。聊天请求不引用留在上游的状态 |

被拒绝的请求返回 422，`reason` 为 `unsupported_feature`，`message` 写明是请求里的哪一项，例如 `field previous_response_id is not available`。它不到达上游，不扣费，也不占预留。字段写成 `null` 按没写处理。请求体读不出来（不是合法 JSON、有重复的键、功能门要读的字段形状不对）时仍按原来的 `reason` 返回 422。

先判断模型是否提供，再过功能门。

`previous_response_id` 即使从名单里拿掉也用不了：原生网关自己会核对这个响应是不是由同一个账号经它创建的，而这条路径上的响应都不留存。

### 不随名单变的规则

入口按精确的键名读请求，上游却可能是另一个网关，把 `Tools` 当成 `tools` 来读（用 Go 结构体解析请求的程序就是这样）。入口自己要往请求体里写输出上限和 `store`，两边读到的必须是同一个请求，所以键名只差大小写的写法一律拒绝，返回 422，`reason` 为 `ambiguous_request`：

- 顶层的键只能由小写字母、数字和下划线组成。两家接口和两个工具的顶层字段都是这样写的。
- 功能门在内层读取的键（工具和内容块的 `type`、`tools`、`edits`、`definition` 等）不能有只差大小写的另一种写法。其余内层的键由客户端自定，不受限制，例如工具的参数定义和调用参数里的键。

钱包付费的请求不走原生网关自带的搜索代答（管理端的“网页搜索模拟”）。代答不计用量，而且会让客户端自己那个名叫 `web_search` 的工具收不到调用。上游的网页搜索工具照常转给上游。

入口另外改写三处：Codex 的 `client_metadata` 不论什么形状都去掉，不转给上游；Responses 请求一律改为 `store: false`；聊天请求里客户端写了 `store` 时改成 `false`，没写的不加，因为只会聊天接口的上游不一定认识这个字段。

功能门不检查文件引用（`file_id`）。这条路径没有上传文件的接口，引用的文件在上游不存在，由上游拒绝。

### 名单在配置里

名单是配置项 `onebridge.native_gate`，按协议分成 `messages`、`responses` 和 `chat` 三组，每组六个名单。`chat` 用于 WorkBuddy 的聊天请求，默认什么都不拒绝。默认值在 `backend/internal/config/onebridge_native_gate.go`，判断在 `backend/internal/clientbridge/native_gate.go`。

| 名单 | 条目的写法 | 含义 | 默认 |
|---|---|---|---|
| `refuse` | 字段路径，键之间用点分隔，如 `compaction`、`output_config.task_budget` | 请求里这个字段有值就拒绝。`null` 和 `false` 算没有 | [留在上游的状态](#默认拒绝的) |
| `only` | `字段路径=取值`，如 `speed=standard` | 列了取值的字段只能取这些值，同一个字段可以写多条。没有条目的字段不限制 | 空 |
| `refuse_tools` | 工具类型的族名，如 `web_search` | 拒绝的工具类型，比 `tools` 优先。Responses 另有两个条目 `shell@supplier` 和 `tool_search@supplier`，只拒绝在上游运行的 `shell` 和由上游执行的 `tool_search`，客户端执行的照常放行 | 空 |
| `refuse_context_edits` | 上下文编辑的族名，如 `compact` | 拒绝的上下文编辑，比 `context_edits` 优先，只用于 Messages | 空 |
| `tools` | 工具类型的族名；`*` 表示所有类型 | 放行的工具类型。Responses 的 `shell@supplier` 和 `tool_search@supplier` 在这里是放行在上游执行的那一种 | `*` |
| `context_edits` | 上下文编辑的族名；`*` 表示所有 | 放行的上下文编辑，只用于 Messages | `*` |

聊天请求的工具类型和 Responses 一样没有日期，按 `tools[].type` 的完整名字判断，现在只有 `function` 和 `custom` 两种，都由客户端执行。`refuse_context_edits` 和 `context_edits` 对它没有意义。

Messages 的族名也涵盖带版本日期的类型：`web_search` 涵盖 `web_search_20260318`，写成 `web_search_20260318` 就只指这一个版本；只是开头相同不算，`web_search` 不涵盖 `web_search_tool_20260318`。Responses 的工具类型没有日期，条目就是完整的类型名。Messages 里没有 `type` 或 `type` 为 `custom` 的工具由客户端自己定义和执行，哪个名单都不拒绝它。

配置里写了某个名单，就整个替换那个名单的默认值；没写的名单保持默认。所以往 `refuse` 里加一条时，要把默认的那几条照抄上。空名单要写在配置文件里（如 `refuse: []`）；环境变量的形式是逗号分隔的一串，如 `ONEBRIDGE_NATIVE_GATE_MESSAGES_REFUSE_TOOLS=web_search,code_execution`，不能用来清空。

路径只能由小写字母、数字、下划线和点组成，不能穿过数组。`refuse_tools` 和 `refuse_context_edits` 里不能写 `*`。写错的条目什么也拦不住，所以 `onebridge.enabled` 打开时启动就会报错并指出是哪一条。改名单要重启服务。

### 禁掉一项功能

在对应的名单里写上它，重启后这一项就被挡在入口，其余的照常放行。要再放开时删掉那一条。

| 要禁的功能 | Messages | Responses |
|---|---|---|
| 网页搜索 | `refuse_tools: [web_search]` | `refuse_tools: [web_search, web_search_preview]` |
| 网页抓取 | `refuse_tools: [web_fetch]` | |
| 代码执行 | `refuse_tools: [code_execution]`，`refuse` 加 `container` | `refuse_tools: [code_interpreter, "shell@supplier"]` |
| advisor | `refuse_tools: [advisor]` | |
| 上游连接的 MCP | `refuse` 加 `mcp_servers`，`refuse_tools: [mcp_toolset]` | `refuse_tools: [mcp]` |
| 服务端压缩 | `refuse_context_edits: [compact]` | `refuse` 加 `context_management` |
| 按需压缩 | `refuse` 加 `compaction` | |
| 被拒绝后换模型重跑 | `refuse` 加 `fallbacks` | |
| 快速模式 | `only: ["speed=standard"]` | |
| 优先档等价格档 | `only: ["service_tier=auto", "service_tier=standard_only"]` | `only: ["service_tier=auto", "service_tier=default"]` |
| 指定推理地区 | `only: ["inference_geo=global"]` | |
| 图片生成、文件搜索 | | `refuse_tools: [image_generation, file_search]` |

聊天请求能禁的有两项，写在 `chat` 组里：上游搜索是 `refuse: [web_search_options]`，优先档等价格档是 `only: ["service_tier=auto", "service_tier=default"]`。

例如禁掉 Claude Code 请求里的网页搜索和按需压缩：

```yaml
onebridge:
  native_gate:
    messages:
      refuse: [thread, compaction]
      refuse_tools: [web_search]
```

同一文件里的 `StrictNativeGate` 是“只按 Token 收费时该拒绝什么”的完整清单，每一条都注明它多收的是什么，按 2026-12-25 的 Anthropic 和 OpenAI 接口文档写成，聊天请求的那一组按 2026-12-28 的文档补上。它不是任何安装的默认值，用来查条目的写法，功能门的测试也拿它来跑。把 `tools` 或 `context_edits` 从 `*` 改成具体名单，就回到“名单外一律拒绝”，以后新出的类型也会被拒绝；一般用不着，禁一项用 `refuse_tools` 就够了。

要留意的是客户端可能开始在每个请求里带上某个字段。那时禁掉这个字段，等于拒绝那个版本的每一笔请求。

### 放行账号

`ob_native_accounts.ungated` 为 `true` 的账号不受功能门限制：名单里拒绝的功能照样转给上游，上游回报的用量分项逐笔记下来。它用来在内部试用被禁掉的功能，看上游实际怎么回报、怎么收钱。这张表现在只有这一个用途：账号不在表里照常走这条路径，迁移不标记任何账号。

```sql
INSERT INTO ob_native_accounts(user_id, ungated) VALUES (1001, true)
ON CONFLICT (user_id) DO UPDATE SET ungated = true;
```

**只标记内部账号。** 放行账号的钱包和别的账号一样只按用量合计扣费，名单禁掉的功能对它不起作用。

其余规则对放行账号照常生效：最低余额、从未付过费时的输出上限和并发、`store: false`、去掉 `client_metadata`，以及键名只差大小写的请求返回 `ambiguous_request`。

放行账号每一笔由原生网关作答的请求，在 `ob_native_ungated_requests` 里留一行（`count_tokens` 和在入口就被拒绝的请求不留）：

| 列 | 内容 |
|---|---|
| `refused` | 功能门本来会拒绝它的第一条理由，如 `tool type web_search_20260318 is not available`。没有可拒绝之处时为空 |
| `status` | 返回给客户端的状态码 |
| `reported` | 响应里与计费有关的内容，JSON，见下 |

`reported` 的字段：`usage` 是响应最后给出的用量对象，原样保存，包括合计之外的分项（如 `server_tool_use.web_search_requests`、`iterations`）；`usage_at_start` 是 Messages 流式响应开头的用量；`parts` 是内容块或输出项按类型的计数，能看出上游执行了哪些工具（如 `web_search_tool_result`、`web_search_call`、`code_interpreter_call`）；`tools` 是 Messages 响应里上游执行的工具按名字的计数，MCP 服务器的工具合计为 `mcp`；`service_tier` 是 Responses 实际使用的档位；`error` 是上游报错信息的前 300 字节；`stream` 说明是否流式；`cut` 为 `true` 表示有一段响应超过 8 MB 没有读。聊天请求的记录只有 `usage`、`service_tier`、`error`、`stream` 和 `cut`：聊天回复里没有可数的内容块。

这张表不存请求和回复的正文。它不会自动清理，试用结束后按需删除。

```sql
-- 最近 7 天，每个模型的请求数、上游执行的搜索次数和另起的模型调用轮数
SELECT protocol, model, count(*) AS requests,
       sum((reported #>> '{usage,server_tool_use,web_search_requests}')::int) AS searches,
       sum(jsonb_array_length(reported #> '{usage,iterations}'))
         FILTER (WHERE jsonb_typeof(reported #> '{usage,iterations}') = 'array') AS iterations
FROM ob_native_ungated_requests
WHERE created_at > now() - interval '7 days'
GROUP BY protocol, model;
```

入口是在响应写给客户端的同时旁路读取这些内容的，不改动客户端收到的任何字节。记录在响应结束后写入，写入失败只丢这一行，不影响请求和扣费。

用到[放行的代价](#放行的代价)那四样的请求，另有一张对所有账号都记的表，见[对账](#对账)。放行账号的这张表比它多三样：没用到那四样的请求也留一行，记下功能门本来会拒绝的理由，记下状态码和上游的报错。

### count_tokens

`/v1/messages/count_tokens` 按 Messages 请求的同一条件判断模型是否提供（包括引擎给不出价格时返回 503），余额低于最低余额时同样返回 402。它不生成内容，也不计费：不过功能门，请求体原样转发，不估花费上限；原生网关不为它占并发和预留，不写用量记录。上游不支持这个接口时返回 404。

它只受分组的每分钟请求数（RPM）限制，按账号计数。零售分组要设 RPM 上限，否则这个接口可以不花钱地一直调用。

### 压缩

`/v1/responses/compact`、`/responses/compact` 和 `/backend-api/codex/responses/compact` 是一笔普通的 Responses 请求：过功能门，估花费上限，占并发，按上游回报的用量扣费。原生网关转发时只保留压缩接口认识的字段。

保留的字段里没有 `max_output_tokens`，所以请求里写的输出上限到不了上游。从未付过费的账号因此不能靠写一个很小的上限来压低花费估算：它的压缩请求一律按没写上限估算。输入里带 `compaction_trigger` 的普通 `/v1/responses` 请求会被原生网关改走压缩接口，按同样的办法估算。

Codex 0.180.0 按桌面端写入的配置（自定义供应商、`wire_api` 为 `responses`）运行时不调用它：上下文超过阈值时，它自己发一笔普通的 `/v1/responses` 请求做摘要，照常计费。

## 准入

请求先过功能门，再按顺序做下面的检查。任何一步不通过都在入口结束，不会到达上游。`count_tokens` 只做第 1 步。

1. 钱包余额（实付加赠额）低于 `onebridge.native_minimum_balance` 时返回 402，`reason` 为 `insufficient_budget`。默认 1 元。
2. 从未付过费的账号，Messages 请求的 `max_tokens` 改写为不超过 `onebridge.native_unpaid_output_tokens`，默认 16000。已收现金（已入账的充值订单）大于已退款的账号视为付过费，第 2 步和第 4 步都不做。
3. 网关给不出这个模型的价格时返回 503。没有价格的模型放行后只能按 0 元记账，所以对所有账号都拒绝。
4. 从未付过费的账号，请求的花费上限不得超过余额，超过时返回 402。请求要的是快速模式或优先档时，上限按那一档的价格估。

### 余额不够时的提示

第 1 步和第 4 步的 402，`reason` 都是 `insufficient_budget`，`message` 是写给用工具的人看的。Claude Code、Codex 和 WorkBuddy 都把 `message` 原样显示出来，所以它用中文写明原因和出路。客户端要分支判断时读 `reason`，不要解析 `message`。

- 第 1 步：`余额不足：当前余额 ¥0.62，低于开始请求所需的最低余额 ¥1.00，请充值后重试。`余额为负时写成“当前欠费 ¥0.35，开始请求需要余额不低于 ¥1.00”。
- 第 4 步：写出这一笔的花费上限和当前余额，说明充值到账后不再有这项限制，并提示换用单价更低的模型或缩短上下文。请求带了价格档位时，入口再按不带档位估一次；估出来更便宜，就多写一句“关闭快速模式（优先档）后，这笔请求的最高花费约 ¥1.21”。这次重估只在拒绝时做。

金额取到分：花费向上取，余额向下取，欠费取较大的一边。文字在 `backend/internal/clientbridge/native_budget.go`，测试里有全文断言，改文字时一起改。

### 从未付过费账号的输出上限

Claude Code 2.1.358 对现行模型每次都带 `max_tokens: 128000`。按这个上限估算，较贵模型的一次请求就超过试用赠额，账号一次都用不了。所以这类账号的 Messages 请求在转给上游之前改写 `max_tokens`：

- 请求自己带的上限是不超过配置值的正数时不动；缺省、0、负数、不是数字或超过配置值时，写成配置值。只改这一个字段，请求体其余部分和字段顺序不变。
- 请求带固定的 thinking 预算（`thinking.type` 为 `enabled`）且预算不小于配置值时返回 422，`reason` 为 `unsupported_budget_profile`：预算必须小于 `max_tokens`，改写之后上游会拒绝。`adaptive` 不受影响。
- 账号付过费之后，请求按客户端写的原样转发。

第 4 步的花费上限和原生网关的在途预留都从改写后的请求体里读输出上限，所以这类账号的 Messages 请求按配置值估算和预留，同时进行的几笔合计不超过余额。Redis 出错时预留不起作用，见下文。

这个上限由上游执行，网关自己不截断输出。上游不执行它时，实际输出可以超过估算，多出的部分记成欠费。接入一个上游之前要对它发一个很小的 `max_tokens`，确认回复的 `stop_reason` 是 `max_tokens` 并且输出停在上限处。thinking 用掉的 Token 也算在上限里。

回复停在上限处时，Claude Code 2.1.358 自己接着发下一笔请求把回复续完，用户看到的是一次正常结束的回答。两笔请求各自记账。这一点是用本地桩模拟截断验证的。

**Responses 请求和聊天请求不改写。** WorkBuddy 的聊天请求和 Codex 的请求同样处理：带了上限按它估，没带按最大输出估，入口不替它写。从未付过费的账号，余额低于所选模型一笔请求的最坏情况时返回 402，换便宜的模型或充值后可用。

Codex 0.180.0 的请求不带输出上限，这条路径也不给它写：

- 回复停在上限处时，Codex 0.180.0 报 `Incomplete response returned, reason: max_output_tokens` 并结束整轮，被截断的那笔照常扣费。这也是用本地桩模拟截断验证的。
- 上游不一定执行 `max_output_tokens`。不执行时写了也不起作用。

所以从未付过费账号的 Codex 请求按没带上限处理：第 4 步的花费上限按最大输出估，见下文。请求自己带了 `max_output_tokens` 时按它估。聊天请求读 `max_completion_tokens` 和 `max_tokens` 里较大的那个。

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
- 欠费期间：新请求在准入第 1 步被拒绝；退款因为可退额不足被拒绝；账户页的可用额显示为 0，欠费额单独列出。
- 同一个请求号只扣一次。请求号由服务端生成，客户端带不进来。
- 金额是用量记录里的 `actual_cost`，按 1 元等于 10⁸ 钱包单位换算。计费引擎把金额舍入到 8 位小数，换算没有余数。
- `users.balance` 不参与。没有钱包的账号（原生 API Key 用户）仍然扣 `users.balance`，行为不变。

### 扣款失败

请求结束之后才扣款，做不到先扣后放。扣款失败时重试，最多执行 3 次，几次合计不超过上游给单次扣款的 15 秒：数据库挂住时第一次就会用完这段时间，不再重试。重做结果一样的失败不重试，包括请求号缺失、指纹冲突、流水被数据库约束拒绝。重试对网关的每一笔扣款都生效，包括没有钱包的账号。

仍然失败的，用量记录照常写入但 `actual_cost` 为 0，同时写一条错误日志 `usage billing failed, usage recorded without a charge`，带 `user_id`、`api_key_id`、`request_id`、`model` 和 `balance_cost`。补扣的金额以这条日志里的 `balance_cost` 为准，用量记录里已经是 0。

进程在响应结束之后、记账任务执行之前退出时，用量记录和扣款都不会写入，事后没有可以对账的记录。这是上游记账方式本身的性质，对所有 Key 都一样。

`onebridge.enabled` 打开时，下面三项不满足服务会拒绝启动，下一节表里的取值范围也在启动时检查：

- `gateway.usage_record.overflow_policy` 为 `sync`。其他策略在队列满时丢任务，丢掉的任务就是没人付费的请求。
- `run_mode` 为 `standard`。`simple` 模式整个跳过计费。
- `billing.inflight_reservation.enabled` 为 `true`。

## 配置与上架

| 配置项 | 环境变量 | 默认 | 含义 |
|---|---|---|---|
| `onebridge.native_minimum_balance` | `ONEBRIDGE_NATIVE_MINIMUM_BALANCE` | `1` | 准入的最低余额，单位元，必须大于 0 |
| `onebridge.native_concurrency` | `ONEBRIDGE_NATIVE_CONCURRENCY` | `10` | 付过费账号的并发上限，至少为 1 |
| `onebridge.native_unpaid_concurrency` | `ONEBRIDGE_NATIVE_UNPAID_CONCURRENCY` | `2` | 从未付过费账号的并发上限，至少为 1，不得大于 `native_concurrency` |
| `onebridge.native_unpaid_output_tokens` | `ONEBRIDGE_NATIVE_UNPAID_OUTPUT_TOKENS` | `16000` | 从未付过费账号的 Messages 请求的 `max_tokens` 上限，单位 Token，至少为 1024 |
| `onebridge.native_gate.messages.refuse`、`.only`、`.refuse_tools`、`.refuse_context_edits`、`.tools`、`.context_edits` | `ONEBRIDGE_NATIVE_GATE_MESSAGES_REFUSE` 等 | 全部放行，只拒绝留在上游的状态 | Messages 请求的功能门名单，写法见[名单在配置里](#名单在配置里) |
| `onebridge.native_gate.responses.refuse`、`.only`、`.refuse_tools`、`.tools` | `ONEBRIDGE_NATIVE_GATE_RESPONSES_REFUSE` 等 | 同上 | Responses 请求的功能门名单 |
| `onebridge.native_gate.chat.refuse`、`.only`、`.refuse_tools`、`.tools` | `ONEBRIDGE_NATIVE_GATE_CHAT_REFUSE` 等 | 全部放行 | WorkBuddy 聊天请求的功能门名单 |

配置项 `onebridge.native_billing` 和 `onebridge.blocked_anthropic_betas` 已经删除，配置文件和环境变量里留着的旧值不起作用。

`native_unpaid_output_tokens` 乘以已路由的 Messages 模型里最高的输出价和倍率，就是这类账号一次请求在输出上最多花的钱。它要明显小于试用赠额，否则赠额用掉一部分之后较贵的模型就发不出请求。

### 让一个模型上这条路径

一个模型要对某个工具提供，要做两件事，先后不限，两件都做完之前目录不列出它，请求返回 503。三个工具都一样：

1. 在管理端的模型页把它发布给这个工具。发布流程仍然要求填价格和线路，它们只是运营方自己的记录：请求不按这些价格扣款，也不按这些线路发出。
2. 在 `ob_native_routes` 里把它指到零售分组。这张表迁移建表时是空的，改动立即生效，不用重启。

```sql
-- 把一个目录模型指到它的零售分组
INSERT INTO ob_native_routes(model_id, group_id) VALUES ('example-model', 12);
```

一个模型只对应一个分组。同时给几个工具用的模型也只要一行，原生网关会按分组平台转换协议。同一个模型有两家上游时不加第二行，把两个上游账号放进这个分组，见[主备线路](#主备线路)。

**WorkBuddy 的模型。** 同时开给 Codex 的模型用同一行路由。只开给 WorkBuddy 的模型加这一行之前，在下面那三件事之外还要做到：

- 分组的平台是 `openai`。聊天接口由 OpenAI 兼容的网关处理。
- 上游只有聊天接口、没有 Responses 接口时，在管理端账号页把“Responses API 支持”设成“强制 Chat Completions”。留在“自动”而账号又没有探测过时，网关按 Responses 接口发。
- 上游不收缓存写入费时，渠道价里的缓存写入一栏留空，目录里这一项显示为 0。
- 对上游各发一笔流式和非流式的小请求，确认回复带 `usage`，见 [WorkBuddy 的聊天请求](#workbuddy-的聊天请求)。

公开价是引擎价（渠道价乘分组倍率）。加这一行之前先用[渠道定价校验](native-pricing-vectors.md)的办法算一遍，确认引擎价是想要的零售价。

加路由之前要确认三件事：分组所在的渠道给这个模型写了价格；分组下有可调度的上游账号；分组是标准分组且已启用。发布会给账号发“新模型上线”通知，所以先加路由再发布，通知发出时模型已经能用。

零售分组下只放 API Key 类型的上游账号。对 OAuth 类的 OpenAI 账号，原生网关会在转发前改写请求：历史里有搜索调用时补上托管的搜索工具，并去掉输出上限。这些改写发生在功能门之后。

**部署删掉预付路径的版本。** 迁移 `278_onebridge_retire_prepaid.sql` 删掉独享试点的表，并在下面任何一项成立时拒绝执行，服务随之启动不了，数据库保持原样：

- 还有预付请求没有了结：`ob_reservations` 里有状态不是 `settled`、`released` 的行，或者钱包里还有冻结额。新版本没有结算它们的代码。
- 试点线路或活动的表里有记录。删表之前先导出。
- 有上游账号还带着 `onebridge_private_only` 标记。调度器不再跳过它，会把它当成普通账号用。

部署前用只读查询确认三项都是零：

```sql
SELECT (SELECT count(*) FROM ob_reservations WHERE state NOT IN ('settled', 'released')) AS open_reservations,
       (SELECT count(*) FROM ob_wallets WHERE held_paid <> 0 OR held_grant <> 0) AS wallets_holding,
       (SELECT count(*) FROM ob_pilot_routes) + (SELECT count(*) FROM ob_pilot_campaigns) AS pilot_rows,
       (SELECT count(*) FROM accounts WHERE deleted_at IS NULL AND extra @> '{"onebridge_private_only":true}') AS flagged_accounts;
```

有没了结的预付请求时，先让上一个版本把它们结算、到期释放或核销，再部署。部署之后，还没有列入 `ob_native_routes` 的模型不再对任何工具提供：上一个版本里它们在 WorkBuddy 上按预付服务，这个版本里从目录消失，请求返回 503，列入之后才恢复。

**下架和回退。** 从 `ob_native_routes` 删掉模型的那一行，三个工具在目录和 profile 里随即不再列出它，请求返回 503。已经写入的用量流水是有效扣款。回退到上一个版本的情形没有演练过：迁移 278 保留了上一个版本要读的几个视图（`ob_effective_routes` 等，测试核对它们还能查询），但试点表已经删除，上一个版本里读试点表的地方会报错，已知的有运营报表、独享试点线路和回执超界时的停线路。需要回退时先在预演库上验证，或者连同部署前的数据库快照一起回退。

### 专属分组

独享线路用 Sub2API 自带的专属分组来做：一个只给指定账户用的分组，下面挂专属的上游账号，可以有自己的倍率。被授权的账户在这个模型上的请求从专属分组发出，其他账户照旧走零售分组。三个工具都适用，同样是用后从钱包扣款，准入、功能门、并发和对账与零售分组上的请求没有差别。

谁能用哪个分组，全部在管理端里定，OneBridge 不另存一份：

1. 分组管理里新建分组，打开“专属分组”，平台、倍率照零售分组的办法填。它必须是标准（余额）分组。
2. 把专属的上游账号放进这个分组，并让一个渠道覆盖它、给模型写上价格。和零售分组一样只放 API Key 类型的账号。
3. 用户管理里对客户的账户点“设置允许分组”，勾上这个分组。
4. 在 `ob_native_exclusive_routes` 里写明这个分组提供哪些模型。这一步现在只能写 SQL，立即生效。

```sql
-- 让专属分组 34 提供一个目录模型
INSERT INTO ob_native_exclusive_routes(model_id, group_id) VALUES ('example-model', 34);
```

规则：

- 每次请求都现查授权，所以在管理端取消授权、关掉分组的“专属分组”、停用或删除分组，或者删掉上面那一行，账户的下一笔请求就回到零售分组。四个条件缺一个都不从专属分组提供。
- 模型仍要在公开目录里处于已发布状态，并且适用工具包含当前工具。
- 一个模型可以同时有零售分组和若干专属分组。账户在同一个模型上被授权了多个专属分组时，固定用分组编号最小的那个。
- 模型只有专属分组、没有 `ob_native_routes` 那一行时，只对被授权的账户提供。其他账户的请求返回 503。这样的模型不在公开目录里；被授权账户的 `profile` 会列出它的线路。
- 专属分组里的上游账号都不可用时，请求按原生网关的规则失败，不会自动转到零售分组。要有后备，在专属分组下多放一个账号，见[主备线路](#主备线路)。
- 专属分组所在的渠道没有给模型写价格时，这个账户在该模型上的请求返回 503，同样不转到零售分组，日志里有 `OneBridge native price unavailable`。
- 写在 `ob_native_routes` 里的零售分组对所有账户提供，不看它是否被标成专属。要限制一个模型只给部分账户用，把它从 `ob_native_routes` 移到 `ob_native_exclusive_routes`。
- 请求按专属分组的渠道价和倍率扣款，用量记录里的分组和上游账号也是专属的那一组。[公开价目](#公开价目)只写零售分组的价格，专属分组的倍率与零售分组不同时，这个账户实际支付的单价不在价目页上，逐笔金额在它的用量明细里。
- 上游的 Key 鉴权会在每次请求时核对专属分组的授权（`api_key_auth.go` 的 `validateAPIKeyGroupAllowed`）。设备 Key 不经过那一步，所以准入的查询自己读 `user_allowed_groups` 和 `groups.is_exclusive`。

### 主备线路

同一个模型有两家上游可用时，把两个上游账号放进同一个分组，用账号的“优先级”排先后。OneBridge 没有自己的选线路代码：一个模型仍然只指向一个分组，分组里先问谁、失败后换谁，都是原生网关的行为。只有一家上游时放一个账号就行。零售分组和专属分组都这样配。

配法：

1. 账号管理里给第二家上游建一个 API Key 类型的账号，放进同一个分组。
2. 主账号的优先级填 1，备用填 2。数字小的先用。优先级是账号自己的属性：一个账号放进几个分组，在每个分组里的先后都一样。
3. 账号倍率填这家上游自己的成本倍率。它只进成本统计，用户按分组的价格付费，走哪个账号价格都一样。
4. 放进分组之前对新账号发一笔小请求，确认连通、回复带 `usage`。

下面标“实测”的由整链路测试的“一个分组两家上游”场景核对，上游是本地桩；其余读自代码，注明了出处。

**先主后备**

- 主账号能答的时候，备用账号不会被问到（实测）。
- 主账号的并发占满时，新请求不排队等它，直接用备用账号：负载到 100% 的账号不进候选（`gateway_scheduling.go`、`openai_gateway_scheduling.go` 里的 `LoadRate < 100`）。备用账号上出现用量不一定代表主账号出过错。
- 两个账号的优先级填成一样时不是主备：它们按负载和最近使用时间轮流用。

**什么时候换**

- 主账号返回下面的状态码时，同一笔请求换到备用账号，客户端收到的是正常回复，只扣一次款，价格不变（实测，用的是 503）。Messages 协议是 401、403、429、529 和所有 5xx（`gateway_forward.go` 的 `shouldFailoverUpstreamError`）；Responses 和聊天接口另加 402、405、408（`openai_gateway_upstream_errors.go`），其中内容安全拒绝、上下文超长这类属于请求本身的错误不换。
- 一笔请求最多换 10 次账号（`gateway.max_account_switches`）。回复的内容已经开始写给客户端之后不再换（`gateway_handler.go`）。
- 两个账号都失败时客户端收到 502，不扣款（实测）。有一个例外要知道：分组里的账号都返回 503 时，Messages 协议会每 2 秒把它们重问一轮，直到换满次数，两个账号时大约 10 秒后才报错（`failover_loop.go` 的 `HandleSelectionExhausted`；实测 10 秒）。

**换过去之后**

- 网关把一个会话固定在一个账号上，有效期一小时（`stickySessionTTL`、`openaiStickySessionTTL`）。Responses 和聊天接口每次命中都续期（`openai_sticky_compat.go`），Messages 协议是否续期没有核对。所以换到备用账号的会话之后留在备用账号上，主账号恢复后新会话才回去（实测，没有等到一小时过期）。Messages 协议按 `metadata.user_id` 里的会话号认会话，没有时按请求内容；Responses 和聊天接口按 `session_id`、`conversation_id` 请求头或 `prompt_cache_key`，都没带的请求不固定，每次都从主账号问起。
- 主账号什么时候重新被问到，两种协议不一样：
  - Messages 协议对普通的 5xx 不处罚账号。主账号一恢复，新会话立刻回去（实测）；它没恢复的时候，每个新会话都要先在它那里失败一次再换。
  - Responses 和聊天接口对 API Key 账号有按“账号加模型”的短冷却：连续第 2 次瞬时故障（500、502、503、504、52x）停 10 秒，第 3 次起每次停 45 秒，成功一次清零（`openai_account_model_transient.go`）。
- 429 让账号冷却到上游给的重置时间，上游没给时按一个可配置的秒级时长回避；529 默认标记过载 10 分钟（`ratelimit_service.go` 的 `handle429`、`handle529`）。这期间直接用备用账号。
- 401 和 402 会把 API Key 账号置为错误状态，403 视上游返回的内容而定（`ratelimit_service.go` 的 `HandleUpstreamError`）。置为错误的账号不再被调度，要在管理端手动恢复，现在没有告警。主账号这样停掉之后，所有请求都走备用账号，直到有人去恢复。上游 Key 设了来源地址白名单时，出口地址变化可能让分组里的账号一起这样停掉，切换前的步骤见[换服务器或出口地址之前](public-site.md#换服务器或出口地址之前)。

**对扣款和成本的影响**

- 用户付的始终是分组的价格。走到备用账号的请求，成本按备用账号的倍率记，毛利随之变化。
- Messages 协议上，一个固定在主账号的会话被换到备用账号的那一笔，输入按缓存读取价计（实测；`failover_loop.go` 的 `needForceCacheBilling`，`gateway_usage_billing.go`）。这是上游的做法：会话在原账号上建好的缓存带不过去。这一笔用户付得比平时少；网关记的成本用的是同一份改过的用量，会低于供应商实际扣的，差额只在[对账](#对账)时看得到。会话中的下一笔恢复正常计价。Responses 和聊天接口没有这条规则。
- 看备用账号担了多少请求，按上游账号数用量记录：

```sql
SELECT account_id, count(*), sum(actual_cost) AS charged
  FROM usage_logs WHERE group_id = 12 AND created_at > now() - interval '1 day' GROUP BY account_id;
```

**会打乱顺序的设置**

下面几项打开后就不再是严格的先主后备。前两项是系统设置里的开关，默认都关（`setting_parse.go`）：

- “OpenAI 实验调度策略”（`openai_advanced_scheduler_enabled`）：Responses 和聊天接口改为综合打分选账号，优先级只是其中一项。
- “低倍率优先”（`openai_low_upstream_rate_priority_enabled`）：先按上游倍率从低到高排，倍率相同才看优先级。实验调度策略打开时它不生效。
- 分组的“模型路由”：给某些模型指定了账号时，这些模型先在指定的账号里选。
- 分组的“利润控制”：成本倍率高过阈值的账号不参与调度。备用账号比主账号贵时，它可能把备用账号挡在外面。

上游还有一种“组合分组”（平台为 `composite`），用来让一个分组按模型把请求分到不同平台的账号池。它解决的是一把 Key 跨平台的问题，不决定同一平台里两个账号的先后，主备线路用不到它。

## 预付路径留下的东西

早先的设备 Key 请求先按发布时冻结的价目冻结额度，再按回执结算；独享线路是建在它上面的试点（24 小时试测、冻结价目快照、`onebridge-route` 命令行）。两者的代码都已删除，没有开关可以打开。

留下来的只有历史记录，只读：

| 留下的 | 用处 |
| --- | --- |
| `ob_reservations`、钱包流水里的 `reserve`、`settle`、`release` | 预付时期每笔请求的金额和 Token。账户汇总、活动统计、用量导出和运营报表照常读它们，与后付的记录合在一起 |
| `ob_tariff_versions`、`ob_routes`、`ob_catalog_tariffs` | 历史记录引用的价目版本，用来显示当时的工具和模型 |
| `ob_route_attempts`、`ob_receipt_discrepancies` | 预付时期的出站尝试和回执差异，备查 |
| 钱包的 `held_paid`、`held_grant` 两列，`billing/summary` 的 `held_units` | 不再有冻结，恒为 0。字段保留，已发布的客户端还在读 |

删掉的：`ob_pilot_*` 六张表和两个视图（迁移 278）、`onebridge-route` 和 `onebridge-review-usage` 两个命令、上游账号的 `onebridge_private_only` 标记、`POST /api/admin/models/workbuddy`，以及配置项 `onebridge.breaker_failures` 和 `onebridge.breaker_cooldown_seconds`（留在配置里的旧值不起作用）。部署这个版本之前要确认的事见[让一个模型上这条路径](#让一个模型上这条路径)。

管理端模型页发布时仍会写 `ob_model_routes` 和发布记录，它们是运营方的记录，不参与请求。

## 内部身份

原生网关按 `api_keys` 的行号归集用量和去重，所以每个设备绑定在第一次走原生路径时会得到一行 `api_keys`，行号记在 `ob_device_bindings.api_key_id`。这一行不是凭据：状态是 `disabled`，密钥是随机生成的，不在任何地方出现。钱包账号不能自己创建网关 Key 的限制没有放开，只有 OneBridge 在事务里设置 `onebridge.managed_key` 之后才能写这一行。

请求上下文里的身份由入口当场构造，内容与原生鉴权写入的一致：Key、用户、分组、并发上限和角色。分组取自模型路由，所以一个设备可以用到所有已路由的模型；账户被授权了模型的[专属分组](#专属分组)时取专属分组。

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
| `backend/internal/service/gateway_websearch_emulation.go` | 钱包付费的请求不走搜索代答 | 代答的判断是否仍然只经过 `shouldEmulateWebSearchFor`；有没有新增别的由网关代答、不计用量的功能 |
| `backend/migrations/274_onebridge_native_usage.sql`、`276_onebridge_native_workbuddy.sql` | 视图 `ob_native_usage` 读上游的 `usage_logs` 表，276 重建它，让聊天请求归到 WorkBuddy | 上游迁移有没有改名或删除视图用到的列（`api_key_id`、`request_id`、`model`、`requested_model`、`inbound_endpoint`、四个 Token 数、四个分项成本、`total_cost`、`actual_cost`、`account_stats_cost`、`account_rate_multiplier`、`first_token_ms`）。有的话那条迁移会在启动时失败，要先加一条迁移重建视图 |
| `backend/internal/service/onebridge_prices.go` | 公开价目从计费引擎取价 | 计费有没有新增公开价目写不出来的收费方式（像推理强度系数那样按请求内容改价的）。有的话在这里一并拒绝，或者给目录加字段 |

功能门和对账建立在原生网关的几处行为上，同步后一并核对：

- 计费只读上游回报的用量合计，[放行的代价](#放行的代价)列的四样因此不在用户的账单里。原生网关开始为其中某一样计费之后（按搜索次数计、读 `usage.iterations` 等），把它从那一节里拿掉，对账的口径跟着改。
- `/responses/compact` 的请求体归一化保留 `previous_response_id` 和 `service_tier`。前者靠功能门在它之前拦下，后者默认放行。归一化保留的字段有变化时，对照功能门默认拒绝的那几项看一遍。它开始保留 `max_output_tokens` 之后，从未付费账号的压缩请求可以改回按请求里的上限估算。
- 对账记录和放行账号的记录靠原生网关把上游的 `usage` 和内容块原样带给客户端。整链路测试里有两个场景核对这一点；它们失败时说明网关开始改写这些内容，读取的位置要跟着改。
- 对账记录靠客户端请求号和用量记录配对：入口记下的是请求上下文里的请求号，`usage_logs.request_id` 是 `client:` 加上它。整链路测试核对两边能配上；上游改了用量记录的请求号写法时，[对账](#对账)里那条逐笔查询的连接条件要跟着改。
- 上游接口新增按次或按时长另收费的工具、新的 `usage.iterations` 类型或新的用量字段时，对照 `backend/internal/handler/clientbridge_native_tap.go` 里的提取规则看一遍。认不出的工具和内容块会计入“其他工具”，不会漏；要单列一栏的在那里加。
- WorkBuddy 的计费靠原生网关的聊天接口做两件事：流式请求向上游强制要用量（`stream_options.include_usage`），上游只有聊天接口的账号原样转发请求。整链路测试用一个只在被要求时才给用量的桩核对前一件，用一个“强制 Chat Completions”的账号核对后一件。它们失败时先看网关是不是改了这两处；前一件失效意味着流式请求不扣费。
- [专属分组](#专属分组)的授权由准入直接读上游的两处：`groups.is_exclusive` 和 `user_allowed_groups(user_id, group_id)`。上游改了专属分组的授权办法（`User.CanBindGroup`、`validateAPIKeyGroupAllowed`，或者这两处的表结构）时，准入的查询要跟着改。整链路测试里有一个场景核对被授权的账户走专属的上游账号、按专属分组的倍率扣款。
- [主备线路](#主备线路)全部靠原生网关：按账号优先级选账号、出错后在同一笔请求里换账号、会话固定在账号上、换账号那一笔的输入按缓存读取价计。整链路测试里“一个分组两家上游”的场景在三种协议上核对这些；它失败时先看上游是不是改了调度或换账号的规则，再决定改文档还是改配置。那一节里读自代码的几条（冷却时长、置为错误状态的状态码、会打乱顺序的设置）没有测试守着，同步后对着出处看一遍。
- 通用 Key 的请求靠 `usage_logs.inbound_endpoint` 归到工具（`/messages`、`/chat/completions`、`/responses`）。上游改了这一列的写法时，视图里的判断要跟着改。

上游的测试改了六处：`usage_billing_repo_unit_test.go` 里三处多了一次查钱包的预期，`gateway_record_usage_test.go` 和 `openai_gateway_record_usage_test.go` 里扣款失败的调用次数从 1 改为重试次数，`async_video_billing_test.go` 里假扣款仓库的通道容量从 2 加到 8。上游新写的测试只要假设“扣款失败只调用一次仓库”，同步后就会数不对或卡到超时，照这个办法改。

`routes` 包里上游的健康检查测试会置上进程级的排空标记，这个标记不能复位，之后 `/health` 一直返回 503。OneBridge 的健康检查测试放在 `common_onebridge_test.go`，文件名排在上游那个测试前面，先核对正常应答；两种状态下都核对 `Cache-Control: no-store`。

## 账户页、导出和运营报表

一笔请求留下两行：钱包里一条 `usage` 流水记金额，`usage_logs` 里一行记模型和 Token。视图 `ob_native_usage`（迁移 274）按流水编号里的 Key 行号和请求号把两行配起来，下面几处读它，与预付时期留在 `ob_reservations` 里的历史记录合在一起展示：

| 位置 | 请求怎样出现 |
| --- | --- |
| 账户汇总 `GET /api/v1/client/billing/summary` | 计入 `today_spent_units` 和 `cache_savings_units`，列入 `recent_usage`，状态为 `settled`，没有 `tariff_version`。新增 `arrears_units`：欠费额，没有欠费时为 `"0"`。三个契约版本的应答都带这个字段 |
| 活动统计 `GET /api/v1/client/billing/activity` | 计入本月请求数、消费、缓存节省、缓存命中率和近 7 日的每日消费 |
| 用量导出（CSV） | 每笔一行，`tariff_version` 一栏为空 |
| 运营报表 `GET /api/v1/admin/onebridge/operations` | 收入、成本、毛利、活跃和付费用户、模型分布都计入。新增 `arrears_units`（欠费合计）和 `arrears`（欠费账号清单，欠得多的在前，最多 100 个，带邮箱、金额和最近一次扣款时间）。`reconciliation` 是按天的对账，见[对账](#对账) |

口径：

- **消费日期**取扣款时间。预付的历史记录取结算时间，两者都在请求结束时。
- **收入**是扣到实付的部分，含扣成欠费的部分；扣赠额的部分不算收入。欠费在扣款当时就计入收入，账号不再充值时这笔钱收不回来，清单用来跟进。
- **成本**是用量记录里的成本原价乘当时的账号倍率，即 `COALESCE(account_stats_cost, total_cost) × COALESCE(account_rate_multiplier, 1)`，与[渠道定价校验](native-pricing-vectors.md)里的 `cost` 同一口径。报表把这个数当人民币读，所以账号倍率要填成“牌价 1 美元实际花多少人民币”，把供应商折扣和汇率都算进去；只填折扣时，成本和毛利会按美元数显示成人民币。
- **缓存节省**逐笔计算：缓存读取和写入的 Token 若按本笔未缓存输入的实际单价收费要花多少，减去它们实际花的，再按本笔的零售倍数折算。本笔没有未缓存输入（例如提示词整段命中缓存）时取不到对照单价，这一笔按没有节省计，不影响其余各笔。
- **输入 Token** 按设备契约是总输入，含缓存读取和写入。`usage_logs` 把三者分开记，视图里加回去。
- **工具**取设备绑定的工具。不绑定单个工具的 Key 按请求的接口归到 Claude Code、WorkBuddy 或 Codex。
- **模型**取客户端请求的模型名。

扣款成功而用量记录没写进去时（网关先扣款后写记录，写记录失败时有一次同步重试），这笔扣款照常计入消费和收入，在明细里的模型名是 `unknown`，不带 Token；它的成本和缓存节省未知，所在统计范围的成本、毛利和缓存节省随之显示为未知。

用量记录过期被清理后也是这样。`usage_logs` 默认保留 90 天（`dashboard_aggregation.retention.usage_logs_days`），钱包流水不清理。早于保留期的扣款在明细和导出里只剩金额和时间；统计范围跨过保留期时，成本、毛利和缓存节省显示为未知。账户页和运营报表的统计范围都在近一个月之内，受影响的是导出更早的用量。

## 对账

对账要回答两个问题：供应商实扣的钱和网关记的成本对不对得上；对不上的部分是不是[放行的代价](#放行的代价)列的那四样。前一个数在用量记录里，后四样记在 `ob_native_extras`（迁移 275）。

### 逐笔记下的四样

入口在把响应写给客户端的同时旁路读取它，不改动客户端收到的任何字节。响应里报告了 Token 合计之外的用量时，请求结束后在 `ob_native_extras` 留一行；只用了 Token 的请求不留。所有账号都记。`count_tokens`、在入口被拒绝的请求和上游报错的请求没有可记的内容。WorkBuddy 的聊天请求也不留：聊天回复不报告这四样里的任何一样，它用到的上游搜索只能在供应商的账单里看。

| 列 | 内容 | 从响应的哪里读 |
|---|---|---|
| `searches` | 上游执行的网页搜索次数 | Messages：`usage.server_tool_use.web_search_requests`；用量里没有这个数时，数内容里的 `web_search` 调用。Responses：`web_search_call` 输出项的个数 |
| `code_runs` | 上游执行代码的次数 | Messages：`usage.server_tool_use.code_execution_requests`；没有时数 `code_execution`、`bash_code_execution`、`text_editor_code_execution` 调用。Responses：`code_interpreter_call`，以及带着输出一起回来的 shell 调用 |
| `other_tools` | 上游执行的其他工具次数 | Messages：`server_tool_use` 里其余以 `_requests` 结尾的计数（如 `web_fetch_requests`）、MCP 工具调用，以及读取认不出的工具和内容块。Responses：其余由上游执行的输出项（`file_search_call`、`image_generation_call`、`mcp_call` 等），以及认不出的输出项 |
| `side_input_tokens`、`side_output_tokens` | 另起的模型调用用掉的 Token，输入含缓存读取和写入 | Messages 的 `usage.iterations` 里不属于作答那一次的各项：`compaction`、`advisor_message`，以及有 `fallback_message` 时被放弃的那几次 `message`。Responses 没有这一项 |
| `inference_geo` | 请求指定并实际使用的推理地区；默认的 `global` 记为空 | Messages 的 `usage.inference_geo`，流式响应里在开头的用量里 |
| `request_id` | 客户端请求号。`usage_logs.request_id` 是 `client:` 加上它，靠这个把一行对账记录和它的扣款配起来 | 请求上下文 |
| `reported` | 读到的原始内容，字段同[放行账号](#放行账号)的 `reported` | — |

几点口径：

- 搜索次数以用量里的计数为准。上游对失败的搜索不收费：内容里有这次调用，计数里没有。
- 代码执行只有次数。上游按容器时长收费，时长不在响应里，这一栏只能说明有多少次调用用到了它。
- 工具搜索（`tool_search_tool_regex`、`tool_search_tool_bm25`）不另收费，不计入任何一栏。advisor 的成本在另起调用的 Token 里，它的工具调用不另计。
- 认不出的工具和内容块一律计入“其他工具”。多记一行没有代价，漏记的成本没处找。
- 这张表只记次数和 Token，不折算成钱：这几样的单价在供应商那里，不在网关里。
- 流式响应的单个事件、非流式响应的整体超过 8 MB 时不读，`reported.cut` 为 `true`。读取出错同样只标记 `cut`，响应照常发给客户端。记录在响应结束后写入，写入失败只丢这一行，不影响请求和扣费。
- 表不存请求和回复的正文，不会自动清理。

### 每天一份

运营报表 `GET /api/v1/admin/onebridge/operations` 的 `reconciliation` 按天列出近 31 天里有数据的日子，新的在前。管理员控制台“营收与毛利”页的“每日对账”卡片显示的就是它。日期按东八区切分，与报表其余部分一致。

| 字段 | 内容 |
|---|---|
| `requests`、`charged_units` | 当天扣款的笔数和向用户扣的金额，扣赠额和扣实付的都算 |
| `cost_units` | 当天各笔用量记录里的成本合计，口径见[账户页、导出和运营报表](#账户页导出和运营报表)。当天有扣款找不到用量记录时为 `null`，控制台显示“待核对” |
| `extra_requests` | 当天有多少笔请求用到了四样里的至少一样 |
| `searches`、`code_runs`、`other_tools` | 三种次数的合计 |
| `side_input_tokens`、`side_output_tokens` | 另起调用的 Token 合计 |
| `regional_requests` | 指定了推理地区的请求数 |

对账的做法：

1. 取供应商后台同一天的实扣金额，换算成人民币。
2. 与 `cost_units` 比。差额是没算进成本的部分，应当能用后面几栏解释：搜索次数乘供应商的每次单价，另起调用的 Token 乘对应模型的单价，指定地区的请求乘加价比例，代码执行按供应商账单里的容器时长。
3. 解释不了的差额逐笔看：

   ```sql
   -- 某一天用到四样的请求，连同它的扣款和网关记的成本
   SELECT x.created_at, x.model, x.searches, x.code_runs, x.other_tools,
          x.side_input_tokens, x.side_output_tokens, x.inference_geo,
          u.actual_cost AS charged, COALESCE(u.account_stats_cost, u.total_cost) AS cost
   FROM ob_native_extras x
   LEFT JOIN usage_logs u ON u.user_id = x.user_id AND u.request_id = 'client:' || x.request_id
   WHERE (x.created_at AT TIME ZONE 'Asia/Shanghai')::date = DATE '2026-12-28'
   ORDER BY x.created_at;
   ```

4. 哪一样的差额超出预期，照[禁掉一项功能](#禁掉一项功能)把它禁掉。

供应商的实扣现在靠人去后台看，自动取数和差额告警还没有做。

页面随网关发布，渲染它的脚本随官网静态站发布。只发了其中一个时卡片是空的或不出现，其余部分照常；两边都发布后才有数据。

## 公开价目

`GET /api/v1/public/models` 列出账号实际支付的价格，官网、控制台和桌面端都读它；旧地址 `/api/public/pricing` 返回同一份数据。目录只列已发布并且列入 `ob_native_routes` 的模型，价格由计费引擎给出，发布时填的四个单价不展示。引擎给出的价格：

- 取价与扣款走同一套解析：模型的零售分组、渠道定价、渠道的模型映射，得到牌价，再乘分组倍率。每次读目录时现算，改渠道价或分组倍率后不必重新发布。
- 四个平铺的单价是第一档、不在加价时段的价格，`cache_write_price_cny` 是保留时长最短一档的写入价。旧客户端只读这四项，照常工作。
- `cache_write_price_cny_by_ttl` 按保留时长列出写入价。时长随分组的平台不同：Anthropic 分组的模型是 `5m` 和 `1h`，OpenAI 兼容分组的模型（Responses 和聊天两种）是 `30m` 和 `12h`。最短的一档总会列出，较长的一档在引擎给它单独定价时列出。
- `price_bands` 在价格随提示词长度变化时列出各档，`max_context_tokens_inclusive` 是本档的输入上限（未缓存输入、缓存读取、缓存写入三项相加），末档为 `null`。整笔请求按所在档的单价计。
- `time_prices` 列出加价时段：时区、是否只在工作日、各时段的起止和系数。落在时段内的请求整笔乘这个系数，时段按扣款时刻判断。
- 金额是十进制字符串，至少两位、至多六位小数。

准入和目录问的是同一个函数（`nativeBilling.retail`）。目录写不出价格的模型，请求一律返回 503，不会出现“模型放行了却按目录之外的价格扣款”：

- 引擎取不到价，或者取到的价不完整（某一档缺输入价或输出价，价格或系数越界）。
- 零售分组不存在或不可用。
- 渠道给模型配了推理强度系数。同一个模型会按请求里的强度收不同的钱，目录的一个价格写不出来，这样的模型不提供。

目录按模型的三种状态列出：

| 模型的状态 | 目录怎样列出 |
|---|---|
| 列入 `ob_native_routes`，引擎给得出价 | 对它发布给的每个工具列出，价格是引擎价 |
| 列入了，但属于上面三种情况之一 | 整条不列出。它的请求对哪个工具都返回 503 |
| 没有列入，或路由指向的分组已停用、已删除、不是标准分组 | 整条不列出。它的请求对哪个工具都返回 503 |

取不到价时写一条警告日志 `OneBridge native price unavailable`，日志里带原因。读不到分组（例如数据库暂时不可用）不算取不到价：这时整个目录读取失败，客户端继续用手上的那一份。

profile 和 `GET /api/v1/onebridge/prices` 的 `routes` 按同一条规则列出，每个工具一条。条目不带价格：`tariff_version` 是 `catalog/` 加目录里这个模型的改价序号，只是标识；`trial_available` 恒为 `true`，`active_test_allowed` 恒为 `false`；`protocol` 对 Claude Code 是 `messages`，对另外两个工具是 `responses`。被授权了专属分组的账户，profile 里还会列出只在专属分组上提供的模型。Web 控制台的零售价一栏读公开目录，不读这个接口。

目录里的 `protocol` 按适用工具写：只开给 WorkBuddy 的是 `chat/completions`，只开给 Claude Code 的是 `messages`，同时开给 Claude Code 和别的工具的是 `messages / responses`，其余是 `responses`。

字段定义见[模型目录契约](../../contracts/onebridge/model-catalog.openapi.json)，版本 2.1.0。2.1.0 在 2.0.0 上删去运营接口 `POST /api/admin/models/workbuddy`，公开目录的结构没有变。

官网的价目页和控制台的价目页读同一份目录。四列单价放第一档、非加价时段、最短时长的写入价；较长时长的写入价、长提示词的分档价和加价时段写在模型下方的说明行里（`deploy/onebridge-site/portal.js` 的 `onebridgePriceNotes`）。账户页在有欠费时显示欠费额，运营视图的收益页列出欠费账号。

要留意的几点：

- 目录列的是标准档的价格。快速模式和优先档按引擎的档位倍率扣款，这个倍率目录里还没有字段可写，价目页也没有说明。对外提供这两档之前要补上，或者照[禁掉一项功能](#禁掉一项功能)先把它们禁掉。
- 一个模型在目录里只有一个价，每个工具都按它扣款。
- 价格变化不推进目录版本号，SSE 不会通知。客户端按 ETag 轮询（官网和控制台每 10 分钟一次）时能看到。
- 只看分组倍率。给单个账号设的专属倍率会让它的扣款与公开价不同，OneBridge 的零售分组不应设专属倍率。
- 目录写的是零售分组的价格，不登录就能读，对谁都一样。被授权了[专属分组](#专属分组)的账户按专属分组的价格扣款，两边倍率不同时它的单价不在目录里。
- 长上下文分档以分组的开关为准。分组关闭而组内某个 OpenAI 账号单独打开（`openai_long_context_billing_enabled`）时，经这个账号的长请求按高档扣款，目录只列一档。零售分组里的账号不要单独打开它，要分档就在分组上打开。
- 渠道的计费模型来源用默认的“渠道映射后的模型”或“请求的模型”。选“上游模型”时，扣款按实际服务的账号把模型映射成什么来取价，同一个上架模型经不同账号可能是不同的价，目录只能列其中一个。
- 上架的模型要有渠道定价。没有渠道价时引擎退回内置价格表，取到的价不受运营控制；DeepSeek 的内置价还带自己的高峰规则，读目录的时刻会影响读到的价。

## 契约

设备契约 [draft.5](../../contracts/onebridge/v1/draft.5/openapi.json) 在 draft.4 上写入这条路径的规则：`x-usage-policy`（准入、欠费、从未付过费账号的限制）、`arrears_units`、明细里没有 `tariff_version` 的记录、`/v1/messages/count_tokens` 和 `/v1/responses/compact` 两个地址，以及 403、`unsupported_feature`、`ambiguous_request` 这几种拒绝。预付路径删除之后，draft.5 不再带 `x-prepaid-policy`，`Route` 不再有 `retail_token_bands`，各网关地址的说明里只剩后付一种处理；`held_units` 保留，恒为 `"0"`。这些都是在 draft.5 上原地改的，文件摘要随之变化，桌面端下次更新锁定的契约时要核对新的摘要。draft.4 及更早的文件没有动。运营报表的 `reconciliation` 是后来加的可选属性，不带它的应答仍然合法。`x-usage-policy.scope` 写明这条路径对所有账号、三个工具适用，没有列出的模型返回 503。

服务端同时接受 `OneBridge-Contract: 0.1.0-draft.6`、`0.1.0-draft.5` 和 `0.1.0-draft.4`，profile 回显请求的版本；其他取值按 draft.2 处理。三个版本读到的设备与钱包应答相同：[draft.6](../../contracts/onebridge/v1/draft.6/openapi.json) 只增补登录接口，见[人机验证与登录并存](pr2-desktop-auth.md#人机验证与登录并存)。应答里少了的只有 `routes` 条目上的 `retail_token_bands`，它在 draft.4 里就是可选字段，后付的条目一直不带它。桌面端更新锁定版本是它自己的一次发版。

## 测试

整条链路的测试启动完整的服务，连真实的 PostgreSQL 和 Redis，上游用本地桩代替，不发任何真实模型请求。它需要 Docker。

```bash
cd backend && go test -count=1 -tags=integration ./cmd/server/ -run TestOneBridgeNativeGateway
```

它覆盖：赠额先扣、流式与非流式金额一致、欠费后下一次请求被拒绝、从未付费账号按花费上限拦截、从未付费账号的 `max_tokens` 上限写进转给上游的请求而付费后原样转发、没带输出上限的请求按最大输出估算且转发时不加上限、在途请求的预留计入余额、未定价模型不放行、扣款失败后重试且只扣一次、并行请求各扣一次、付过费与从未付费账号各自的并发上限、通用 Key 三种协议共用一个身份并各自归到对应的工具、WorkBuddy 的聊天请求在两种上游上都按用量扣费（只有聊天接口的原样转发，有 Responses 接口的经网关转换）、流式聊天请求没要求用量时照样扣费、没有列入的 WorkBuddy 模型被拒绝、设备绑定的 `api_keys` 行不能当 Key 用、没有登记过的账号同样得到服务、未上架的模型不提供、两个工具的默认请求原样转给上游并扣费、功能门拒绝的请求不到达上游也不留下任何记录（含配置文件里加的一道刹车）、任何账号用到上游搜索工具时按 Token 扣费、留下一行能与用量记录配上的对账记录并出现在按天的对账里、放行账号另留下上游回报的搜索次数、`count_tokens` 转发且不计费、压缩请求按上游回报的用量扣费、一个分组两家上游时先主后备（主账号正常时不问备用、主账号出错时同一笔请求换到备用且只扣一次、恢复后新会话回到主账号而换过去的会话留在备用、两家都失败时不扣款）。

钱包扣款本身的测试也用 Testcontainers：

```bash
cd backend && go test -count=1 -tags=integration ./internal/repository/ -run 'TestOneBridgeWalletUsage|TestUsageBillingRepository'
```

专属分组的选取在 `TestNativeAdmissionServesExclusiveGroups`（`internal/clientbridge`），交给网关的身份、公开目录和 `profile` 在 `TestManagedGatewayNativeExclusiveGroup`（`internal/handler`），整链路测试里有一个场景核对专属的上游账号和按专属倍率的扣款。

其中 `TestOneBridgeWalletUsage_ReportView` 用真实的扣款和真实的用量记录核对视图。账户汇总、活动统计、导出和运营报表的数字在 `TestNativeUsageInReports`（`internal/clientbridge`），对账记录的写入和按天的对账在同一个包的 `TestRecordExtras` 和 `TestNativeReconciliationByDay`，入口对各种账号留不留记录在 `TestManagedGatewayNativeKeepsWhatAResponseUsedBesideItsTokens`（`internal/handler`），WorkBuddy 的聊天请求怎样准入在 `TestNativeAdmissionServesWorkBuddy`（`internal/clientbridge`）和 `TestManagedGatewayNativeChatCompletions`（`internal/handler`），目录价格在 `TestManagedGatewayNativeCatalogPrices`（`internal/handler`）；取价函数用仓内的定价样例和真实计费引擎核对，是单元测试 `TestOneBridgeRetailPrices`。没有后付路径的入口怎样拒绝在 `TestManagedGatewayRefusals`（`internal/handler`），目录的发布、列出和下架在同一个包的 `TestModelCatalog*`，预付的历史记录仍能读出在 `TestPrepaidHistoryStaysInTheReads`，迁移 278 的三道拒绝和回退兼容在 `TestRetiringThePrepaidPathWaitsForItsWork`（两者都在 `internal/clientbridge`）。契约由 `tools/onebridge/test_native_billing_contract.py` 校验。

入口的判断和交接用一个现成的 PostgreSQL，通过 `ONEBRIDGE_TEST_DATABASE_URL` 指给测试，每个测试在自己的 schema 里建表。没有这个变量时测试会跳过。CI 里的连接串见 [OneBridge 专项 CI](../../.github/workflows/onebridge-contract.yml)。

```bash
cd backend && ONEBRIDGE_TEST_DATABASE_URL=postgresql://... go test -count=1 -tags=integration ./internal/clientbridge/ -run '^(TestNative|TestRecord)'
```

```bash
cd backend && ONEBRIDGE_TEST_DATABASE_URL=postgresql://... go test -count=1 -tags=integration ./internal/handler/ -run '^TestManagedGatewayNative'
```

余额读取、花费上限估算（含没带输出上限时按最大输出估）、扣款重试和配置项的取值检查是单元测试，随 `make -C backend test-unit` 执行。功能门的判断也是单元测试，在 `backend/internal/clientbridge/native_gate_test.go`，用 Claude Code 和 Codex 真实请求的形状、聊天接口文档里的请求形状做样例：默认名单放行什么、仍拒绝什么，从默认名单禁掉一项之后的效果，以及严格名单的每一项拒绝。名单的默认值、整表替换和写错条目时的启动报错在 `backend/internal/config/onebridge_native_gate_test.go`，响应的旁路读取和四样用量的提取规则在 `backend/internal/handler/clientbridge_native_tap_test.go`：

```bash
cd backend && go test -count=1 ./internal/clientbridge/ -run '^(TestNativeGate|TestGateFollowsItsLists)'
```

```bash
cd backend && go test -count=1 ./internal/config/ ./internal/handler/ -run 'OneBridgeNativeGate|^TestNativeTap'
```

## 还没有做的

- [放行的代价](#放行的代价)列的四样成本还没有算进用户的账单，现在由毛利覆盖。其中按需压缩（顶层 `compaction`）对用户的收费是零。
- [对账](#对账)里供应商的实扣要人去后台看：没有自动取数，也没有差额告警。代码执行的容器时长不在响应里，只能看供应商的账单。
- 放开的这些功能只对本地桩跑过，还没有对真实上游验证供应商是否提供、怎样回报用量。
- 快速模式和优先档的档位价还没有写进公开价目，见[公开价目](#公开价目)的“要留意的几点”。
- 留在上游的状态（`thread`、`previous_response_id`、`conversation`、存储的 `prompt`、后台响应）还用不了。放开它们要让出站不再固定 `store: false`，并让会话粘在创建它的上游账号上。
- `count_tokens` 和 `/responses/compact` 只用本地桩验证过，还没有对真实上游确认是否支持、用量如何回报。上线前要各发一笔核对；压缩接口不回报用量的上游不能开这条路径。
- Responses 的 WebSocket、`/responses/input_tokens` 和文件上传接口都还没有提供。
- 客户端自带的会话标识仍会到达上游：Claude Code 的 `metadata.user_id` 和 `x-claude-code-session-id`，Codex 的 `x-codex-turn-metadata` 和 `x-codex-window-id`。入口目前只去掉 Codex 请求体里的 `client_metadata`。
- 输出上限靠上游执行。上游不执行时，从未付费账号的实际花费可以超过估算，网关目前不会自己截断输出。
- 从未付费账号的 Codex 请求靠并发上限约束，不靠预留：没带输出上限的请求预留只按 `default_max_tokens` 算，同时进行的两笔合计可以超过余额。逐笔的检查仍按最大输出估算。
- 回复停在输出上限处之后两个工具的表现，只用本地桩模拟过，还没有对真实上游跑过。
- 扣款最终失败后的补扣工具。欠费清单在运营报表里，随看随取，没有每日推送。
- 桌面端还没有展示欠费额、写入价的各时长档、分档价和时段价，也还锁着契约 draft.4 和目录 1.1。官网和控制台已经展示，见[公开价目](#公开价目)。
- 这条路径的模型名和 Token 数只记在 `usage_logs` 里，过了保留期（默认 90 天）就只剩扣款金额。要长期保留明细，得在扣款时把它们另存一份。
- 预付时期的表还在，只读，见[预付路径留下的东西](#预付路径留下的东西)。要不要归档后删掉还没有定。
- WorkBuddy 的后付只对本地桩跑过，还没有用真实的 WorkBuddy 对真实上游验证：流式回复末尾多出的用量块它能不能接受，各家上游的 `usage` 是否完整，缓存命中怎样回报。只开给 WorkBuddy 的模型列入之前要做这次验证。
- 从未付过费账号的聊天请求不改写输出上限，和 Codex 一样只靠逐笔的花费上限和并发上限约束。请求不带上限时按最大输出估，较贵的模型上试用账号可能一笔都发不出。
- 聊天请求用到的上游搜索（`web_search_options`）不在对账记录里，只能看供应商的账单。
- [主备线路](#主备线路)只对本地桩验证过，没有对真实上游演练过主账号故障。主账号被置为错误状态、流量落在备用账号上，现在都没有告警，要靠人看账号页和用量记录。主账号持续故障时 Messages 协议不会让它歇一会儿，每个新会话都多一次失败的尝试；要缓解可以给主账号配“临时不可调度规则”，还没有配。
- [专属分组](#专属分组)只对本地桩跑过，线上还没有配过一条。提供哪些模型只能用 SQL 写；账户在控制台里看不到自己的专属价，只能看逐笔扣款；只有专属分组的模型不进公开目录，桌面端能不能用上它还没有验证。
- `ob_native_routes` 只能用 SQL 维护。管理端的模型页还是预付时的样子：发布仍要求填价格和线路，它们不参与请求，页面上“新请求按当前价格计费”一类的提示也已经不准。模型页要按后付重做。
- 发布时只检查所填线路的分组存在，不再检查分组下有没有可调度的账号。模型能不能用以 `ob_native_routes` 和计费引擎为准。
- 请求目录里没有的模型时返回 503，不是 404。
- 真实工具的验证只做了一部分。Claude Code 2.1.358 和 Codex 0.180.0 已经对真实上游跑通流式回复、5 分钟缓存的写入与读取和多轮工具调用，每笔扣款与按上游用量手算的金额一致，那是在功能门之前跑的。功能门之后两个工具只对本地桩跑过：默认请求第一次就通过，带着 `context_management` 和全部 beta 到达上游。还没有覆盖 1 小时缓存写入、非流式回复、长回复和长 thinking。
