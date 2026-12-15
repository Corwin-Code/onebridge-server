# 官网与网关发布手册

官网主域名是 `onebridge.site`。API 域名直接提供相同的首页、隐私政策和服务条款，供 Google OAuth 品牌审核访问。三个页面的 canonical 均指向官网主域名。`www.onebridge.site` 用 301 保留路径和查询参数。控制台、OAuth、网关和健康检查使用 `api.onebridge.site`。当前三个主机名均为 DNS Only。

## 设计原稿和生产构建

| 构建输入 | SHA-256 |
| --- | --- |
| [完整 HTML 原稿](../../deploy/onebridge-site/landing-source.html) | `dc93049ece58baa6c9063fbc29147ff9cdfff0308fbcfb77b188644338463416` |
| [站点地图原稿](../../deploy/onebridge-site/sitemap-source.xml) | `7e4e2d2d60da1d8e09dbb80f4d60968caf32c703053a3de29c29ed7a62ca14a5` |

首页直接由完整 HTML 原稿生成。构建从原稿提取 Tailwind 配置，用 3.4.17 CLI 扫描原稿，用保留颜色值的压缩器处理输出。默认颜色优化可能把带透明度的 RGB 转成有舍入误差的 HSL。原稿的样式表和编译样式的层叠顺序影响实际颜色。Lucide 0.460.0、Inter、Noto Sans SC 和 JetBrains Mono 从同源的 `/site-assets/` 加载。字体按原来字重与 Unicode 范围分片，许可证随包发布。核准时浏览器收到的原始字体 CSS 摘要是 `324daa32c5f3ed2176d450a259bf3f7e5665f4f8e76061688df0c9e6295a2fbe`。

从仓库根目录执行。生产发布使用新的空输出目录。

```sh
npm ci --prefix deploy/onebridge-site --ignore-scripts --no-audit
node deploy/onebridge-site/build.mjs deploy/onebridge-site/dist
python3 -B deploy/onebridge-site/verify.py --dir deploy/onebridge-site/dist
```

构建复用原稿的布局、自定义样式、双语词典和 SVG。下载链接指向官网的下载中心，网关状态仅作静态展示。首页以只读模式嵌入桌面客户端的同一窗口。工具场景展示三份原生配置路径。窗口内侧栏切换工具和账单场景。账单预览展示示例余额与本月缓存省费，费用保留两至四位小数，桌面实际账单仍保留八位小数。控制台、登录、注册分别位于 API 域名的 `/dashboard`、`/login`、`/register`。共用页脚直接链接至独立隐私政策、服务条款和公开价目。站点地图的条目和更新时间取自原稿，构建时统一域名。

首页、手册、合规页和页脚的在线咨询都打开共用抽屉。页脚进入视口时只隐藏悬浮按钮，邮件链接仅保留在页脚及抽屉内。发布前在 1280×800、1440×900 检查菜单、咨询入口、架构图和桌面预览，并核对下载页两种系统下三款工具的完整命令及复制结果。首页缓存节省示例只比较已命中输入的单价，与桌面示例采用相同的普通输入和缓存读取价格，不代表整笔账单折扣。

首页与合规页沿用已验收的导航。自 1024px 起，顶栏单行平铺核心优势、客户端预览、透明价目，细竖线后接用户手册、下载中心。间距自 1280px 起由 20px 增至 28px。小于 1024px 时，右上角汉堡按钮打开包含相同五项的右侧抽屉，支持 Escape、关闭按钮和点击遮罩。常见问题保留在首页正文，下载页与手册沿用各自原稿的页眉。仅已登录用户看到顶栏控制台，访客看到登录和注册。网关状态位于页脚。真实发信、OAuth 授权、下载发行与商业可用性各自有独立的验收依据。新增合资格活动的默认赠额为 ¥5.00，等于 500,000,000 个赠额单位，仅用于站内技术验证、不可提现。[邀请试点运行手册](invitation-runbook.md)

官网、手册、下载、价目和法律页面共用两层页脚。发布时在 1080×800、1440×900 和 390×844 检查版权单行、邮件图标对齐，并确保页脚咨询和邮件入口不受悬浮按钮遮挡，并在同一宽度往返切换两种桌面示例，核对窗口高度一致。官网内嵌预览按当前宽度和语言为两个面板预留共同高度，至少 420px。

托管控制台直接使用现有用户和管理员鉴权。老版本前端调用管理员部署确认接口时得到 `required: false`。发布验收覆盖普通用户及管理员的 Google OAuth 登录、管理接口角色隔离及控制台直达。

### 双语法务页

隐私政策和服务条款由 `deploy/onebridge-site/legal-copy.json` 和 `build.mjs` 生成，官网与 API 域名共用同一套静态文件。更新时同步核对两种语言的日期、正文、联系方式、元信息及实际数据存放地。用 `?lang=en` 直接打开两页，关闭脚本后也应能阅读完整英文正文，启用脚本后验证语言切换与支持入口。发布时一并上传带内容摘要的 `policy.*.js`，并核对两域名同语言的 HTML 与脚本摘要。价目页仅加载自己引用的文字。

## 浏览器验收

使用同一个 Chromium 可执行文件、同一台机器和相同字体环境。原稿从原始文件 URL 打开，线上候选从公共 HTTPS 打开。浏览器测试需要在首次打开原稿时访问原稿列出的外部字体和脚本。生产端的自动资源请求必须全部同源。

```sh
node deploy/onebridge-site/visual-verify.mjs --reference "$APPROVED_HTML" --target https://onebridge.site/ --browser "$CHROME_BIN" --out "$PRIVATE_CAPTURE_DIR"
node deploy/onebridge-site/interaction-test.mjs --target https://onebridge.site/ --browser "$CHROME_BIN"
node deploy/onebridge-site/navigation-test.mjs --dir "$SITE_DIST" --browser "$CHROME_BIN" --screenshots "$PRIVATE_CAPTURE_DIR/navigation"
node deploy/onebridge-site/session-frame-test.mjs --dir backend/internal/web/dist --browser "$CHROME_BIN"
python3 -B deploy/onebridge-site/verify.py --live --dir deploy/onebridge-site/dist
```

在 1440×900 和 390×844、DPR 1 下覆盖首屏、桌面预览、Bento、模型估算和页脚。高于视口的区域继续分段。待字体和入场动画就绪，无限动画对齐到同一帧，再比较整张截图的 RGBA 与滚动位置。任一像素差异都须排查，浏览器异常和资源失败同样会导致验收失败。截图和线上回执归入受 Git 忽略的私有目录。

## 加州部署与回滚

1. 核对当前生产 Caddyfile 摘要、静态软链接及应用镜像。在节点受限备份目录保存旧 Caddyfile 与旧链接目标。
2. 将干净构建的六个页面的十二份中英文 HTML、站点地图、爬虫规则、图标、分享图和 `site-assets/` 安装至 `site/releases/<release>/`。逐文件比较 SHA-256。Caddy 容器从 `/srv/onebridge/current` 读文件，配置与凭据存放在公开文件集之外。
3. 用生产 Caddy v2.11.9 对候选文件执行 `caddy validate --adapter caddyfile --config <candidate>`。网关保留 HTTPS 的 `expected_underscore_headers session_id`、`flush_interval -1`、既有上游目标和转发头配置。首页资源使用专用路径，Vue 控制台继续使用自己的资源路径。
4. 保留单文件 bind mount 的 inode，写入并回读容器中的 `/etc/caddy/Caddyfile`，再次校验后平滑重载。新资源路由先就绪，再用同一文件系统上的相对软链接原子切换静态版本。全程采样 API 健康检查。出现异常时恢复旧链接和备份配置，校验并重载。
5. 对两个域名验证页面、Content-Type、安全头、canonical 和包体摘要。验证 www 的 301、官网推理路径 404、API 健康检查。使用测试账户分别发送两次 `POST /api/v1/client/diagnostics/ping`，仅第二次携带 `session_id`。均须 HTTP 200，`session_header_seen` 依次为 false、true，`upstream_contacted` 两次均为 false。验收记录只写时间、HTTP 状态、布尔值和请求编号。

## 三端产品发布清单

| 界面 | 唯一 HTML 设计真源 | SHA-256 |
| --- | --- | --- |
| 官网 | `deploy/onebridge-site/landing-source.html` | `9839a95f2719ff9f31ab3e55b5859bd7c3ded0153a910a30e9c09abe13538ca0` |
| 用户控制台与管理控制台 | `deploy/onebridge-site/console-source.html` | `fd31b74c1dac930b0e5126f58fe576aeecc432062f4545053ae66d7f4c9bc720` |
| 桌面窗口 | `deploy/onebridge-site/window/desktop-source.html` | `6fc9fa992c4b345ff87a0cb757919f267f7a608432c540628b977f0f6442a018` |

- [ ] 使用锁定的 Tailwind 3.4.17 及本地字体和 Lucide 构建。在 macOS 和 Windows 上将桌面包内的整个 `window/` 与同一服务端提交的 `build-window.mjs` 输出逐文件比较。官网以中英文静态任务示例展示工具接通、账单查询和恢复配置。场景区仅切换本地示例，不加载桌面应用、不读取设备和钱包。
- [ ] 在 1440×900 与 390×844 逐项比对官网五个区域、桌面两种模式、用户与管理台。记录字体、窗标、官网预览三工具在中屏及以上三列等宽、小屏单列，桌面应用保留原布局、语言菜单关闭与持久化。单列实际账户数据、权限、未开放功能以及场景示例与真实桌面操作的区别。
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

## 账户、价格与下载

- 官网和 API 域名的首页与合规页均应直接返回 200。旧入口 `/home` 永久跳转至官网。官网的 `/guide`、`/pricing`、`/downloads` 提供双语内容。
- 官网向 API 域名的专属会话页面询问登录状态。仅该页面允许官网嵌入，只向来源匹配的父窗口发送登录状态。账号菜单另用专用消息通道请求昵称和邮箱。未设置昵称时显示邮箱前缀，设备密钥和会话令牌始终留在 API 域名。首屏及等待登录状态时，主按钮进入控制台。收到访客状态后才显示登录与注册入口。
- 发布前用 `session-frame-test.mjs` 加载 Vue 生产构建的 `/session-status.html`。检查访客、会员和令牌过期后续期三种情况，确认该页只加载同源会话脚本。其 CSP 禁止样式与外站脚本，HTTP 客户端须独立打包，避免引入控制台样式或支付 SDK。
- 注册首先读取服务端支持的登录方式。邮箱验证、注册开放策略、邀请码、频率限制与已开启的 TOTP 共同生效。账号资料和安全偏好在控制台「账号与安全」内编辑。
- `reference-prices.json` 保存按采购目录两倍换算的人民币参考报价。运维私有记录保存获价时间、计价单位和分组限制。标有 `illustrationOnly` 的单价只用于构建预览样例。首页估算器和两处公开价目只读取已开放且可调用的模型。可用模型、真实结算与逐笔账单使用实际开通线路的不可变价目。只有报价而缺少用量回执的线路须继续暂停。
- 签名 DMG 和经过 Authenticode 验证的 NSIS 安装程序 经对应系统安装、签名、公证（macOS）与 SHA-256 复核后，原子放入站点卷的 `installers/OneBridge-macOS-universal.dmg` 或 `installers/OneBridge-windows-x64.exe`。在同目录最后原子替换 `manifest.json`，以完整下载路径为键记录已签名文件的 `sha256` 和字节数 `bytes`。页面核对文件存在、字节数和下载响应头才开放该系统入口。签名包就绪前显示网页控制台和手动接入指南。WorkBuddy 安装入口指向官网的稳定下载页。工具安装入口来自各工具官方文档与包管理器。下载页以系统切换联动三种工具的安装说明。Claude Code 说明区依次提供 Claude 桌面端官方下载入口和手册第 5 节的 Developer Mode 配置指南。发布前从 [Claude 官方下载页](https://claude.com/download) 和 [Homebrew 桌面应用条目](https://formulae.brew.sh/cask/claude) 核对链接。
- 透明账单支持按订单登记发票。实付净额超过 50,000 分且已结算的无争议订单可提交一次。退款变动转入复核。开票服务接入后由适配器回填真实开具凭据和文件，仅原订单所有者可查看、下载。其他开票问题可经支持邮箱处理。
- 已结算返佣转入本人可用余额，资金进入不可提现部分。同一操作重复提交只入账一次。旧返佣按逐户已审核的币种与换算率转换；币种待核时在界面提示。领取体验金、充值收款、开票和返佣转入为独立业务操作。

### 场景与安装包验收

- 维护公开场景时修改 `deploy/onebridge-site/window/session-example.json`。示例使用 `source=illustration`，构建时按样例单价核对输入、缓存读和输出费用。经授权的真实回执使用 `source=settled` 和已入账的 `charged_units`。仅接受工具、模型、三个 Token 数和整数金额，构建拒绝额外字段。账号、请求 ID、原始对话和密钥留在私有环境。桌面实际账单来自已登录会话。
- 在 1080×800、1440×900 复核全部五项导航的顺序、单行显示与语言菜单。检查 1023px 抽屉在放宽至 1024px 时自动关闭；验证页脚两个链接组、版权与联系方式。在 1280×800、1440×900 和 390×844 检查工具窗口、账单、手册及下载。Windows 125%/150% 缩放按对应逻辑宽度和像素比再次测试。下载页根据系统预选安装包并允许手动切换。只有同源清单与真实安装文件头一致时才启用下载。Windows 官网使用签名 NSIS 安装程序，更新器继续兼容 MSI。

### 资源页版式与回归

下载中心和手册直接维护在 `deploy/onebridge-site/downloads-source.html` 与 `guide-source.html`。原始下载稿 SHA-256 为 `9e31ecaf59213dcfd08fb4d38c6400c74d15f475d2bf70199fd484ec448f027a`，带第 5 节的手册稿为 `c2b9cab540151f4d495448f0d7785da1e62ca1239f4e3cc6ec2f2d106f362257`。两份原稿使用相同的 Tailwind 主题、Lucide 版本和字体。页眉、标题、正文和页脚统一将横向内边距放在 `max-w-6xl` 容器内。六个公开页面使用同一份 `public-footer.html`。

在 1080×800、1440×900、390×844 对照原稿和生产页，记录标题带、下载卡、工具面板、手册目录与页脚坐标。分别验证 macOS 与 Windows、三款工具、签名包缺失与可下载状态、中英切换和手册章节深链接。Claude Desktop 手动配置沿用原厂的第三方推理入口。[Claude Desktop 配置窗口](https://claude.com/docs/third-party/claude-desktop/in-app-configuration)


### 网页控制台 V3 发布检查

- 维护 `deploy/onebridge-site/console/`，运行构建后用 `console-assets.py` 同步 Vue 内嵌资源，避免官网与控制台加载不同版本。不要在生成目录直接改样式。导航回归会运行 `console-v3-test.mjs`，用隔离数据覆盖六个用户页、邀请链接、密钥入口与角色边界。
- 以 1440×900、1280×800 分别检查六页、账号菜单、充值、兑换、密钥、编辑资料和官网桌面预览。检查侧栏从 88px 到视口底部上方 24px，所有输入框使用青绿焦点。登录凭据和未脱敏截图留在本机。历史密钥无可恢复的前缀，预览只展示新密钥的非机密前缀，轮换后旧密钥立即失效。
- 控制台与官网共用公开价目。检查未开放型号和空系列均隐藏，目录为空时显示「暂无已开放模型」。检查注册从主域 `?ref=` 保留邀请关系，既有用户不会重新绑定。
- 迁移 265 不追溯旧订单。新订单按实际收款的 10% 记给邀请人，退款成功按原订单受益人冲回。若已转入，负差从后续新返佣中抵扣，不回扣钱包。合计可转金额满 ¥10 后可转入本人不可提现余额。历史返佣保留原记录，只有经核定换算率的可用部分才参与转入。验证重复回调、部分退款、转入重试与并发，排除赠额和兑换码。
