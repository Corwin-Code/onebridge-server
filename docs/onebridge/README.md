# OneBridge 服务端工程交接

候选代码的本地验证结果和待取得的生产证据见[候选验收记录](v1-candidate-checks-2026-12-03.md)。网关、钱包、试用、收退款及每日对账的操作步骤见[邀请试点运行手册](invitation-runbook.md)。供应商实扣验收、提并发、预付余额告警及冷备切流见[新加坡部署运维手册](singapore-operations.md)。

OneBridge 的网关、Web 控制台和共享契约在此仓库维护。桌面端独立构建、测试和发版。服务端使用 Go、Gin、Ent、PostgreSQL、Redis 和 Vue 3。[V1 架构决策](onebridge_v1_architecture.md) · [桌面端交接](https://github.com/Corwin-Code/onebridge-desktop/blob/main/docs/onebridge/README.md)

## 当前交付状态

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

先看退出码与 JSONL 的末行汇总。dry-run 应列出 96 个场景、外发请求为零。offline 应通过 96 项场景和 11 项保护检查，桩共收到 100 次 POST，包含工具续轮。4 个契约测试和 6 个探测器测试涵盖两种 Messages 鉴权头，以及同状态码下错误体、媒体类型错误的反例。真实路径需要获准的测试分组、可执行的费用上限、CLI 版本及可按请求关联的回执。[专项 CI](../../.github/workflows/onebridge-contract.yml) · [探测器与 fixtures](../../tools/onebridge/)

## 维护与上游同步

`origin` 为 OneBridge fork。初次克隆后若缺少 `upstream`，执行 `git remote add upstream https://github.com/Wei-Shaw/sub2api.git`。查看待同步的差异可执行 `git fetch upstream` 和 `git log --left-right --oneline main...upstream/main`。从 fork 的主干建同步分支，在同一候选合并提交上运行以下两组检查，并记录前后上游 SHA 及候选提交 SHA。

- **Sub2API 原项目**。服务端 Go 版本取自 `backend/go.mod`（当前 1.27.4），前端 CI 使用 Node 24 和 pnpm 9。在仓库根执行 `pnpm --dir frontend install --frozen-lockfile`。主要入口为 `make -C backend test-unit`、`make -C backend test-integration` 和 `make test-frontend`。集成测试需要可用的容器环境。[原项目 CI](../../.github/workflows/backend-ci.yml) · [开发指南](../../DEV_GUIDE.md)
- **OneBridge**。复跑上面的契约、协议与离线探测器测试。PR 2 接入后，每次变更转发器、字段转换、重试或扣费链，都要在真实 PostgreSQL 与供应商桩上复验冻结、出站上限和结算守恒。[接入点与验收条件](onebridge_v1_architecture.md)

## 确认数据库集成测试实际执行

仓储测试的 `TestMain` 先调用 `docker info`。Docker 不可用且未设置 `CI` 时，进程会跳过这组测试并返回成功。正式记录本机验收时，在仓库根运行以下命令。它先验证 Engine 可达，再使用 CI 的失败语义，并关闭 Go 的测试结果缓存。[测试入口与默认镜像](../../backend/internal/repository/integration_harness_test.go)

```sh
docker info >/dev/null && (cd backend && CI=true go test -count=1 -tags=integration ./...)
```

Testcontainers 默认启动临时的 `postgres:18.1-alpine3.23` 与 `redis:8.4-alpine`，由测试创建数据库并应用迁移。已有的本地或共享数据库与本次测试相互独立。要验证其他 PostgreSQL 版本，请单独记录所选镜像及结果。

新增或修改 V1 的公开决策时，同时更新本页状态、对应架构段落及受影响的契约或测试。经脱敏且可复现的设计和测试方法进入公开仓库，经营资料和实扣凭据留在本机。

## 桌面登录与 Web 原型

已放行的 draft.2 继续用于网关与账本。draft.3 新增邮箱验证码、外部浏览器 PKCE 与按账户启用的 TOTP。Web 增量页面、私有原型摘要与逐项验收入口见 [PR 2 实施计划增量](pr2-desktop-auth.md)。
