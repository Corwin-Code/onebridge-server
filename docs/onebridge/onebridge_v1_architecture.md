# OneBridge V1 架构决策

本文记录 `0.1.0-draft.2` 对应的工程决策。PR 1 已实现契约与离线探测器。下文的账户冻结、支付履约和独立桌面发行分别由 PR 2、PR 3 和 PR 4 交付。[交付状态和复跑命令](README.md) · [OpenAPI JSON](../../contracts/onebridge/v1/openapi.json)

## 两个仓库与两条原生数据路径

| 边界 | 职责与接口 |
| --- | --- |
| OneBridge Server | 服务端发布版本化 OpenAPI JSON。已有登录与刷新接口负责用户会话，拟增的 `backend/internal/clientbridge/` 对接 Gin、Wire 和既有服务，提供绑定、profile、账单、试用、查单和诊断。Web 控制台负责订单补查、退款、设备吊销与对账。[路由装配](../../backend/internal/server/router.go) · [Wire 入口](../../backend/cmd/server/wire.go) |
| OneBridge Desktop | 简洁版和专业版通过本机偏好 `experienceMode = simple / professional` 切换，共享 Provider 和接管状态。桌面承载 CLI 接入、扫码、余额、最近用量和诊断。专业版保留已有第三方 Provider、MCP、Skills 和 Prompts。[桌面工程交接](https://github.com/Corwin-Code/onebridge-desktop/blob/main/docs/onebridge/README.md) |
| 模型访问 | Claude Code 使用原生 Messages，Codex CLI 使用原生 Responses。两端独立发版，桌面锁定服务端契约提交、版本和摘要。模型请求保留各协议的鉴权、JSON、SSE 终态与错误格式。检查实际分组的最终出站协议和输出封顶。[网关分流](../../backend/internal/server/routes/gateway.go) |

### 身份、恢复与诊断

用户会话和刷新令牌由桌面保存在系统钥匙串。供应商凭据只在服务端使用。桌面将可单独吊销的设备 Key 写入相应 CLI 原生配置，两种 CLI 在桌面完全退出后仍可使用。设备 Key、用户会话和供应商凭据的权限各自独立。

登录用户通过 `GET /api/v1/client/devices` 找回本人的绑定。按用户、安装 ID、工具串行修改同一槽位。显式轮换携带幂等键、`rotate: true` 和当前的 `expected_binding_id`。同一事务签发新代次并吊销旧代次，旧绑定的迟到撤销只能命中旧代次。装出新的安装 ID 时，用户可从列表辨认并单独撤销原绑定。

免费 `diagnostics/ping` 始终要求用户会话。仅提供 `binding_id` 能证明服务端绑定状态。额外提交原生文件里的设备 Key 才能验证实际密钥、代次和所有权。体检停在网关，V1 可复制脱敏结果和请求 ID。服务端诊断码上报安排在 V1.5。[诊断与绑定契约](../../contracts/onebridge/v1/openapi.json)

## 账户、用量与出站上限

现行规则：三个工具的设备 Key 请求都按用量后付，所有账号都一样。不冻结，请求结束后按实际用量和计费引擎的现行价扣款，费用超过余额时差额记为欠费；独享线路用专属分组来做，同样后付。规则写在契约 draft.5 里。下面各条里的冻结、出站上限和结算（“准入”“每次实际出站”“结算与恢复”，以及“记账单位”里的 `tariff_version`）是 V1 最初的预付设计，留作决策记录：预付路径和建在它上面的独享试点线路已经删除，只有历史记录还按这些口径读出。[原生网关钱包计费](native-wallet-billing.md) · [预付路径留下的东西](native-wallet-billing.md#预付路径留下的东西) · [契约 draft.5](../../contracts/onebridge/v1/draft.5/openapi.json)

- **记账单位。** 用户侧统一 CNY 服务额度，`10^8` 个账本单位为 ¥1。PostgreSQL 用 `BIGINT`，API 用十进制整数字符串和 `credit_scale = 8`。实付 CNY 订单另以分计。每个不可变 `tariff_version` 锁定来源报价、原币种或采购单位、固定换算、倍率、收费档和舍入方式，冻结、结算及冲正可用原价重算。Vue、桌面、管理员和 CSV 应能逐笔核对同一金额。[原有计价](../../backend/internal/service/billing_service.go) · [Vue 金额格式器](../../frontend/src/utils/format.ts)
- **准入。** 所有预付请求采用严格冻结，`ε = 0`。同一 PostgreSQL 事务校验账户可用额与并发，持久化预留 `H`。费用上界包括完整输入、工具定义、适用的缓存写价、推理及有效输出上限。低余额或试用账户跨设备、跨两种 CLI 并发为 1。工具模式优先尝试 4096，只有路线和模式验收通过才可降到 2048，同时遵守调用方显式上限。手动思考须满足相应模式的预算约束。
- **每次实际出站。** 检查转换后的最终请求、每次收费重试和备用路线，确保已批准的总预算覆盖全部尝试。上限可能在 OAuth 转换或兼容重试中被删除，这两处都要验收。余额不足、预算模式不兼容、并发已满、线路上界未经证实分别返回 402、422、429、503。[Codex 转换](../../backend/internal/service/openai_codex_transform.go) · [Responses 重试](../../backend/internal/service/openai_responses_rejected_field_retry.go)
- **结算与恢复。** 按请求幂等捕获已证实的消费并释放余量。`H` 是准入时的预估上界。独享线路的客户扣款封顶于 `H`，超界成本由平台承担并暂停线路核查。其余线路按回执的实际用量结算，超过 `H` 的部分只从未冻结的可用余额补扣，余额不足的差额由平台承担并记差异，线路继续服务。断流或超时保留可恢复的待核预留，到核账期限仍无凭据则释放。账本写入、余额投影与幂等流水在同一事务提交。接入前需盘点旧余额单位与写入口，经试算逐户核对期初值。[现有扣费仓储](../../backend/internal/repository/usage_billing_repo.go) · [结算口径](portal-support-pricing.md#统一价目表)
- **可核对的用量。** 输入、输出、缓存读写与 TTFT 来自可追溯观测，未知用省略或 `null`，已证实的零保留 `0`。Responses 输入总量已含缓存子集。今日消费按 `Asia/Singapore` 归属，缓存节省按同一零售价版本和完整用量重算。会话绑定沿用网关及 Redis，分别验证标识到达、线路复用和供应商报告的实际缓存读取。[账单和用量字段](../../contracts/onebridge/v1/openapi.json)

## 支付与履约

桌面提交商品 ID、支付方式及幂等键，按订单权属轮询，使用返回的 `qr_payload` 在本机生成二维码。界面区分等待确认、已支付待入账、额度已到账。关窗再打开时恢复原订单。

渠道适配器先验签、核对商户、订单、交易号、实付金额及币种，再持久化可信支付事件。消费端按事件和渠道交易去重，调用 `fulfill_order(order_id)`，在同一账务事务更新额度并插入唯一流水。主动查单和重复通知走同一条履约路径，退款关联原单并追加冲正。试用发放按用户及活动去重。[已有支付路由](../../backend/internal/server/routes/payment.go) · [已有履约服务](../../backend/internal/service/payment_fulfillment.go)

V1 在同一进程投递事件。未来将验签适配器分离部署后，通过私有 TLS/HMAC 中继投递相同事件，保留时间窗、nonce 防重放及持久事件去重。成功应答表示事件已可靠接收，订单到账由核心账本确认。内部中继独立于桌面 OpenAPI。

人民币收款限企业签约的官方服务商原生扫码（微信 Native 或支付宝扫码），资金直结企业对公账户。项目禁止上海企业接入 USDT 或任何虚拟货币收款。进件期间可向获邀种子用户发免费内测兑换码，权益计入 OneBridge 赠额并受活动预算约束。首个通道完成批准、小额收款、原路退款与对公结算核对后，桌面启用内嵌扫码续费。[企业扫码与内测操作](invitation-runbook.md)

## 上线验收

1. PR 1 从新加坡出口分别验证直连与经网关两条路径，每条覆盖 Messages、Responses、真实 CLI 的流式终态、完整工具续轮及可关联账单。真实调用以获准的供应商、分组和可执行的预算为前提。
2. PR 2 让多个连接争用同一账户，核对物理 POST 数、有效上限、账户并发、余额守恒、崩溃恢复与重复结算。用同一充值样本核对桌面、Vue 用户页、管理员和导出。
3. PR 3 验收重复回调、晚付、断链重投、部分退款与活动重复领取。每笔可信交易只产生一次对应入账。
4. PR 4 验收与 CC Switch 并存、接管冲突、设备轮换、导出脱敏和独立签名升级。完全退出桌面，再在新终端用两个 CLI 完成原生请求。[桌面验收入口](https://github.com/Corwin-Code/onebridge-desktop/blob/main/docs/onebridge/README.md)

### 对外开放前的运营准入

- **供货与计量。** 核对书面条款覆盖实际采购主体、转售、客户地区和客户端许可，对公付款与签约主体可追溯。先在新加坡使用分组专用小额 Key 实测直连与网关的 Messages、Responses。以每笔采购明细验证纯 token 计价、最终输出硬限及真实缓存读数。未核实的 Kiro Credit 分组保持关闭。
- **上游容量。** 实测签收后申请提高供应商并发，获批后才能发出外部邀请。按供应商共享配额配置更低的 OneBridge 出站并发，覆盖两个工具、全部 Key 和网关实例。保留批准记录、配置快照与实测在途峰值。
- **余额与冷备。** 在新加坡部署采购余额低水位告警，验证值班人能收到低位、失联及恢复通知。至少一条独立冷备保持零生产流量，按已售协议验收主备切换及回切。已出站的请求依原预留核账。[新加坡部署运维手册](singapore-operations.md)
- **零售价。** 首批按经核实的采购成本加价 **50%–100%** 测算，即同币种、同计量档的采购单价乘以 **1.5–2**。每个已准入分组按输入、输出和缓存各档锁定采购单价、换算率与成本加价率，生成不可变 `tariff_version`。采购实扣与两种 CLI 的首笔消费对平后发布。对外展示原生用量、按同一价目计算的缓存节省和桌面接通体验，命中率按实测披露。

## draft.3 桌面认证增量

在 draft.2 财务和设备契约之上增加邮箱验证码自动注册与系统浏览器 OAuth。主题、原生配置与批量接管由桌面负责。详细接口、既有服务复用边界及 Web 施工验收见 [PR 2 增量实施计划](pr2-desktop-auth.md)。
