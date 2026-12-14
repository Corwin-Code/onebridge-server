# 独享线路与零费用验收

`cmd/onebridge-route` 仅供运维主机使用。它不提供 HTTP 端点，不创建用户、账户、活动或价格，不发送模型请求。迁移只建立约束和查询能力。默认所有试点关闭。对外价格和对外可调用状态分别验收。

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
