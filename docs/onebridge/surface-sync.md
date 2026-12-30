# OneBridge 官网与账户服务发布手册

本次交付只包含服务端、官网和网页控制台。合并、接入生产系统、发布与回滚均需另行授权。以下命令供获准的发布人员在相应环境中执行。截图、密钥、订单数据和备份不得进入代码仓。

## 接口与边界

[账户服务增量契约](../../contracts/onebridge/account-sync.openapi.json)沿用 Bearer 用户会话。成功读请求通常返回 `{code,message,data}`，更新成功返回空的 204。用户 ID 只取自登录身份。

| 路径 | 约定 |
| --- | --- |
| `GET /health` | 公开，原始 `{"status":"ok"}`、`Cache-Control: no-store`。不访问数据库、钱包或模型。设备仍可使用既有 `POST /api/v1/client/diagnostics/ping` 校验设备授权。 |
| `GET /api/v1/public/desktop-version` | 公开，`latest_version`、`highlights[]`、`download_url`。只给出官网入口，不访问外部更新服务，不分发可执行文件。 |
| `GET /api/v1/auth/me`、`GET /api/v1/client/account/profile` | 增加或沿用 `nickname`、`avatar`。保留原有字段，后者还提供登录绑定摘要。 |
| `PATCH /api/v1/user/profile`、`PATCH /api/v1/client/account/profile` | 按字段保存，沿用原有 `PUT /api/v1/client/account/profile`。昵称 1–32 个 UTF-16 码元。头像提交 256×256 居中裁切的 PNG、JPEG 或 WebP data URI。校验声明、文件头、解码和尺寸，拒绝 SVG、远程 URL、超过 100 KiB 或边长超过 512 的图片。请求上限 150 KiB。传 `null` 或空串恢复默认。 |
| `GET /api/v1/client/notifications` | `items[]` 合并定向公告、可调用新模型、可用余额低于 ¥10 的提醒及版本更新。可选 `desktop_version` 不带 v 前缀，低于最新版本才展示更新。 |
| `POST /api/v1/client/notifications/{id}/read`、`POST /api/v1/client/notifications/read-all`、`DELETE /api/v1/client/notifications` | 对同一用户当前可见集合操作，沿用列表的版本参数。清空仅隐藏，不删除原公告，不影响其他用户和未来事件。 |
| `GET /api/v1/client/profile` | 回显请求的 `OneBridge-Contract`（`0.1.0-draft.6`、`0.1.0-draft.5` 或 `0.1.0-draft.4`），保持 ETag 和 304。`topup_products[].amount_cny_fen` 为字符串，启用有效支付方式时依次为 2500、5000、10000、20000、50000、100000。迁移不自动启用支付渠道。 |
| `POST /api/v1/client/topups/quote`、`POST /api/v1/client/topups` | 商品和实付均须满足 ¥25 下限。优惠后不足时返回 422 与 `minimum_payment_required`。历史订单和支付回调沿用原始金额。 |
| `GET /api/v1/client/billing/orders`、`POST /api/v1/client/topups/{order_id}/invoice` | 单笔实付满 ¥200，可在网页控制台申请电子发票。扣除成功退款，存在未决退款时暂缓，提交时重新校验。 |
| `GET /api/v1/client/referrals/invite` | 沿用 `https://onebridge.site/?ref=…`，按好友实付金额计算 10% 算力返佣，退款按原规则冲减。 |

桌面参考提交 `3b3abbc21` 以只读方式核对。商品、订单、设备和目录沿用已发布的契约。该提交的头像和昵称使用本地存储，铃铛按本地事件生成，手动检查更新仍打开原发行页。服务端已用两个独立会话验证资料互读，但桌面实际双向同步、通知回执和更新来源切换仍需桌面端调用新增接口。官网展示图来自固定提交的渲染器在隔离 Tauri 窗口中以示例数据运行的画面。

## 构建与离线验收

在干净的仓库根目录运行。`OUT` 指向本次专用临时目录，集成测试使用隔离 PostgreSQL 和 Redis。禁止将真实支付、模型或设备凭据传入。

```sh
set -eu
: "${OUT:?}" "${ONEBRIDGE_TEST_DATABASE_URL:?}" "${ONEBRIDGE_TEST_REDIS_URL:?}"
npm ci --prefix deploy/onebridge-site --ignore-scripts --no-audit
node deploy/onebridge-site/build.mjs "$OUT/site"
python3 -B deploy/onebridge-site/verify.py --dir "$OUT/site"
python3 -B deploy/onebridge-site/console-assets.py "$OUT/site"
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend run lint:check
pnpm --dir frontend run typecheck
pnpm --dir frontend run build
pnpm --dir frontend run test:run
python3 -B deploy/onebridge-site/scan-product.py "$OUT/site" backend/internal/web/dist
node deploy/onebridge-site/navigation-test.mjs --dir "$OUT/site"
node deploy/onebridge-site/session-frame-test.mjs --dir backend/internal/web/dist
python3 -B tools/onebridge/test_contract.py -v
(cd backend && go test -tags=unit ./... && go test -tags=integration ./...)
(cd backend && go test -count=1 -race -tags=integration ./internal/clientbridge/... && go vet -tags=unit ./...)
```

- 验收迁移重放、旧订单查询、优惠后最低实付、净额和退款边界、账户隔离、非法头像、公告已读与软隐藏。
- 官网检查中英文、访客和会员布局。估算器只读取公开模型目录，按场景用量上下浮动 20%，汇率可调整。缓存省费已计入月费，与订阅价格的差额另列。两者不可相加。核对空目录、改价、下架和新增系列。
- 用户端检查六档充值、旧订单、发票、余额悬停精度、微额消费、修改和清空头像、接入指引和邀请链接。管理端与普通账户权限分开验证。

## 未来发布顺序

1. 仅使用审核通过的合并提交。保存当前应用镜像摘要、静态站 `current` 链接和边缘配置。复核同一提交的后端内嵌 Vue、独立官网和资源校验值。准备旧镜像和旧静态包。先在隔离副本演练恢复与迁移。选择低流量窗口，暂停充值、开票和配置写入，排空处理中请求，保留回调重试能力。
2. 在数据库维护终端使用预配置的 `PGSERVICE`。将 `BACKUP` 指向本次专用的受限持久化目录。确认已应用 269 且没有状态异常的迁移，导出全库及原有启停状态。检查每条命令退出码并在隔离恢复库验证可恢复性。

```sh
set -eu
umask 077
: "${PGSERVICE:?}" "${BACKUP:?}"
mkdir -p "$BACKUP"
cd "$BACKUP"
psql -X -v ON_ERROR_STOP=1 -c "SELECT filename FROM schema_migrations ORDER BY filename DESC LIMIT 5"
pg_dump -Fc -f before.dump
test -s before.dump
pg_restore --list before.dump > before.list
pg_restore --file=/dev/null before.dump
psql -X -v ON_ERROR_STOP=1 -c "\copy (SELECT id,enabled FROM ob_products ORDER BY id) TO 'products.csv' CSV HEADER"
sha256sum before.dump products.csv > manifest.sha256
sha256sum -c manifest.sha256
```

3. 在未对外接流的新实例上运行项目既有迁移器，按 `269_onebridge_model_catalog.sql` → `270_onebridge_surface_sync.sql` 的顺序执行。不要手工重复写入迁移账本。270 只调整商品可选状态并补档、放宽开票约束、建立通知回执表与最近入账索引。观察锁等待。核实以下查询返回一次 270、六档金额、新约束和回执表。与备份比对历史订单。

```sh
psql -X -v ON_ERROR_STOP=1 <<'SQL'
SELECT filename FROM schema_migrations WHERE filename LIKE '270%';
SELECT DISTINCT amount_fen FROM ob_products WHERE enabled ORDER BY 1;
SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname='ob_invoice_requests_requested_net_fen_check';
SELECT to_regclass('ob_notification_receipts'),to_regclass('ob_notification_last_credit');
SELECT amount_fen,count(*) FROM ob_topup_orders WHERE amount_fen IN (1000,2000) GROUP BY 1;
SQL
```

4. 先验新实例的健康、登录和只读接口，再切换应用及内嵌控制台。按[官网发布清单](public-site.md)部署同一提交的静态资源并原子切换官网，保留旧文件。以下读请求不调用模型。`API` 和 `WEB` 指向本次已批准的入口，`OUT` 为受限临时目录。

```sh
set -eu
: "${API:?}" "${WEB:?}" "${OUT:?}"
curl -fsS -D "$OUT/health.headers" "$API/health" | jq -e '.status=="ok"'
grep -iq '^cache-control:.*no-store' "$OUT/health.headers"
curl -fsS "$API/api/v1/public/desktop-version" | jq -e '.data.download_url=="https://onebridge.site/downloads" and (.data.highlights|length)>0'
curl -fsS -D "$OUT/catalog.headers" -o "$OUT/catalog.json" "$API/api/v1/public/models"
etag=$(awk 'tolower($1)=="etag:" {sub(/\r$/, "", $2);print $2}' "$OUT/catalog.headers")
test -n "$etag"
grep -iq '^cache-control:.*no-cache' "$OUT/catalog.headers"
test "$(curl -sS -o /dev/null -w '%{http_code}' -H "If-None-Match: $etag" "$API/api/v1/public/models")" = 304
for url in "$WEB/" "$WEB/pricing" "$WEB/downloads" "$API/" "$API/dashboard"; do
  curl -fsSL -o /dev/null -w '%{http_code}\n' "$url"
done
```

5. 用已授权的测试账号在浏览器只读核对六档可选项、历史记录、¥200 提示、头像、通知、首屏图片、估算器和控制台。确认无外部更新请求、浏览器报错或结算异常后恢复写入。无需新建订单或调用模型。

## 回滚

1. 任一迁移或验证失败即停止切流，保留证据。若迁移事务已回滚，核对账本和商品状态后继续使用旧实例。若 270 已提交，先暂停受影响的写入，再恢复旧静态链接、旧应用镜像和原边缘配置。保留回执表、索引和迁移账本，旧实例可忽略它们。
2. 需要恢复旧商品时，在同一备份目录下验证校验和，先比对期间的人工配置变更。仅在确认无冲突、获得数据库操作授权后执行以下逻辑回退。新建的商品只停用，旧商品恢复原启停值。历史订单、账单、用户资料、发票和通知回执均保留。

```sh
set -eu
cd "${BACKUP:?}"
sha256sum -c manifest.sha256
psql -X -v ON_ERROR_STOP=1 <<'SQL'
BEGIN;
CREATE TEMP TABLE original_products (id text PRIMARY KEY, enabled boolean NOT NULL) ON COMMIT DROP;
\copy original_products FROM 'products.csv' CSV HEADER
UPDATE ob_products p SET enabled=s.enabled FROM original_products s WHERE s.id=p.id AND p.enabled IS DISTINCT FROM s.enabled;
UPDATE ob_products p SET enabled=false WHERE p.id IN ('cny-25','cny-50','cny-100','cny-200','cny-500','cny-1000')
  AND NOT EXISTS (SELECT 1 FROM original_products s WHERE s.id=p.id);
SELECT count(*) FROM ob_invoice_requests WHERE requested_net_fen<50000;
COMMIT;
SQL
```

3. 保留兼容新申请的宽松数据库约束，旧程序仍执行旧门槛。若需收紧约束，先处理已受理的较低金额申请，再通过后续迁移复核。不要删改 270 的记录。再次发布时先按已审核的前向修复恢复六档启用状态，迁移器会跳过已有记录。
4. 复查健康、目录、旧订单和回调。只有确认发生数据损坏时，才在独立库恢复备份并对账新增交易，另行批准切换。不可用旧快照直接覆盖新订单。
