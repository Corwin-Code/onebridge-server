# WorkBuddy 模型发布与逻辑回滚

> 这份手册写的是预付路径。发布之后，一个模型在 `ob_native_routes` 里加上一行就改成按用量后付：表里的手填价不再生效，公开价变成计费引擎的价，下面“冻结、重试、结算”和思考开关的校验都不再适用。做法和要先确认的事见[原生网关钱包计费](native-wallet-billing.md#让一个模型上这条路径)。发布这一步本身没有变，后付的模型也要先发布。

本手册供审核通过、另获生产发布授权后使用。以下命令不会测试真实模型。仅更新网站文件和应用镜像不能代替模型发布。

## 发布行为

迁移 `271_onebridge_workbuddy_models.sql` 安装四项缺省配置。在已有公开模型的库中，新增项先写为草稿。空库不会初始化商店。重放不会替换既有价格、修改版本、自动公开或恢复已撤回的模型。

| 模型 ID | 输入 | 缓存读取 | 输出 |
| --- | ---: | ---: | ---: |
| `gemini-4-neon` | ¥3.20 | ¥0.32 | ¥16.00 |
| `gemini-4-hydrogen` | ¥1.60 | ¥0.16 | ¥8.00 |
| `deepseek-v4-pro` | ¥4.80 | ¥0.48 | ¥14.40 |
| `deepseek-v4.1-flash` | ¥1.20 | ¥0.12 | ¥4.80 |

单位为人民币元／百万 Token。仅限 WorkBuddy，目标模型名与目录 ID 相同。需要两个经核准、能处理标准 `/v1/chat/completions` 的分组选择。管理员通过 `GET /api/admin/model-route-options` 取实际 ID，确认平台为 `openai`、非独享、标准类型、账号可调度且允许对应模型。不能按名称猜测账号或借用 GPT 线路。该接口仅显示分组和账号数量，无法证明供应商支持特定模型。

管理员发布须有 JWT、管理权限和控制台操作权限。`POST /api/admin/models/workbuddy` 锁定当前目录版本，用一次事务发布四项。版本过期、已有冲突草稿、不可用分组会整体失败。冻结、重试、结算仍使用原有账本。GPT 继续走原适配器。新模型直接转发标准 Chat 消息和工具调用，流式请求内部要求 usage，按客户端选择决定是否对外显示统计块。输入减去缓存命中后按输入价收费，命中及输出各计一次。冲突或残缺的回执不能作为成功结算依据。

公开目录使用 `protocol=chat/completions`。设备请求带 `OneBridge-Contract: 0.1.0-draft.4` 或 `0.1.0-draft.5`，兼容既有计费协议枚举。十个模型对应十二条工具路由，Claude Code 四条、Codex 两条、WorkBuddy 六条。Claude Code 和 Codex 的六条要在模型列入原生线路之后才对客户端列出，见[原生网关钱包计费](native-wallet-billing.md#让一个模型上这条路径)。同一模型的通知已读状态跨撤回和恢复保留。

## WorkBuddy 的 DeepSeek Pro 思考开关

下面的校验只在预付路径上做。模型改成后付之后，`thinking` 和其余字段一样原样转给上游。

`POST /v1/chat/completions` 仅对 `deepseek-v4-pro` 的原生 Chat 路由接受可选的顶层 `thinking`。按 [DeepSeek Chat 协议](https://api-docs.deepseek.com/guides/thinking_mode/) 传 `{"type":"enabled"}` 或 `{"type":"disabled"}`。省略时保留原行为。其他模型、旧 Responses 路由、重复键、额外属性（包括 `budget_tokens`）或未知模式均在冻结前返回 422。

原生请求保留开关、工具和缓存字段。输出上限仍由 `max_tokens` 或 `max_completion_tokens` 指定，结算使用最终返回的 `completion_tokens`，不重复累加其中的思考用量。配置本地测试数据库后，执行 `go test -race -tags=integration ./internal/clientbridge ./internal/handler -run '^(TestWorkBuddyDeepSeekThinking|TestModelCatalogWorkBuddy.*)$'`（在 `backend/` 内运行）。测试使用合成回执，不需要真实凭据。

## 构建和备份

在受信构建机准备获准的合并提交 `REV`、目标 `IMAGE` 和新的输出目录 `OUT`。以下各段使用 Bash，保持失败即停。用既有安全发布通道传输产物，核对清单和镜像摘要。禁止将私有材料放进构建上下文。

```bash
set -euo pipefail
: "${REV:?}" "${IMAGE:?}" "${OUT:?}"
test "$(git rev-parse "$REV^{commit}")" = "$REV"
mkdir -p "$OUT"
mkdir "$OUT/src"
git archive "$REV" | tar -x -C "$OUT/src"
(
  cd "$OUT/src"
  docker buildx build --platform linux/amd64 --build-arg COMMIT="$REV" \
    -t "$IMAGE" --output "type=docker,dest=$OUT/app.tar" .
  npm ci --prefix deploy/onebridge-site
  node deploy/onebridge-site/build.mjs "$OUT/site"
  python3 -B deploy/onebridge-site/verify.py --dir "$OUT/site"
  python3 -B deploy/onebridge-site/console-assets.py "$OUT/site"
  python3 -B deploy/onebridge-site/scan-product.py "$OUT/site"
)
(cd "$OUT" && tar -czf site.tgz -C site . && shasum -a 256 app.tar site.tgz > SHA256SUMS)
```

在服务器使用已经配置好的 `PGSERVICE`，独立受限持久目录 `BACKUP`，已验明来源的发布件目录 `BUNDLE`，现有 Compose 目录 `DEPLOY`，以及同一 `REV` 和 `IMAGE`。确认当日自动备份可读，记录边缘配置，暂停目录编辑并等待在途请求排空。保留旧镜像、静态目录和备份。

```bash
set -euo pipefail
umask 077
: "${DEPLOY:?}" "${BACKUP:?}" "${PGSERVICE:?}" "${BUNDLE:?}" "${REV:?}" "${IMAGE:?}"
cd "$DEPLOY"
mkdir -m 700 "$BACKUP"
ob_compose() { docker compose -p onebridge --env-file .env -f compose.yaml "$@"; }
ob_sql() { psql -X -v ON_ERROR_STOP=1 -Atc "$1"; }
test "$(ob_sql 'SELECT filename FROM schema_migrations ORDER BY filename DESC LIMIT 1')" = 270_onebridge_surface_sync.sql
readlink site/current > "$BACKUP/site.before"
test -s site/current/index.html
docker inspect -f '{{.Image}}' "$(ob_compose ps -q app)" > "$BACKUP/image.before"
docker image inspect "$(cat "$BACKUP/image.before")" >/dev/null
cp -p .env "$BACKUP/env.before"
pg_dump -Fc -f "$BACKUP/before.dump"
test -s "$BACKUP/before.dump"
pg_restore --list "$BACKUP/before.dump" > "$BACKUP/before.list"
pg_restore --file=/dev/null "$BACKUP/before.dump"
(cd "$BACKUP" && sha256sum before.dump image.before site.before > manifest.sha256 && sha256sum -c manifest.sha256)
(cd "$BUNDLE" && sha256sum -c SHA256SUMS)
docker load -i "$BUNDLE/app.tar"
docker image inspect -f '{{.Id}}' "$IMAGE" > "$BACKUP/image.next"
candidate="releases/product-${REV:0:12}"
mkdir -m 755 "site/$candidate"
tar --no-same-owner -xzf "$BUNDLE/site.tgz" -C "site/$candidate"
test -s "site/$candidate/pricing.html"
```

## 切换及发布

沿用站点已有的候选实例和边缘切流程序。`CANDIDATE_IP` 取已核对的应用网络空闲地址，`EDGE_CONTAINER` 取现有边缘容器名。由新版服务启动迁移器按序执行 271，严禁直接写迁移表。候选实例健康并确认迁移完成后，在已排空的应用节点切换。确认所有接流实例已运行新镜像才发布目录。`API` 为批准的服务根地址。`ADMIN_CONFIG` 是仅含操作员授权头的受限 curl 配置文件，权限 0600，不输出其内容。不要启用 shell 跟踪。

```bash
: "${API:?}" "${ADMIN_CONFIG:?}" "${GEMINI_GROUP:?}" "${DEEPSEEK_GROUP:?}"
ob_admin() { curl -q -fsS --config "$ADMIN_CONFIG" "$@"; }
ob_models() { curl -q -fsS "$API/api/v1/public/models" | jq -e '.data'; }
ob_site() {
  test -s "site/$1/index.html"
  ln -s "$1" "site/.next-$$"
  mv -Tf "site/.next-$$" site/current
}
ob_models > "$BACKUP/catalog.before.json"
jq -e '.items|length==6' "$BACKUP/catalog.before.json"
test "$(jq -r '.items|map(.model_id)|sort|join(",")' "$BACKUP/catalog.before.json")" = \
  "claude-fable-5-2,claude-haiku-5-5,claude-opus-5-5,claude-sonnet-5-5,gpt-6.2-sol,gpt-6.3-astra"
: "${CANDIDATE_IP:?}" "${EDGE_CONTAINER:?}"
canary="onebridge-product-${REV:0:12}"
ONEBRIDGE_IMAGE="$IMAGE" EDGE_APP_IP="$CANDIDATE_IP" ob_compose run \
  -d --no-deps --name "$canary" app
test "$(docker inspect -f '{{.Image}}' "$canary")" = "$(cat "$BACKUP/image.next")"
for attempt in $(seq 1 60); do
  if docker exec "$EDGE_CONTAINER" wget -T 3 -qO- "http://$canary:8080/health" | jq -e '.status=="ok"'; then break; fi
  sleep 2
done
docker exec "$EDGE_CONTAINER" wget -T 3 -qO- "http://$canary:8080/health" | jq -e '.status=="ok"'
test "$(ob_sql "SELECT count(*) FROM schema_migrations WHERE filename='271_onebridge_workbuddy_models.sql'")" = 1
test "$(ob_sql 'SELECT count(*) FROM ob_workbuddy_chat_models')" = 4
test "$(grep -c '^ONEBRIDGE_IMAGE=' .env)" = 1
awk -v image="$IMAGE" '/^ONEBRIDGE_IMAGE=/ {$0="ONEBRIDGE_IMAGE=" image} {print}' .env > ".env.next-$$"
mv -f ".env.next-$$" .env
ob_compose up -d --wait --no-deps --pull never app
test "$(docker inspect -f '{{.Image}}' "$(ob_compose ps -q app)")" = "$(cat "$BACKUP/image.next")"
curl -q -fsS "$API/health" | jq -e '.status=="ok"'
ob_site "$candidate"
# 仅在边缘确认恢复指向 app 并排空候选实例后停止本次候选。
docker stop "$canary"
ob_admin "$API/api/admin/model-route-options" |
  jq -e --argjson g "$GEMINI_GROUP" --argjson d "$DEEPSEEK_GROUP" '
    [.data[]|select(.platform=="openai" and .accounts>0)|.group_id] as $ids |
    ([$g,$d] - $ids | length)==0'
rev=$(jq -er '.catalog_version' "$BACKUP/catalog.before.json")
jq -n --argjson v "$rev" --argjson g "$GEMINI_GROUP" --argjson d "$DEEPSEEK_GROUP" \
  '{action:"publish",expected_version:$v,gemini_group_id:$g,deepseek_group_id:$d}' |
  ob_admin -H 'Content-Type: application/json' -d @- "$API/api/admin/models/workbuddy" |
  jq -er '.data.catalog_version' > "$BACKUP/published.version"
test "$(cat "$BACKUP/published.version")" = "$((rev+1))"
ob_models > "$BACKUP/catalog.after.json"
jq -e --slurpfile old "$BACKUP/catalog.before.json" '
  .catalog_version==($old[0].catalog_version+1) and (.items|length)==10 and
  ($old[0].items - .items | length)==0 and
  ([.items[] | select(.tools|index("workbuddy"))]|length)==6 and
  ((.items - $old[0].items) | all(.tools==["workbuddy"] and .protocol=="chat/completions")) and
  ((.items - $old[0].items) | map([.model_id,.input_price_cny,.cache_read_price_cny,.output_price_cny]) | sort)==
  ([["gemini-4-neon","3.20","0.32","16.00"],["gemini-4-hydrogen","1.60","0.16","8.00"],
    ["deepseek-v4-pro","4.80","0.48","14.40"],["deepseek-v4.1-flash","1.20","0.12","4.80"]]|sort)
' "$BACKUP/catalog.after.json"
```

核对上表单价和四个模型 ID，检查官网、计算器、控制台和桌面同步。公开接口和设备接口分别复用其 ETag 验证 304。任何超时先回读目录和发布记录，禁止猜版本重发。若发布未成功且已确认仍是原目录，可直接恢复镜像和静态目录。

## 逻辑回滚

仍在新版实例上按本次成功返回的版本撤回。即使绑定账号后来不可用也允许撤回。若发生 409、读到不同版本或目录不一致，停止自动回切，核对期间的管理员操作。不能直接切回无法识别新线路的旧程序。

```bash
released=$(cat "$BACKUP/published.version")
jq -n --argjson v "$released" '{action:"withdraw",expected_version:$v}' |
  ob_admin -H 'Content-Type: application/json' -d @- "$API/api/admin/models/workbuddy" |
  jq -e --argjson v "$released" '.data.catalog_version==($v+1)'
ob_models | jq -e --slurpfile old "$BACKUP/catalog.before.json" '.items==$old[0].items'
```

只需撤回模型时到此结束。需要回切程序时，先确认没有新的在途请求，配置维护窗口内未出现其他变更，原镜像标签仍对应记录的摘要。按原边缘程序恢复流量。

```bash
(cd "$BACKUP" && sha256sum -c manifest.sha256)
docker image inspect "$(cat "$BACKUP/image.before")" >/dev/null
cp -p "$BACKUP/env.before" ".env.restore-$$"
mv -f ".env.restore-$$" .env
ob_compose up -d --wait --no-deps --pull never app
test "$(docker inspect -f '{{.Image}}' "$(ob_compose ps -q app)")" = "$(cat "$BACKUP/image.before")"
ob_site "$(cat "$BACKUP/site.before")"
curl -q -fsS "$API/health" | jq -e '.status=="ok"'
ob_models | jq -e --slurpfile old "$BACKUP/catalog.before.json" '.items==$old[0].items'
```

保留 271、历史发布、计费版本、请求与账单。正常回滚不删除记录、不重置版本、不回灌旧数据库。
