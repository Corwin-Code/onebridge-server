# 控制台运营与人民币兑换

## 访问边界

用户从 `/dashboard` 进入商业控制台。运营席位在 `/admin/dashboard` 管理客户咨询、价目、公告、兑换码与优惠码、营收与毛利。侧栏底部的「高级运维后台 ↗」在新标签页打开 `/admin/accounts`，原生后台继续负责账号、代理、路由与审计。

服务端按 `ob_console_operator` 的唯一用户 ID、账号状态及管理员角色鉴权。浏览器直接打开原生路径时先进入商业控制台，Vue 查询会话权限后恢复获准的站内目标。每次调用管理 API 都独立鉴权。普通用户及没有运营席位的管理员回到用户端。个人资料与账单的旧书签定位到对应的商业页面。

## 管理员控制台 V3

视觉基准为 `onebridge_admin_console_v3.html`，SHA-256 为 `f9af55f9cfe8beb91c3fb95e00b20b51d735c9eb829c2f70aae9da6ed798fb80`。在 1440×900 和 1280×800 检查账号菜单、咨询两种状态、价格筛选、公告与码列表、新建弹窗、正常与全零图表。充值赠送页签不在基准稿内，沿用码列表的表格样式。切回用户端后复查六个页面、充值和通知。截图只使用合成数据或已脱敏内容。

- 咨询只保存白名单页面路径，不保留查询参数。余额来自用户钱包，访客和历史记录缺失的字段不推断。关闭后管理员需先重新打开才能回复。客户新消息仍可恢复会话。
- [统一价目表](portal-support-pricing.md#统一价目表)只有一个发布入口。模型按名称或系列查找，筛选切换不丢失已编辑的单价。不得以公开报价数推断可调用模型数。
- 营收按上海时区统计已结算请求中的实付消费，排除充值和赠额。月度指标与近七日模型排行分别聚合。服务成本按请求的不可变定价快照、用量和锁定汇率计算，包含赠额请求的成本。缺失计量或报价时显示待核对。按用量后付的请求计入扣到实付的部分，成本取自用量记录；扣款超过余额形成的欠费已在营收内，欠费合计和欠费账号列在经营页底部。口径见[原生网关钱包计费](native-wallet-billing.md#账户页导出和运营报表)。空集显示零金额、零毛利率和从零开始的图表。

## 公告

运营席位可在新建窗口保存草稿或立即发布。列表支持按状态筛选、发布、下线和删除。已有预约公告继续按原定生效时间处理。沿用 `announcements`、受众条件及 `announcement_reads`。用户接口返回标题、分类、正文、发布时间和本人已读状态。生效区间左闭右开，按实际发布时间倒序，同一时间按 ID 倒序。

用户展开正文时保存已读状态。「全部已读」在一次数据库写操作中处理当前可见快照，随后发布的公告仍显示红点。前台每 2.5 秒同步一次。后台轮询验证会话，主动交互可延长网页版登录有效期。

## 兑换与充值优惠

- 管理员每批可签发 1–100 张充值码或优惠码，指定人民币面额或减免百分比、备注及有效期。签发请求使用 UUID 幂等键。列表和搜索仅返回尾号。执行「复制可用码」时，服务端重新核对身份、筛选条件及有效状态，复制范围覆盖全部匹配页。使用中的优惠码保留原订单约束。仅可用码支持复制与作废。
- 用户从扫码充值或透明账单核销。同一事务锁定原生码记录、标记使用、增加可用余额并写入不可变流水。本人重试可得到原回执，其他账号无法重复领取。兑换金额计入可消费赠额，退款以可核验的渠道实付为限。¥20 对应 2,000 分和 2,000,000,000 个钱包单位。
- 优惠比例使用万分比。服务器按分计算报价，建单时重新核对实付。一个码只对应一个订单。支付回执、订单及实际收款金额一致才履约。¥20 商品减免 25% 时收款 ¥15，到账 ¥20，其中 ¥5 计为优惠赠额。部分退款按累计实退比例回收订单的全部赠额，优惠码折出的和商品自带的一起算；已经花掉的部分从实付余额里扣，规则见[运行手册](invitation-runbook.md)的退款一段。
- 二维码过期后仍可能收到迟到的支付回执，已预留的优惠码继续绑定原订单。运营人员按原订单和渠道记录核对。注册活动券沿用注册规则。
- 充值赠送在「兑换码与优惠码」页的第三个页签。页面列出在售的六个充值档位，逐档填写赠送比例，也可一次填入全部档位。比例是实付额度的百分比，最多两位小数。点两次才保存。服务端只接受 0 到 50%，这个上限用来防手误，不是定价规则。读取和保存走 `GET`、`PUT /api/admin/commerce/topup-offers`，仅运营席位可用，保存写入审计日志。保存请求带上页面当时看到的赠额，期间别处改过就整笔拒绝并重新读取。
- 赠额按档位的实付额度向下取整，写入 `ob_products.grant_units`。结账接受同一金额下所有启用的商品，所以同金额的启用商品一起改。新比例只影响之后新建的订单。订单在创建时记下实付和赠额，已创建未支付的订单仍按下单时的数额到账。赠额可与优惠码叠加，到账后先于实付被消费，退款按上一条的比例回收。用户的充值弹窗在带赠额的档位上显示「送 ¥X」。
- 页面标记由网关下发，脚本随官网静态站发布，两者可能不是同一版。充值赠送页签在标记里默认隐藏，脚本认识它才显示，任一边是旧版时页面保持原样。

## 存量余额码

运营人员先核实原始币种、面额和固定换算率，再将尚未使用的存量码纳入人民币钱包。迁移安装只建立结构。对已核实的码，在受控运维事务中向 `ob_redeem_valuations` 写入 `redeem_id`、`source_currency`、`source_value`、`cny_rate`、`evidence_ref`。原面额不符、已用或过期均会使事务回滚。成功后原码继续有效，换算金额固定在该码上，保留八位人民币小数。币种证据不可改写。

## 本地回归

使用独立 PostgreSQL、Redis 和已启用 OneBridge 的测试服务。准备普通用户、运营席位和未获席位的管理员。扫码测试配置专用渠道并使用合成回执。浏览器脚本只连接回环地址，会对截图中的新码打码。

```sh
# 在 backend/ 执行。ONEBRIDGE_TEST_DATABASE_URL 指向可创建测试库的隔离角色。
go test -count=1 -race -tags=integration ./internal/clientbridge/...
go test -count=1 -tags=integration -run '^TestOneBridgeFullMigrations$' ./internal/repository
go test -count=1 -tags=unit -run 'Test(JWTAuth|OptionalJWTAuth|Announcement|AdminAnnouncement)' ./internal/server/middleware ./internal/service ./internal/handler/admin
```

仓库根运行 `node deploy/onebridge-site/console-operations-test.mjs`。通过本地环境设置 `ONEBRIDGE_E2E_ORIGIN`、`ONEBRIDGE_E2E_OPERATOR`、`ONEBRIDGE_E2E_MEMBER`、`ONEBRIDGE_E2E_UNLISTED_ADMIN` 与专用测试口令 `ONEBRIDGE_E2E_PASSWORD`。可用 `CHROME_BIN` 指定浏览器，`ONEBRIDGE_E2E_EVIDENCE` 指定私有截图目录。脚本核对 1440×900 真实页面、权限、公告已读、扫码优惠、钱包和账单。

充值赠送页另有一项真实浏览器验收，CI 不跑。先构建 Vue 应用，设置 `ONEBRIDGE_TEST_DATABASE_URL` 和指向构建目录的 `ONEBRIDGE_MODEL_E2E_DIST`，在 `backend` 运行 `go test -count=1 -tags=integration ./internal/handler -run '^TestOperatorTopupBonusBrowser$' -v`。浏览器经控制台保存两次赠送比例，用例再核对库里的赠额。页签的交互回归在 `deploy/onebridge-site/console-v3-test.mjs`，随官网构建在 CI 运行。

网页接口独立维护，桌面客户端继续使用已锁定的契约。[网页接口规范](../../contracts/onebridge/console-operations.openapi.json) · [浏览器回归](../../deploy/onebridge-site/console-operations-test.mjs) · [账本回归](../../backend/internal/clientbridge/commerce_codes_integration_test.go)
