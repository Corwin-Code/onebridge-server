# OneBridge 邀请试点实施与验收

## 服务端入口

启动时应用 253–257 号增量迁移。账本以每元 100,000,000 个整数单位记账。订单保存人民币分。实付和赠额各自对账；模型请求按用量后付，不再冻结，只有退款审核会冻结可退的实付额。未迁移的旧账户继续按原币种运行。迁移前复核来源、订阅、旧 Key、冻结与待付款订单。开户和迁移通过同一用户锁与旧写入互斥，已接管钱包的旧资金入口由数据库拦截。

`onebridge.enabled` 默认关闭。启用时需要服务端控制的 HTTPS 根域 `onebridge.gateway_origin` 和 32 字节 Base64 密钥 `onebridge.binding_replay_key`。所有网关实例共享签发重放密钥，设备鉴权从数据库读取状态。新的安装可通过绑定清单吊销旧设备；同一安装同一工具可带预期旧 ID 原子轮换。

| 操作 | 入口 |
| --- | --- |
| 公开零售价、桌面发行入口、售后 | `/onebridge`，零售价读 `GET /api/v1/public/models`；`GET /api/v1/onebridge/prices` 列出各工具可用的模型，不带价格 |
| 钱包、账单、绑定及订单 | `/onebridge` 登录后，从 `/api/v1/client` 读取 |
| 按用户查账、审核退款申请 | `/admin/onebridge`，管理员二次验证沿用原管理面 |
| 消费 CSV | `GET /api/v1/client/billing/usage.csv`，可用 RFC3339 的 from/to 选择最多 32 天 |
| 管理端主动退款 | `POST /api/v1/admin/onebridge/orders/{order_id}/refunds`，金额为分的整数字符串，使用稳定的 UUID 幂等键 |
| 扫码订单通知 | `POST /api/v1/onebridge/payments/notify/{method}/{instance}`，URL 以原单绑定的渠道实例为准 |
| 内部支付事件 | `POST /internal/v1/payment-events`，只在显式配置私有中继时注册 |

桌面核心契约仍是 `0.1.0-draft.2`。公开网页、管理员和 CSV 的补充接口只供同仓控制台使用。公开价目由计费引擎现算，桌面 profile 列出已发布并列入原生线路的模型。老账和采购侧保留原币种标识。

## 收费线路

模型请求都按用量后付：不冻结，请求结束后按上游回报的实际用量从钱包扣款。线路、准入、扣款和对账见[原生网关钱包计费](native-wallet-billing.md)。本手册早先记录的预付线路规则（`ob_routes` 的价目、冻结、待核和回执试算命令 `onebridge-review-usage`）随预付路径一起删除，历史记录的去向见[预付路径留下的东西](native-wallet-billing.md#预付路径留下的东西)。

新加坡值班人先完成实扣、缓存采样和提并发，再启用供应商预付余额告警并演练冷备切回。现场操作和签收条件见[新加坡部署运维手册](singapore-operations.md)。

先在私有记录确认主体、转售、地区、客户端、测试许可和可承受的费用上限。每种工具在测试环境建好渠道、渠道定价、零售分组和原生 API Key 类型的上游账号，再把模型列入 `ob_native_routes`，步骤见[让一个模型上这条路径](native-wallet-billing.md#让一个模型上这条路径)。首批线路发布前，从新加坡分别实测直连和经网关的两种协议，将请求 ID、工具续轮、供应商回执、计价及账单对照保存到私有位置。

与供应商账单的核对办法见[对账](native-wallet-billing.md#对账)。

## 企业扫码与试用

保持渠道、产品和活动关闭，直到有适用的准入资料。上海企业按实际业务场景签约。只有真实商户批准、成功小额收款、退款和对公结算记录齐备的通道才进入试点。微信服务商 Native 的上游实例使用服务商 appId、mchId 以及特约商户 subMchId；订单的 merchant_ref 记录实际特约商户。支付宝直连接口固定实例、应用与卖家；若合同要求服务商代调用，须完成相应授权链验证再开放该通道。

渠道下单、通知和后台查单都固定到原单快照。每单使用稳定的商户订单号。通知先验签并核对收款主体、币种、金额和原单。可信事件持久化后才向渠道确认。后台用 `FulfillOrder` 单事务记账和更新状态。默认 15 分钟的二维码过期后，迟到的有效付款仍可履约。对用户显示“已付款待入账”与“已到账”。后台按单限频补查，超出自动查单窗口的旧单由商户对账追查。

退款申请由用户在订单页面提交；管理员审核时，同一事务冻结要收回的额度。每笔退款按累计实退金额占订单实收的比例，收回订单的实付额度和订单带来的全部赠额，商品自带的和优惠码折出的都算。钱包先扣赠额，要收回的赠额可能已经花掉：花掉的部分从实付余额里扣，实付余额不够两项之和时审核返回 `insufficient_paid_credit`，欠费中的账号同样被拒。¥100 的商品带 ¥10 赠额、用掉 ¥20 后实付剩 ¥90，最多可退 ¥81.81，再多一分就被拒。被拒时可退上限约为“可用实付 × 订单金额 ÷ 订单实付额度”和“（可用实付 + 可用赠额）× 订单金额 ÷（订单实付额度 + 订单赠额）”两者中较小的一个，向下取到分，并且不超过订单还没退的金额。`ob_refunds` 的 `grant_units` 是这笔退款收回的赠额，`grant_from_paid` 是其中从实付里扣的部分。退款以稳定的原路退款号重试，通过渠道查询确认实际金额、订单和商户后结算。渠道未给出可信终态时保持预留。渠道明确终结且没有出款的退款释放冻结，订单恢复为可退，再次退款须重新申请并使用新的退款号。这样的终态有两种：微信退款查询返回 `CLOSED`；支付宝退款请求返回 `ACQ.TRADE_HAS_FINISHED`（已超过退款期限），且随后的查询没有成功记录。微信的 `ABNORMAL` 不是终态，资金停在退款中间账户，在商户平台或异常退款接口处理成功后转为成功，此前保持预留。支付宝退款请求的其他业务失败不算已受理，按渠道要求以原退款号重发。微信服务商订单自首笔退款起查单状态为 `REFUND`，退款前取订单总额时与 `SUCCESS` 同样接受，其他状态不发起退款。支付宝退款查询带 `query_options=gmt_refund_pay`，渠道默认不返回退款时间，缺少它无法生成退款凭据。真实渠道验收须对同一订单做两笔部分退款，并核对支付宝查询返回了退款时间。赠额不折成现金退回。迁移 `279_onebridge_refund_grant.sql` 把 `ob_refunds.coupon_grant_units` 改名为 `grant_units`，上一个版本处理退款的语句在新库上会因为找不到列而失败，别的功能不受影响；回退到上一个版本期间不要审核退款，待处理的退款等升回来之后继续。内部中继按合同约定的私有网络部署；直接 TLS 对端、签名时间窗、nonce、签名密钥的商户与事件权限均会校验。`onebridge.relay_keys` 每项包含 id、issuer、merchant、secret（至少 32 字节 Base64）与 allow_refund；通过私有网络策略阻止公网反向代理转发此路径。主机切换后仍调用同一事件入库和履约函数。[微信服务商退款回归](../../backend/internal/payment/provider/wxpay_onebridge_partner_test.go) · [微信退款终态回归](../../backend/internal/payment/provider/wxpay_onebridge_refund_test.go) · [支付宝退款回归](../../backend/internal/payment/provider/alipay_onebridge_refund_test.go) · [退款对账回归](../../backend/internal/handler/clientbridge_refund_integration_test.go) · [退款收回赠额回归](../../backend/internal/clientbridge/refund_grant_integration_test.go)

预留超过一天的退款用下面的只读查询列出，逐笔在渠道商户平台核实后按渠道指引处理。`request_accepted` 为假表示渠道一直没有受理这笔退款请求。

```sql
SELECT r.id,r.order_id,r.amount_fen,r.request_accepted,e.occurred_at FROM ob_refunds r
  JOIN ob_wallet_entries e ON e.operation_id='refund-hold/'||r.id
 WHERE r.state='reserved' AND e.occurred_at<now()-interval '1 day' ORDER BY e.occurred_at;
```

首批试用通过审核的邀请名单进入 `ob_trial_eligibility`，以用户和活动唯一约束，每日预算与赠额流水在同一事务内提交。活动使用 `welcome` 或桌面构建时约定的 ID。关闭原注册赠额并核对旧账历史；上线前已花完且来源不可追溯的存量用户留待审核。新建活动默认每人 ¥5.00，对应 500,000,000 个不可提现的赠额单位。迁移前的活动沿用既定面值，历史流水和幂等重放保留原金额。活动的 `daily_budget_units` 为空表示不设每日上限。

面向所有新注册账号的赠额不走名单，在管理员控制台的「新注册赠额」页签开关，到账不需要领取。规则和接口见[运营控制台手册](console-operations.md)。名单活动与它互不影响，同一账号可以各得一次。

进件等待期间仅向获邀种子用户发免费码。复用原生发码时选择零面值的邀请码，核对码已核销且绑定到该用户后，按活动名单录入 `ob_trial_eligibility`，通过现有领取入口发 OneBridge 赠额。资格表按活动与用户去重，一码一户另以原生单次核销记录核对。保留批次、有效期、预算与核销记录。[原生邀请码](../../backend/internal/service/redeem_service.go) · [注册核销](../../backend/internal/service/auth_service.go) · [OneBridge 领取入账](../../backend/internal/clientbridge/trial.go)

原生余额兑换码写入 `users.balance`，数据库会拦截已开 OneBridge 钱包账户的旧余额写入。如需提供余额码一键兑换，先把单码核销与 OneBridge 赠额流水接入同一事务，验收并发重兑、预算耗尽与旧余额不变。上海企业禁止通过 USDT 或任何虚拟货币收款，内测码只发免费权益。首个通道完成实收、退款与对公核对后停发过渡码，按原约定处理已发码，桌面开启内嵌扫码。既有赠额保留，新订单进入实付账。[钱包隔离与活动约束](../../backend/migrations/257_onebridge_payments.sql)

## 对账、停单与候选版

在 `backend` 用只读数据库角色设置 `ONEBRIDGE_RECONCILE_DATABASE_URL`，执行 `go run ./cmd/onebridge-reconcile -day YYYY-MM-DD -statements /private/path/statements.json`。规范化渠道数据以原付款/退款发生日为准，模型用量以请求开始日为准，两者采用新加坡日界。输入可使用如下结构。原始账单及转换记录另外保存在私有位置。

```json
{"payments":[{"order_id":"fixture-order","provider_trade_no":"fixture-trade","amount_fen":10000}],"usage":[{"receipt_id":"fixture-request","input_tokens":80,"output_tokens":20}]}
```

退款行包含 refund_id。命令检查每户四个钱包投影与流水和，以及实收/退款事件的履约状态、供应商用量和未能解释的请求。编译后的命令退出码 0 表示已提供的两份完整对账表均对平，2 表示发现差异，3 表示缺少外部证据。数据日期和完整性由导出方确认；另按服务商结算周期核对手续费、净额、退款和对公入账。邀请前用真实采购账单复算毛利。

出现账差、异常扣费、重复入账或泄露时，关闭受影响的 `ob_routes.enabled` 或 `ob_payment_channels.enabled`，继续处理存量事件、待核预留、退款和吊销。上线前备份数据库和密钥，在独立环境恢复并重新对账。下载安装、领取 ¥5.00、两种 CLI 完成工具往返、扫码到账和原配置恢复均需真机证据。观察至少 7 天再判断扩量，按 CLI 分别统计首次成功率、转付费、付费活跃和实测毛利。[首发范围与验收表](rollout.md)
