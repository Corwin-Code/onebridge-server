# OneBridge 服务端工程交接

[统一模型目录与离线验收](portal-support-pricing.md#统一价目表) · [渠道定价校验](native-pricing-vectors.md) · [原生网关钱包计费](native-wallet-billing.md) · [独享线路（专属分组）](native-wallet-billing.md#专属分组)

候选代码的本地验证结果和待取得的生产证据见[候选验收记录](v1-candidate-checks-2026-12-03.md)。网关、钱包、试用、收退款及每日对账的操作步骤见[邀请试点运行手册](invitation-runbook.md)。供应商实扣验收、提并发、预付余额告警及冷备切流见[新加坡部署运维手册](singapore-operations.md)。

OneBridge 的网关、Web 控制台和共享契约在此仓库维护。桌面端独立构建、测试和发版。服务端使用 Go、Gin、Ent、PostgreSQL、Redis 和 Vue 3。[V1 架构决策](onebridge_v1_architecture.md) · [桌面端交接](https://github.com/Corwin-Code/onebridge-desktop/blob/main/docs/onebridge/README.md)

当前官网与 API 网关部署在加州。官网、用户和管理员控制台的最新原型、双域名部署和回归入口见[官网发布手册](public-site.md)。Claude Code、Codex 和 WorkBuddy 各用专属的设备绑定，三个工具的请求都按用量后付：模型在管理端发布并列入原生线路后提供，没有列入的不提供，见[让一个模型上这条路径](native-wallet-billing.md#让一个模型上这条路径)和 [WorkBuddy 的聊天请求](native-wallet-billing.md#workbuddy-的聊天请求)。早先先冻结后结算的预付路径和独享试点线路已经删除，留下的历史记录见[预付路径留下的东西](native-wallet-billing.md#预付路径留下的东西)。[三工具契约 draft.6](../../contracts/onebridge/v1/draft.6/openapi.json)写的是按用量后付的规则，并在 draft.5 上增补了登录接口，发送 draft.5 或 draft.4 的桌面端照旧得到所发送的版本。[模型目录契约 2.1](../../contracts/onebridge/model-catalog.openapi.json)

官网与网页控制台的登录期限、在线咨询、模型价目发布和验收入口见[官网与控制台运行手册](portal-support-pricing.md)。

商业控制台的访问边界、公告、人民币核销、充值折扣与本地验收见[运营控制台手册](console-operations.md)。

## 初始 V1 阶段验收记录

| 阶段 | 已有证据 | 下一项验收 |
| --- | --- | --- |
| PR 1 契约与协议 | OpenAPI 3.1.1，契约 `0.1.0-draft.2`。两种协议 × 两条路径 × 24 个合成场景通过离线回归。 | 新加坡实际出口直连供应商、经网关转发两条路径，各自验证 Messages 和 Responses。四项 live 状态均为 `NOT_RUN`。 |
| PR 2 控制面与计费 | PostgreSQL 钱包、存量试算、设备绑定、免费 ping、元面值 Web 与两条原生出站均已接入。供应商桩覆盖最终封顶、用量结算和断流待核。 | 导入经复核的存量清单，在新加坡用实际设备 Key 逐笔对照供应商回执。[实施及复跑入口](rollout.md) |
| PR 3 支付与试用 | 可信事件、幂等入账、主动查单、部分退款和试用预算已通过 PostgreSQL 用例，支持停用渠道后继续处理存量。 | 获准的商户渠道做真实小额收退款、银行结算和日对账。[运行手册](invitation-runbook.md) |
| PR 4 独立桌面发行 | 桌面候选分支已接入独立标识、双模式、CLI 接管与恢复，保留专业版。 | 两个平台验签、安装、升级，退出桌面后分别完成两个 CLI 的真实工具往返。 |

契约原件位于服务端。首个可复查的公开快照为 `08487ecfc5f7ed969afe02c7c4ba894ab9ead73c`，文件 SHA-256 为 `a09daac48c63998fb9013c06ee2eef4f6c8297aab679a44102265fa9116a961b`。添加可选字段时，同步验证旧样例中的字段缺省和实测零。变更新增必填项时需与桌面约定新的兼容版本。[当前契约](../../contracts/onebridge/v1/openapi.json) · [固定快照](https://github.com/Corwin-Code/onebridge-server/blob/08487ecfc5f7ed969afe02c7c4ba894ab9ead73c/contracts/onebridge/v1/openapi.json)

## 从干净检出复跑 PR 1

在仓库根目录、已激活的 Python 虚拟环境中执行。CI 使用 Python 3.11，探测器支持 Python 3.9 及以上。本机 TLS 测试另需 OpenSSL。首次安装固定版本校验器需要包源，已有依赖后可离线复跑。

```sh
python -m pip install 'openapi-spec-validator==0.7.2'
python -B tools/onebridge/probe_routes.py --dry-run --matrix all
python -B tools/onebridge/probe_routes.py --offline --fixtures tools/onebridge/fixtures
python -B tools/onebridge/test_contract.py -v
python -B tools/onebridge/test_probe_routes.py -v
```

先看退出码与 JSONL 的末行汇总。dry-run 应列出 96 个场景、外发请求为零。offline 应通过 96 项场景和 11 项保护检查，桩共收到 100 次 POST，包含工具续轮。契约和探测器测试涵盖两种 Messages 鉴权头，以及同状态码下错误体、媒体类型错误的反例。真实路径需要获准的测试分组、可执行的费用上限、CLI 版本及可按请求关联的回执。[专项 CI](../../.github/workflows/onebridge-contract.yml) · [探测器与 fixtures](../../tools/onebridge/)

Responses 验收脚本兼容同一响应在排队和开始执行时各发一次 `response.created`。仅接受相同模型和响应 ID 从 `queued` 转为 `in_progress`，期间不得出现输出、工具参数或计量数据。只认一个终态，第二个终态或终态后的数据均须失败。可运行 `python -B tools/onebridge/test_probe_routes.py QueuedResponsesTests -v` 单独复核。

## 上游同步 SOP

每 **2–4 周**按固定周期评估一次 Sub2API，平时忽略 GitHub 的 `behind` 提示。只有上游发布高危安全补丁，或 OneBridge 需要新模型协议适配时，才提前发起同步。禁止使用 GitHub 网页的 **Sync fork** 按钮，禁止对已推送且受保护的 `main` 执行 `git rebase`。

**建分支与合并。** 从干净工作树操作，确认 `origin` 指向 `Corwin-Code/onebridge-server`、`upstream` 指向 `Wei-Shaw/sub2api`。初次克隆缺少上游时执行 `git remote add upstream https://github.com/Wei-Shaw/sub2api.git`。从刚获取的 `origin/main` 创建独立分支 `sync/upstream-YYYYMMDD`。

```sh
git fetch origin
sync_branch="sync/upstream-$(date +%Y%m%d)"
git switch --no-track -c "$sync_branch" origin/main
git fetch upstream && git merge upstream/main
```

如有冲突，仅在同步分支解决，逐个暂存已核对的文件，再执行 `git merge --continue`。同步 PR 只包含上游合并及必要适配。记录触发原因、`origin/main` 和 `upstream/main` 的完整 SHA、候选 `HEAD` 和冲突取舍，再向 OneBridge fork 的 `main` 提交 PR。

```sh
git push -u origin "$sync_branch"
gh pr create --repo Corwin-Code/onebridge-server --base main --head "$sync_branch"
gh pr checks "$sync_branch" --repo Corwin-Code/onebridge-server --required --watch
```

**合并门槛。** 原项目测试和 OneBridge 专项须在同一候选 SHA 上实际执行。全部必需 CI 通过、下列重点回归有通过证据后，才可合并。若等待期间主干前进，在同步分支执行 `git fetch origin && git merge origin/main`，推送后按新的候选 SHA 重验。合并后按 PR 的合并 SHA 回读 `main` 的 `push` 运行，记录最终结论及失败作业链接。

**触发与清理。** 特性分支通过 PR 跑 CI。继续推送只取消同一 PR 中同一工作流的旧运行。`main` 推送独立验收，定时安全扫描与版本标签发布保持独立。GitHub 合并后自动删除源分支。本地清理前先核对 `git status --porcelain -uall`、`git worktree list` 和 `git branch --merged origin/main`，保留有独立提交或未保存改动的分支和工作树。

**部署脚本检查。** `shell` 在 Ubuntu 运行。Apple 容器生命周期测试沿用模拟容器，Linux 下仅为测试进程适配 BSD `stat` 参数和 `plutil -extract` 读取。文件权限来自真实文件。修改 Apple 部署脚本时，在 macOS 仓库根目录另跑 `/bin/bash deploy/tests/apple-container-test.sh`，确认系统自带命令兼容。

- **原项目 CI。** Go 版本取自 `backend/go.mod`，Node 和 pnpm 版本见工作流。在仓库根执行 `pnpm --dir frontend install --frozen-lockfile`、`make -C backend test-unit`、`make -C backend test-integration` 和 `make test-frontend`。集成测试需要可用的容器环境。CI 把这两个目标拆成四份并行：`unit-rest`、`unit-service-1`、`unit-service-2` 和 `integration`，必过检查 `test` 只汇总这四份的结果。`internal/service` 的单元测试按用例名对半分。`integration` 那份只跑打了 `integration` 标签才多出文件的包，名单在运行时现算；其余包的无标签用例已在单元那三份里跑过，这里用 `go vet -tags=integration ./...` 确认它们在该标签下仍能编译。同步上游时若 `backend/Makefile` 的这两个目标或上游的 `test` 任务有改动，对照工作流里的命令一并核对。[原项目 CI](../../.github/workflows/backend-ci.yml) · [开发指南](../../DEV_GUIDE.md)
- **拒绝、目录与历史记录。** 设备 Key 的请求只有后付一条路径。用真实 PostgreSQL 核对：没有后付路径或模型没有列出时三个工具都返回 503，工具与接口对不上返回 403，都不留冻结；模型发布后要列入原生线路才对外列出，下架和分组停用随即生效；预付时期的记录仍能从账户汇总、导出和运营报表读出；迁移 278 在还有未了结的预付请求、试点记录或带标记的上游账号时拒绝执行。[入口的拒绝](../../backend/internal/handler/clientbridge_gateway_integration_test.go) · [目录生命周期](../../backend/internal/handler/clientbridge_models_integration_test.go) · [历史记录的读取](../../backend/internal/clientbridge/native_usage_integration_test.go) · [迁移的保护](../../backend/internal/clientbridge/store_integration_test.go)
- **原生网关钱包计费。** Claude Code、Codex 和 WorkBuddy 的设备 Key 都走原生网关，用量在请求结束后从钱包扣，模型列入 `ob_native_routes` 才提供。独享线路用 Sub2API 的[专属分组](native-wallet-billing.md#专属分组)来做：被授权的账户从专属分组提供，同样后付。一个模型有两家上游时，把两个上游账号放进同一个分组、用优先级排[主备](native-wallet-billing.md#主备线路)，选账号和出错后换账号都是原生网关的行为。同步上游后核对文档列出的九处改动和网关聊天接口的两处行为，并跑整链路测试：赠额先扣、欠费后拒绝、扣款失败重试且只扣一次、并发上限、聊天请求在流式和非流式下都按用量扣费、一个分组两家上游时先主后备。[改动清单与测试命令](native-wallet-billing.md#同步上游时要核对的地方) · [整链路测试](../../backend/cmd/server/onebridge_native_integration_test.go)
- **原生路径的功能门。** 这条路径默认全部放行：客户端要什么就原样转给上游，包括网页搜索、服务端压缩和各价格档。上游另收而没算进用户账单的成本由零售价覆盖、靠对账来看。默认只拒绝留在上游的状态（`previous_response_id` 等），拒绝时 `reason` 为 `unsupported_feature`。名单 `onebridge.native_gate` 留作刹车：某一项成本失控时写一条配置把它单独禁掉，不用发版。标记为放行的内部账号不受名单限制，上游回报的搜索次数等分项记在 `ob_native_ungated_requests`。对账：任何账号的请求用到搜索、代码执行、另起的模型调用或指定地区时在 `ob_native_extras` 留一行，运营报表和管理员控制台按天列出扣款、成本和这几样的合计，拿去对供应商的实扣。[放行的代价](native-wallet-billing.md#放行的代价) · [对账](native-wallet-billing.md#对账) · [禁掉一项功能](native-wallet-billing.md#禁掉一项功能) · [名单的写法](native-wallet-billing.md#名单在配置里) · [放行账号](native-wallet-billing.md#放行账号) · [判断代码](../../backend/internal/clientbridge/native_gate.go)
- **币种与契约。** 以 ¥1 为对照，比较订单 100 分、钱包 100,000,000 单位，以及 Web、账单和 CSV 的 CNY 展示。旧账与采购保留原币种，预付时期的记录按当时锁定的 `tariff_version` 读出。跑 OpenAPI draft.2／draft.3、离线路由及兼容样例，核对桌面锁定的契约摘要。[OneBridge 专项 CI](../../.github/workflows/onebridge-contract.yml) · [计费与契约决策](onebridge_v1_architecture.md)

## 确认数据库集成测试实际执行

仓储测试的 `TestMain` 先调用 `docker info`。Docker 不可用且未设置 `CI` 时，进程会跳过这组测试并返回成功。正式记录本机验收时，在仓库根运行以下命令。它先验证 Engine 可达，再使用 CI 的失败语义，并关闭 Go 的测试结果缓存。[测试入口与默认镜像](../../backend/internal/repository/integration_harness_test.go)

```sh
docker info >/dev/null && (cd backend && CI=true go test -count=1 -tags=integration ./...)
```

Testcontainers 默认启动临时的 `postgres:18.1-alpine3.23` 与 `redis:8.4-alpine`，由测试创建数据库并应用迁移。已有的本地或共享数据库与本次测试相互独立。要验证其他 PostgreSQL 版本，请单独记录所选镜像及结果。

新增或修改 V1 的公开决策时，同时更新本页状态、对应架构段落及受影响的契约或测试。经脱敏且可复现的设计和测试方法进入公开仓库，经营资料和实扣凭据留在本机。

## 桌面登录与 Web 原型

已放行的 draft.2 继续用于网关与账本。draft.3 新增邮箱验证码、外部浏览器 PKCE 与按账户启用的 TOTP。Web 增量页面、私有原型摘要与逐项验收入口见 [PR 2 实施计划增量](pr2-desktop-auth.md)。draft.6 让站点的人机验证与登录并存：网页取验证码前先过人机验证，桌面端经系统浏览器登录，规则、接口和本地验证方法见[人机验证与登录并存](pr2-desktop-auth.md#人机验证与登录并存)。账号可以另设密码作为第二种登录方式，设置、重置、输错暂停的规则见[账号密码](pr2-desktop-auth.md#账号密码)。
