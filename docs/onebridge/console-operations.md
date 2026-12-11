# 控制台运营与人民币兑换

## 访问边界

用户从 `/dashboard` 进入商业控制台。运营席位在 `/admin/dashboard` 管理客户咨询、价目、公告、兑换码与优惠码、营收与毛利。侧栏底部的「高级运维后台 ↗」在新标签页打开 `/admin/accounts`，原生后台继续负责账号、代理、路由与审计。

服务端按 `ob_console_operator` 的唯一用户 ID、账号状态及管理员角色鉴权。浏览器直接打开原生路径时先进入商业控制台，Vue 查询会话权限后恢复获准的站内目标。每次调用管理 API 都独立鉴权。普通用户及没有运营席位的管理员回到用户端。个人资料与账单的旧书签定位到对应的商业页面。

## 公告

管理员可以保存草稿、预约生效时间、编辑、发布或下线。沿用 `announcements`、受众条件及 `announcement_reads`。用户接口返回标题、分类、正文、发布时间和本人已读状态。生效区间左闭右开，按实际发布时间倒序，同一时间按 ID 倒序。

用户展开正文时保存已读状态。「全部已读」在一次数据库写操作中处理当前可见快照，随后发布的公告仍显示红点。前台每 2.5 秒同步一次。后台轮询验证会话，主动交互可延长网页版登录有效期。

## 兑换与充值优惠

- 管理员每批可签发 1–100 张充值码或优惠码，指定人民币面额或减免百分比、备注及有效期。签发请求使用 UUID 幂等键。生成后可一次复制整批，列表仅显示尾号。未使用码可以作废。
- 用户从扫码充值或透明账单核销。同一事务锁定原生码记录、标记使用、增加可用余额并写入不可变流水。本人重试可得到原回执，其他账号无法重复领取。兑换金额计入可消费赠额，退款以可核验的渠道实付为限。¥20 对应 2,000 分和 2,000,000,000 个钱包单位。
- 优惠比例使用万分比。服务器按分计算报价，建单时重新核对实付。一个码只对应一个订单。支付回执、订单及实际收款金额一致才履约。¥20 商品减免 25% 时收款 ¥15，到账 ¥20，其中 ¥5 计为优惠赠额。部分退款按累计实退比例回收赠额。
- 二维码过期后仍可能收到迟到的支付回执，已预留的优惠码继续绑定原订单。运营人员按原订单和渠道记录核对。注册活动券沿用注册规则。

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

网页接口独立维护，桌面客户端继续使用已锁定的契约。[网页接口规范](../../contracts/onebridge/console-operations.openapi.json) · [浏览器回归](../../deploy/onebridge-site/console-operations-test.mjs) · [账本回归](../../backend/internal/clientbridge/commerce_codes_integration_test.go)
