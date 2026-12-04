# OneBridge Server 开发入口

本仓库维护网关、Vue 控制台和跨端契约。接手时先读交接指南，按其中的命令复跑本地基线。涉及 API 的变更以仓内 JSON 和测试样例为准。[工程交接](docs/onebridge/README.md) · [V1 架构决策](docs/onebridge/onebridge_v1_architecture.md) · [OpenAPI JSON](contracts/onebridge/v1/openapi.json)

- 两仓独立发版。服务端先提供兼容能力，桌面再更新所锁定的契约版本和摘要。配套开发入口见[桌面仓库](https://github.com/Corwin-Code/onebridge-desktop)。
- 同步 Sub2API 必须执行仓内 SOP。从最新 `origin/main` 建独立同步分支和 PR，全部必需 CI 与专项回归通过后才合并。禁止网页 Sync fork 或对已推送的受保护 `main` 执行 `git rebase`。[上游同步 SOP](docs/onebridge/README.md#上游同步-sop)
- 持久的工程决策、验证方法和维护说明写入 `docs/onebridge/` 并从交接指南链接。涉及商户、供应商、真实回执或运营计划的本机资料放在 Git 忽略的 `docs-local/`。公开样例使用合成数据。
