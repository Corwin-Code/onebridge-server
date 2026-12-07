# 官网与网关发布手册

官网主域名是 `onebridge.site`。API 域名直接提供相同的首页、隐私政策和服务条款，供 Google OAuth 品牌审核访问。三个页面的 canonical 均指向官网主域名。`www.onebridge.site` 用 301 保留路径和查询参数。控制台、OAuth、网关和健康检查使用 `api.onebridge.site`。当前三个主机名均为 DNS Only。

## 设计原稿和生产构建

| 构建输入 | SHA-256 |
| --- | --- |
| [完整 HTML 原稿](../../deploy/onebridge-site/landing-source.html) | `0ff3e50c750381f350ee75123063f6e5e6d4003a55288f8d80faabaf52884681` |
| [站点地图原稿](../../deploy/onebridge-site/sitemap-source.xml) | `904d08bc2c95878dc9c5e82512e44c1652b3dca2ebe42e443be0fa520ad7a46c` |

首页直接由完整 HTML 原稿生成。构建从原稿提取 Tailwind 配置，用 3.4.17 CLI 扫描原稿，用保留颜色值的压缩器处理输出。默认颜色优化可能把带透明度的 RGB 转成有舍入误差的 HSL。原稿的样式表和编译样式的层叠顺序影响实际颜色。Lucide 0.460.0、Inter、Noto Sans SC 和 JetBrains Mono 从同源的 `/site-assets/` 加载。字体按原来字重与 Unicode 范围分片，许可证随包发布。核准时浏览器收到的原始字体 CSS 摘要是 `324daa32c5f3ed2176d450a259bf3f7e5665f4f8e76061688df0c9e6295a2fbe`。

从仓库根目录执行。生产发布使用新的空输出目录。

```sh
npm ci --prefix deploy/onebridge-site --ignore-scripts --no-audit
node deploy/onebridge-site/build.mjs deploy/onebridge-site/dist
python3 -B deploy/onebridge-site/verify.py --dir deploy/onebridge-site/dist
```

构建保留原稿的 DOM、标题与正文、自定义样式、双语词典和 SVG。下载、在线率以及预览中的设备与金额沿用原稿展示值。正式控制台、登录、注册分别位于 API 域名的 `/dashboard`、`/login`、`/register`。页脚保留合规摘要弹窗，其标题可打开全文。两个独立合规页面沿用原稿页眉、页脚及双语切换。站点地图保留所交付 XML 的条目和更新时间，构建时统一其域名。

在 390 px 宽度下，原稿按断点收起状态和控制台按钮。1440 px 宽度下五个入口同排。真实发信、OAuth 授权、下载发行与商业可用性各自有独立的验收依据。新增合资格活动的默认赠额为 ¥5.00，等于 500,000,000 个赠额单位，仅用于站内技术验证、不可提现。[邀请试点运行手册](invitation-runbook.md)

## 浏览器验收

使用同一个 Chromium 可执行文件、同一台机器和相同字体环境。原稿从原始文件 URL 打开，线上候选从公共 HTTPS 打开。浏览器测试需要在首次打开原稿时访问原稿列出的外部字体和脚本。生产端的自动资源请求必须全部同源。

```sh
node deploy/onebridge-site/visual-verify.mjs --reference "$APPROVED_HTML" --target https://onebridge.site/ --browser "$CHROME_BIN" --out "$PRIVATE_CAPTURE_DIR"
node deploy/onebridge-site/interaction-test.mjs --target https://onebridge.site/ --browser "$CHROME_BIN"
python3 -B deploy/onebridge-site/verify.py --live --dir deploy/onebridge-site/dist
```

在 1440×900 和 390×844、DPR 1 下覆盖首屏、桌面预览、Bento、模型估算和页脚。高于视口的区域继续分段。待字体和入场动画就绪，无限动画对齐到同一帧，再比较整张截图的 RGBA 与滚动位置。任一像素差异都须排查，浏览器异常和资源失败同样会导致验收失败。截图和线上回执归入受 Git 忽略的私有目录。

## 加州部署与回滚

1. 核对当前生产 Caddyfile 摘要、静态软链接及应用镜像。在节点受限备份目录保存旧 Caddyfile 与旧链接目标。
2. 将干净构建的六份 HTML、站点地图、爬虫规则、图标、分享图和 `site-assets/` 安装至 `site/releases/<release>/`。逐文件比较 SHA-256。Caddy 容器从 `/srv/onebridge/current` 读文件，配置与凭据存放在公开文件集之外。
3. 用生产 Caddy v2.11.9 对候选文件执行 `caddy validate --adapter caddyfile --config <candidate>`。网关保留 HTTPS 的 `expected_underscore_headers session_id`、`flush_interval -1`、既有上游目标和转发头配置。首页资源使用专用路径，Vue 控制台继续使用自己的资源路径。
4. 保留单文件 bind mount 的 inode，写入并回读容器中的 `/etc/caddy/Caddyfile`，再次校验后平滑重载。新资源路由先就绪，再用同一文件系统上的相对软链接原子切换静态版本。全程采样 API 健康检查。出现异常时恢复旧链接和备份配置，校验并重载。
5. 对两个域名验证页面、Content-Type、安全头、canonical 和包体摘要。验证 www 的 301、官网推理路径 404、API 健康检查。使用测试账户分别发送两次 `POST /api/v1/client/diagnostics/ping`，仅第二次携带 `session_id`。均须 HTTP 200，`session_header_seen` 依次为 false、true，`upstream_contacted` 两次均为 false。验收记录只写时间、HTTP 状态、布尔值和请求编号。

## 三端产品发布清单

| 界面 | 唯一 HTML 设计真源 | SHA-256 |
| --- | --- | --- |
| 官网 | `deploy/onebridge-site/landing-source.html` | `7b31d245195aba9b2f6104df44a540ae5f4b88fcfadb143c54ec6b08494aee96` |
| 用户控制台与管理控制台 | `deploy/onebridge-site/console-source.html` | `fd31b74c1dac930b0e5126f58fe576aeecc432062f4545053ae66d7f4c9bc720` |
| 桌面窗口及官网嵌入预览 | `deploy/onebridge-site/window/desktop-source.html` | `6fc9fa992c4b345ff87a0cb757919f267f7a608432c540628b977f0f6442a018` |

- [ ] 使用锁定的 Tailwind 3.4.17 及本地字体和 Lucide 构建。在 macOS 和 Windows 上将桌面包内的整个 `window/` 与同一服务端提交的 `build-window.mjs` 输出逐文件比较。官网预览与桌面窗口共用 HTML、脚本和样式。预览的配置操作不能签发 Key 或写文件。
- [ ] 在 1440×900 与 390×844 逐项比对官网五个区域、桌面两种模式、用户与管理台。记录字体、窗标、三工具两列卡片、语言菜单关闭与持久化。单列实际账户数据、权限、未开放功能以及官网预览改用桌面原型造成的差异。
- [ ] 在生成的静态站点、Vue dist 和桌面 dist 上运行 `python3 deploy/onebridge-site/scan-product.py <目录...>`。保留管理员授权可查的真实金额。未认证浏览器访问控制台必须由真实路由守卫引导登录。
- [ ] 使用测试库验证 WorkBuddy Chat Completions 到 Responses 的工具及流式响应、最终出站封顶、冻结、计量回执、中断与撤销。新计价版本需单独审核启用。完成私有生产边缘双探针复核后记录请求编号。

### 从真实应用入口复验

先构建 Vue、Tauri 渲染器和静态站。在同一台装有 Chromium 的机器上执行以下命令。原型对照使用经核验的 Tailwind 3.4.17 浏览器版缓存。该文件仅在测试机加载。

```sh
node deploy/onebridge-site/product-smoke.mjs --site "$SITE_DIST" --vue backend/internal/web/dist --desktop "$DESKTOP_DIST" --browser "$CHROME_BIN" --out "$REPORT/entrypoints"
node deploy/onebridge-site/compare-surfaces.cjs --site "$SITE_DIST" --desktop "$DESKTOP_DIST" --browser "$CHROME_BIN" --reference-runtime "$REFERENCE_TAILWIND_JS" --entrypoints "$REPORT/entrypoints" --out "$REPORT/visual"
```

浏览器使用合成账户访问实际前端入口及 Vue 路由守卫。Tauri 浏览器测试仅替换系统 IPC，文件写入与恢复由原生测试覆盖。截图和差异计数保存在指定目录，生产节点的 HTTP、授权与边缘回执另外采集。

使用 Vite 开发服务或独立服务器镜像时，控制台从 `frontend/public/site-assets/` 加载本机资源。修改原型或业务字典后，运行 `python3 deploy/onebridge-site/console-assets.py "$SITE_DIST" --write` 保存离线编译结果。CI 逐字节核对这里和 Caddy 静态包内使用的版本。
