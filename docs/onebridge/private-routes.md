# 独享线路与零费用验收

> 这套试点线路不再新建。独享线路现在用 Sub2API 的专属分组来做，按用量后付，三个工具都适用，见[专属分组](native-wallet-billing.md#专属分组)。本页说的结构和 `onebridge-route` 命令行建在预付路径上，保留到预付路径删除时一并删除；在那之前，已有的试点线路照本页运行。

`cmd/onebridge-route` 仅供运维主机使用。独享线路只接 Responses 请求，承接 Codex 和 WorkBuddy 的设备绑定；线路停用后，Codex 的设备与普通设备一样按用量后付，见[原生网关钱包计费](native-wallet-billing.md#哪些请求走这条路径)。它不提供 HTTP 端点，不创建用户、账户、活动或价格，不发送模型请求。迁移只建立约束和查询能力。默认所有试点关闭。对外价格和对外可调用状态分别验收。

## 建立独享计费快照

1. 核准测试主体、协议、模型、客户端、时段及费用上界。只支持固定短档、无独立缓存写费的 Responses。成本按折扣后每百万 Token 原币净价填入。超出范围的时段、长上下文、额外工具计费留待独立核价。真实证据、报价、凭据和运行结果只放私有目录。
2. 在账户管理中单独准备一个独享 standard 组，平台 openai，精确白名单内只有该模型。只授权一个普通用户，绑定一个专属 API Key 账户。账户 active、并发 1，`extra.onebridge_private_only=true`，`schedulable=false`，禁止代理、回落、模型映射、共享、后台试连及自动探测。该标志隔离普通调度池，专属派发直取已锁定的同一账户。不要将已有共享账户改作试点。
3. 按 draft.4 分别为 Codex CLI、WorkBuddy 签发独立设备绑定。每个绑定一份私有 JSON，权限 0600。模型必须有已发布的参考价，版本取该模型所在行的 `pricing_version`。以下为不可用于外发的合成样例。

```json
{
  "group_id": 10, "user_id": 1, "binding_id": "00000000-0000-4000-8000-000000000001",
  "tool": "codex_cli", "model": "sample-1", "pricing_version": 1,
  "rules": {
    "verified_origin": "https://fixture.invalid", "verified_account_id": 9,
    "input_tokens_per_wire_byte": 1, "input_overhead_tokens": 32, "max_input_tokens": 8192,
    "opaque_reasoning_tokens_per_item": 0, "maximum_output_tokens": 4096,
    "minimum_tool_output_tokens": 4096, "supports_2048": false
  },
  "quote": {
    "currency": "CNY", "exchange_rate": "1", "input_per_million": "0.5",
    "cache_read_per_million": "0.05", "cache_write_per_million": "0", "output_per_million": "2",
    "evidence_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  }
}
```

4. 由运维密钥管理器注入 `ONEBRIDGE_ROUTE_DATABASE_URL`。先运行 `onebridge-route -file <私有清单>` 只读预览，再以 `-action apply` 写入关闭状态的快照。`-action check` 核对绑定和当前版本，`-action disable -base <base_version>` 单独停用。重复应用同一份清单不重开线路。改价、变更设备或轮换账户凭据后须重新核验，新快照不能复用旧授权。
5. 公开发布只选择单档、账户匹配、已启用且非独享的路线。通过官网目录、普通用户目录、可售路线视图三方核对，无调度资格的参考价仍在原位置。生产复查仅执行只读请求。付费试测、分配资金、开启试点与公开售卖均需另行批准。

从 `backend` 执行 `go test -count=1 -tags=integration ./internal/clientbridge -run 'TestPrivate|TestPortalCatalogPublication|TestUnifiedPublishedPrices'`。仅将 `ONEBRIDGE_TEST_DATABASE_URL` 指向可销毁的本地 PostgreSQL。

## 逐笔支出门禁

迁移 268 不写入任何授权数据。未取得明确的试测批准与费用证据前不得执行 `arm`、导入凭据或进行真实推理。允许执行的零费用检查如下。

```sh
python3 -B tools/onebridge/probe_routes.py --from us-ca --dry-run
python3 -B tools/onebridge/probe_routes.py --from us-ca --offline
python3 -B tools/onebridge/test_pilot_ca.py
python3 -B tools/onebridge/test_probe_routes.py
```

加州模式只使用合成样本。直连和网关分别演练 Responses 及 Messages 兼容协议，另有 WorkBuddy Chat 入口。每条路径覆盖流式、输出触顶、函数调用及续轮、冷暖缓存，共 30 次模拟。Messages 兼容样本不代表任何厂商或型号的供货证明。直连演练按独立预算记账，禁止把 SG 历史授权、直连额度或真机额度转入网关。`--from us-ca --live` 拒绝执行。验证真实转换时须同时运行 PostgreSQL 测试 `TestPrivateMeteredTools`，它通过 Gin 处理独立绑定、完整 Chat 请求和两轮 Responses SSE，在最终 HTTP 层替换为本地回包。

### 受限运维流程

- 使用 `onebridge-route -action check -file <清单>` 核对每条快照。每条快照与已发布价目中该行的版本、费率及独立设备严格绑定。撤权、改价、轮换密钥或共享账户会使旧授权失效。
- 仅获授权后，使用单独的 0600 预算文件执行 `-action arm -file <授权文件>`。此命令会打开列出的试点线路，禁止纳入发布脚本或定时任务。运维凭据应与应用凭据隔离。文件需包括 `campaign_id`（全新 UUID）、`approval_sha256`（唯一审批原件摘要）、`starts_at` 和 `ends_at`（RFC3339，已开始且不超过 24 小时）、`provider_limits_verified`（必须为真）、`posts`、`total_units`、`account_units`、`five_hour_units`、`seven_day_units` 及非空 `lanes` 数组。每条 lane 含 `base_version`、`posts`、`per_post_units`、`receipt_scale` 和 `allow_trial`。试点不自动发放赠额。运维只按经批准的子额度填写。只支持无附加费、无最低收费、单请求合计后按原币指定小数位四舍五入的价格，额外写入费或不确定费用均需另行核定。硬上限和实际账户可用额度须由操作者核实，摘要用于关联证据，不能代替核实。
- 派发事务先锁定账户和活动，按最终请求预留单次完整采购上限。再检查按最贵输入类别、最大输出和锁定汇率两次向上取整的费用能否被上限覆盖。跨工具共享账户的 5 小时及 7 日滚动额度按物理发送次数累计，活动、账户、线路同时受限。消费或超时不返还试点预算。用户钱包仍按人民币零售价独立冻结，入账以可信终态为准，超额封顶并停用同账户的其他试点线路。
- 同账户一次只允许一笔未核对的请求。`-action audit -base <base_version>` 输出白名单字段，按派发时间列出请求、尝试、金额、状态和摘要，不输出请求内容或认证头。缺回执、429、断流、歧义或异常时停止。禁止按时间相近推断对应关系。`pending_evidence` 先走 `cmd/onebridge-review-usage`，逾期释放的请求不得借对账再扣余额。
- 对每笔账单，先执行 `-action reconcile -file <单条回执>` 只读校验，确认后用 `-action record -file <单条回执>` 幂等登记。回执只含 `attempt_id`、`client_request_id`（网关生成）、`supplier_account_id`、`supplier_request_id`（有请求头时必填）、`response_id`、`statement_id`、`tool`、`model`、`tariff_version`、`input_tokens`（含缓存读取）、`cache_read_tokens`、`cache_write_tokens`（确认为 0）、`output_tokens`、`currency`、`amount`（原币十进制字符串）。核对一次冻结、一次派发、一次结算、实扣、释放与零售重算。签收前试点采购成本与毛利为未知。重复回执幂等，冲突、跨账户、缺字段、延迟和退款差异禁止自动补扣。已结算但尚未收到对账行时，保留待匹配状态，到账后可独立核对。
- 任何异常先逐条 `disable` 并保留证据，关停活动和撤销试点绑定应另行核准。不复用旧的活动或快照绕过停用。跨系统无原子提交，派发提交后发生崩溃也按占用预算处理。平台只限制自身派发，无法约束外部直接使用同一凭据产生的支出。

## 离线核对 CSV

从当前页导出账单，逐页去重后按实际费率版本、账户和适用时段分别核对。在私有目录设置 `umask 077`。把同一账户所有工具的 `audit` 结果按尝试编号去重并合并成一个 JSON 数组。没有网关记录的直连样本用 `[]`，仅复算金额。不要制造请求号或账单号。三个输入文件均为仅本人可读的普通文件，CSV 和审计数组各限 16 MiB、1 万条。

```sh
onebridge-route -action review-csv -file scope.json -csv usage.csv -audit attempts.json > review.json
```

此操作不连接数据库、不访问网络。退出成功只代表生成了报告。以下为合成的单档 scope 示例。时间区间左闭右开，允许两端时钟差 1–120 秒，结算单位必须与 CSV 列名相同。

```json
{
  "supplier_account_id":3, "tariff_version":"sample-version", "model":"sample-1",
  "key_name":"fixture", "start":"2026-01-01T00:00:00Z", "end":"2026-01-02T00:00:00Z",
  "window_seconds":15, "currency":"USD", "input_per_million":"1",
  "cache_read_per_million":"0.1", "output_per_million":"2"
}
```

要求 RFC3339 时间及带单位的实际扣费列。普通输入加缓存读对齐 Responses 总输入，按净单价分别计价，整笔保留八位小数，差额为账单减复算。审计记录按账户、价目版本、型号和协议隔离。只核查 `/v1/responses`，同页无关行计入 `out_of_scope_rows`。同一时间段内存在多种价格时先拆分账单，费率未确认时停止。

- `candidate_only` 表示时间和计量字段双向唯一、金额一致，仍缺少真实账单编号。`ambiguous` 包括重复行和同一时间窗多笔同量请求。
- `no_candidate`、`amount_mismatch`、`unsupported_cache_write` 及缺失用量需人工追查。创建量非零时不套用零写费公式。缺列、空数字、超精度金额或重复字段直接拒绝。
- 不把这份诊断报告交给 `record`。它不能签收回执、结算钱包、解锁续轮或作为正式采购利润凭证。原始 CSV 可能含密钥名称和 IP，只保存在私有目录。

## 输出超限与客户扣款

- 最终派发时锁定输入上界、输出上限和价目版本。可信回执超出输出上限时，按实际输入和缓存分项，取原始输出与授权上限的较小值，按原价目整笔重算、舍入一次。实扣最多为重算额、原始零售额和冻结额三者中的最小值。输入预留的余量不能抵扣超出的输出。推理量已包含在总输出中。
- 同一事务内记录差异，停用同一专用账户的所有试点线路。已经预留的另一工具仍需通过派发检查。操作员补录和在线结算走同一检查。输入越界、缺少拆分或无法复算时不扣款，等可信证据或原期限到期释放。释放后收到超限回执只记差异并停线，不重新扣款。
- 私有 `audit` 保留实际 `output_tokens`，另列授权范围内的输出、超出量、`reported_units` 与 `waived_retail_units`（未向用户收取的零售差额）。`estimated_excess_cost_units` 仅为同档报价下的超出成本估算。两者均以 10⁻⁸ 元记录。真实采购成本仍以有唯一关联的账单为准。`cost_units` 为空时不能认定为零成本。
- 用户扣款上限不能限制外部供应商实际扣费。每笔占用完整 `slot_units`，没有唯一匹配的回执时禁止第二笔物理请求，包括工具结果续轮、切换工具和重试。保持原有硬限准入条件。未经明确授权，不改价、不开放试点、不补发请求。
