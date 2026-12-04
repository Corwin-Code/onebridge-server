# 官网与网关发布手册

`onebridge.site` 承载官网与隐私政策、服务条款。中英文 HTML 直接在构建时生成。默认中文，英文入口为同一路径的 `?lang=en`。每种语言的 canonical 和 sitemap 替代链接均落在官网主域名。`www.onebridge.site` 以 301 保留路径与查询参数跳转到官网。

`api.onebridge.site` 的首页、隐私政策与服务条款直接返回相同的 HTML。它们同时是 Google OAuth 品牌信息中登记的三个地址。网关、控制台、OAuth 回调及健康检查继续走 API 域名。三个主机名在当前部署中均使用 DNS Only。

## 构建与验收

从仓库根目录运行以下命令。构建复用前端已锁定的 Vite/esbuild，无浏览器端 CDN 依赖。

```sh
pnpm --dir frontend install --frozen-lockfile
node deploy/onebridge-site/build.mjs
python3 -B deploy/onebridge-site/verify.py --dir deploy/onebridge-site/dist
```

静态发布目录只包含六份 HTML、站点地图、爬虫规则、品牌 SVG 和分享封面。运行中英文切换、两个桌面模式、三个模型估算器、注册、联系、下载弹窗和手机布局的浏览器验收。用首屏绘制时间评估实际访问体验，并记下测试网络和浏览器。公开估算器的示例单价与缓存读取假设均在页面展示，账户的实际费用以当次请求的已发布价目为准。桌面下载入口指向官方发行页。

## 加州节点切换与回滚

1. 从权威 DNS 核对三个 A 记录并确认 API 为 DNS Only。保存当前 Caddyfile、镜像标识及静态目录指向。部署资料、密钥和认证回执保存在私有目录。
2. 将通过校验的十个构建文件安装至托管卷的 `site/releases/<release>/`，以同卷相对软链接 `site/current` 原子切换。Caddy 容器从 `/srv/onebridge/current` 读取。该目录中只放允许公开的文件。
3. 使用生产 Caddy v2.11.9 对候选 Caddyfile 执行 `caddy validate --adapter caddyfile --config <candidate>`。再执行 `caddy reload`。单文件 bind mount 应保留原 inode，重新从容器内的 `/etc/caddy/Caddyfile` 校验、重载并核对摘要。网站只列出静态路径，其他请求返回 404。API 的其余路径使用既有后端，HTTPS 保留 `session_id` 下划线白名单，流式响应立即刷新。
4. 同时升级应用时，先用临时实例运行兼容迁移并通过内部健康检查，再平滑移交。用连续健康检查覆盖整个切换窗口。失败时重载备份的 Caddyfile、恢复上一个静态指向及镜像；已提交账务流水按原值保留。
5. 在具有正常公共 DNS 与系统信任根的主机执行 `python3 -B deploy/onebridge-site/verify.py --live`。加上 `--dir <release>` 可核对线上与发布包逐字节一致。两个域名的三页、两种语言及四个资源都应通过，另核验 www 的 301、官网的网关路径 404 和 API 健康检查。
6. 用合法测试账户会话分别发送两次 `POST /api/v1/client/diagnostics/ping`，仅第二次携带随机 `session_id`。要求均为 200，依次返回 `session_header_seen=false/true` 且两次 `upstream_contacted=false`。只保留状态、布尔值、时间与请求编号。

## 原型与产品边界

视觉基准保留暖米白、深青绿、陶土橙、双拱桥面图标和简洁/专业双模式。语言偏好只存于浏览器。模型线路、折扣和安装包可用性以已验证状态发布。原型中的示例数据用于展示交互，收款、注册、授权和下载分别链接实际入口。真实会话、供应商资料、用户资料和未经清理的原稿放在受 Git 忽略的目录。

| 私有原稿（docs-local/onebridge/prototypes/public-site-v1/） | SHA-256 |
| --- | --- |
| onebridge_ai_claude_code_codex_3.html | f7032f7ecfd28caef8659157b6f42a874b3e3e43cbcd2dbb4dbe521d4b91ad42 |
| sitemap.xml | 904d08bc2c95878dc9c5e82512e44c1652b3dca2ebe42e443be0fa520ad7a46c |

新增获准活动的默认赠额为 ¥5.00，即 500,000,000 个赠额单位，仅用于站内技术验证、不可提现。资格、预算和幂等约束沿用邀请试点流程，历史赠额和重放均取原始金额。[邀请试点运行手册](invitation-runbook.md)
