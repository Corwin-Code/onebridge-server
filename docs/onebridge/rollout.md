# OneBridge V1 交付与验证

服务端和桌面分别发版。桌面首批平台为 macOS、Windows，托管 Claude Code 的 Messages 和 Codex CLI 的 Responses。邀请试点可以先使用一条已获准、完成真实收退款及对公结算核对的人民币扫码通道。两个 CLI 都须取得逐路真实验证记录。

| 阶段 | 工程验收 | 外部验收 |
| --- | --- | --- |
| 契约 | OpenAPI 3.1.1 `0.1.0-draft.2`。96 个离线场景、原生错误体反例及两种 Messages 鉴权。 | 从实际新加坡出口分别直连供应商和经过网关，核对 SSE 终态、工具续轮、最终上限、回执与账单。 |
| 账户 | PostgreSQL 并发、幂等流水、设备重装轮换、历史余额试算及逐户对账。 | 运营人员确认存量余额来源、资金分类、原币种与额度限制。 |
| 支付 | 渠道核验、入账、退款、活动预算分别测试重复事件及中断恢复。 | 受理场景、通知地址、实际收款、退款与对公结算记录。 |
| 桌面 | 独立安装及升级，两种 CLI 完全退出桌面后完成工具往返，配置可恢复。 | macOS 与 Windows 签名发行物各做一次从新安装到退款的验收。 |

从干净安装开始，记录首笔试用的冻结峰值、实际消费与首字延迟。缓存节省按同一零售价版本核算。没有完整计量时显示未知。公开下载、零售价与售后入口应可在登录前访问。保留专业版 Provider、MCP、Skills 和 Prompts 的原项目回归。

## 本地账本和控制面

启动迁移只扩表。在已有 PostgreSQL 测试数据库上设置 `ONEBRIDGE_TEST_DATABASE_URL` 后，从 `backend` 执行 `go test -count=1 -race -tags=integration ./internal/clientbridge/...`。测试创建独立 schema，完成后清理。真实服务器请求与数据库测试分别记录。

控制面默认关闭。测试部署设置 `onebridge.enabled`、服务端拥有的 HTTPS `onebridge.gateway_origin` 和独立的 32 字节 Base64 `onebridge.binding_replay_key`。所有实例需使用同一密钥。设备 Key 的摘要供在线校验，签发结果在十分钟内可按同一幂等键重取。设备默认有效期九十天。每次使用实际 Key 都重新校验用户和设备状态。定期清理过期重放密文，保留去重结果。

## 旧钱包演练

在测试库配置 `ONEBRIDGE_IMPORT_DATABASE_URL`。把经复核的清单放在私有目录，然后从 `backend` 执行 `go run ./cmd/onebridge-import -version <批次> -manifest <私有文件>`。清单是 JSON 数组，每行包含 `user_id, source_currency, paid, grant, exchange_rate, evidence_ref`。金额、汇率用十进制字符串。原币种为 CNY 时汇率必须为 1。

试算对比原余额、在途冻结、尚在使用的旧 Key、订阅和订单。需要迁移原有限额和主动消费凭据的账户进入人工核对，继续使用旧系统。已确认来源及分桶的账户才进入迁移名单。维护窗口排空旧写入和在途请求，备份后才对已验证的清单使用 `-apply`。每个账户的期初流水、旧余额归零与导入记录在同一事务内提交。重复执行验证原快照。已经产生新流水的账户通过追加更正恢复。

钱包与旧凭据不并存。充值、兑换、体验金和返佣转入在开钱包前执行同一项检查，数据库触发器拦截已开钱包账户新增旧 Key、订阅和订单。返佣转入在加入这项检查之前曾直接开钱包，早于该版本转入过返佣的账户需要复查一次。下面的只读查询应返回零行。有结果时先停用该账户的旧 Key，再按上面的人工核对流程处理。

```sql
SELECT w.user_id FROM ob_wallets w JOIN users u ON u.id=w.user_id
WHERE u.balance<>0 OR u.frozen_balance<>0
   OR EXISTS(SELECT 1 FROM api_keys k WHERE k.user_id=w.user_id AND k.deleted_at IS NULL AND k.status='active')
   OR EXISTS(SELECT 1 FROM user_subscriptions s WHERE s.user_id=w.user_id AND s.deleted_at IS NULL AND s.status='active');
```

## 放量与交接

首批外部邀请前，完成两条协议的逐笔采购核验，取得上游并发批准，并签收预付余额告警及至少一条人工冷备的切换演练。V2 路线图保留多上游自动调度和可复用的供货主体、地区授权与对公采购合规模板。[新加坡部署运维手册](singapore-operations.md)

先用两个新账户分别走完安装、登录、领取试用、工具续轮、核账、扫码续用与恢复。通过后邀请十至二十名开发者，至少连续七天核对渠道实收、钱包、供应商请求和消费流水。异常时暂停相应新订单或线路，继续处理已付款订单、退款和待核预留。供应资格、商户材料、生产凭据、实际价格及原始报告存入私有档案。[工程入口](README.md)
