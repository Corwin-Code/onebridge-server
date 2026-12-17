import sample from './session-example.js';

    function buildLogoSvg(size) {
      return `
        <svg width="${size}" height="${size}" viewBox="-3.5 -1 105 105" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
          <path fill="#D97757" fill-rule="evenodd" d="M23 9H93V68H77V25H23Z"/>
          <path fill="#141413" fill-rule="evenodd" d="M5 33H69V94H5ZM21 48.5V78H53V48.5Z"/>
        </svg>
      `;
    }

    const I18N = {
      zh: {
        simple: '简洁版',
        pro: '专业版',
        avail: '可用',
        login: '登录',
        savings: '本月缓存省费',
        navTools: '我的 CLI 工具',
        navProviders: '多供应商管理',
        navMcp: 'MCP 与 Prompts',
        navBilling: '余额、账单与价目',
        navDevices: '设备与密钥',
        vaultBadge: '系统钥匙串',
        openConsole: '打开网页控制台',
        switchAccount: '登录 / 切换账号',
        bannerTitle: 'Claude Code、Codex 与 WorkBuddy',
        bannerSub: '将专属设备密钥安全直写原生配置文件，退出桌面端后终端依然直连。',
        enableAll: '一键接通全部工具',
        enabledAll: '全部已接通',
        connected: '已接通',
        ready: '待接通',
        cfgBtn: '查看写入配置',
        claudeSub: '原生协议直连 · 粘性缓存已开启',
        codexSub: 'CLI 与桌面端共用配置',
        wbSub: '本地配置 · 直接使用原生工具',
        proTitle: '多供应商路由与本地快照',
        proSub: '自由切换 OneBridge 直连或自备 Key，切换前自动归档本地配置快照。',
        proSwitch: '热切换当前主线路',
        proNode1: 'OneBridge 官方直连（主力）',
        proNode2: '自备 Anthropic Official Key（备用）',
        billingTitle: '账户余额与近期消费',
        billingSub: '新账号自动赠体验金 · 人民币面值直充永不过期',
        topupBtn: '微信 / 支付宝扫码充值',
        devicesTitle: '本机设备绑定与密钥轮换',
        devicesSub: '轮换会更新本地配置并作废旧密钥，不影响其他电脑',
        rotateBtn: '一键轮换本机 Key',
        mcpTitle: 'MCP 服务与提示词模板',
        mcpSub: '专业模式下统一管理本机 MCP 工具并同步到 Claude Code、Codex 与 WorkBuddy'
      },
      en: {
        simple: 'Simple Mode',
        pro: 'Pro Mode',
        avail: 'Avail',
        login: 'Sign in',
        savings: 'Cache savings this month',
        navTools: 'My CLI Tools',
        navProviders: 'Providers',
        navMcp: 'MCP & Prompts',
        navBilling: 'Balance & Usage',
        navDevices: 'Devices & Keys',
        vaultBadge: 'Secured in macOS Keychain',
        openConsole: 'Open Web Console',
        switchAccount: 'Sign In / Account',
        bannerTitle: 'Claude Code, Codex & WorkBuddy',
        bannerSub: 'Save your device key securely in each tool’s settings. Your terminal stays connected after you quit.',
        enableAll: 'Enable All Tools',
        enabledAll: 'All Connected',
        connected: 'Connected',
        ready: 'Ready',
        cfgBtn: 'Inspect Config',
        claudeSub: 'Automatic conversation caching',
        codexSub: 'Shared by CLI and Desktop.',
        wbSub: 'Add a custom model in your local settings',
        proTitle: 'Multi-Provider Routing & Snapshots',
        proSub: 'Switch between OneBridge Direct and BYOK providers with automatic snapshots.',
        proSwitch: 'Switch Active Route',
        proNode1: 'OneBridge Direct (Primary)',
        proNode2: 'BYOK Anthropic Official (Fallback)',
        billingTitle: 'Balance & Recent Requests',
        billingSub: 'New accounts receive trial credit · Top-up credits never expire',
        topupBtn: 'WeChat / Alipay QR Top-Up',
        devicesTitle: 'Machine Binding & Key Rotation',
        devicesSub: 'Rotation updates local settings and revokes the old key.',
        rotateBtn: 'Rotate Machine Key',
        mcpTitle: 'MCP Servers & Prompts',
        mcpSub: 'Manage local MCP servers in Pro Mode across Claude Code, Codex & WorkBuddy'
      }
    };

    const languages = [{code:'zh', label:'简体中文'}, {code:'en', label:'English'}];
    const toolNames = {claude_code:'Claude Code',codex_cli:'Codex (CLI / Desktop)',workbuddy:'WorkBuddy'};
    const text = v => String(v ?? '—').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
    function money(units) {
      if (!/^\d+$/.test(units ?? '')) return '—';
      const n=BigInt(units); return '¥'+n/100000000n+'.'+(n%100000000n).toString().padStart(8,'0').replace(/0+$/,'').padEnd(2,'0');
    }
    const state = {lang:'zh',mode:'simple',tab:'tools',snapshot:{local:{},routes:[],bindings:[],recent:[],providers:[],extensions:[]}};
    let port;
    const choices=new Map();
    function candidates(tool) {
      return (state.catalog?.items||[]).filter(m=>m.tools.includes(tool));
    }
    function selected(tool) {
      const rows=candidates(tool);
      return rows.find(m=>m.model_id===choices.get(tool)) || rows[0];
    }
    function catalogView() {
      const zh=state.lang==='zh',rows=state.catalog?.items||[];
      const intro=rows.length ? (zh?'模型与单价 · ¥ / 百万 Token':'Models · ¥ / 1M tokens') :
        state.catalog ? (zh?'精选模型接入中':'Selected models coming soon') :
        state.catalog===null ? (zh?'价目暂时无法加载':'Prices unavailable') : (zh?'正在加载价目…':'Loading prices…');
      return `<section class="public-models">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h3 class="font-bold text-sm text-charcoal-950">${intro}</h3>
          <div class="flex gap-3">
          ${!rows.length?`<button type="button" id="d-catalog-chat">${zh?'在线咨询':'Live chat'}</button>`:''}
          <button id="d-refresh-models" type="button">${zh?'刷新价目':'Refresh prices'}</button>
          </div>
        </div>
        ${rows.length?`<div class="public-rate-list">${rows.map(row=>`<div data-model-id="${text(row.model_id)}">
          <div><strong>${text(row.display_name)}</strong><small>${row.tools.map(tool=>text(toolNames[tool])).join(' · ')}</small></div>
          <div class="public-rates">${(zh?['输入','缓存读取','输出']:['Input','Cache read','Output']).map((name,i)=>`<span><small>${name}</small>¥${text([row.input_price_cny,row.cache_read_price_cny,row.output_price_cny][i])}</span>`).join('')}</div>
          </div>`).join('')}</div>`:''}
      </section>`;
    }
    function picker(tool) {
      if(preview)return '';
      const rows=candidates(tool);
      const zh=state.lang==='zh';
      if(!rows.length)return `<span class="text-xs text-charcoal-500">${zh?'暂无可选模型':'No models yet'}</span>`;
      return `<div class="model-pills" role="group" aria-label="${text(toolNames[tool])}">
        ${rows.map(m=>`<button type="button" data-tool-model="${tool}" data-choice="${text(m.model_id)}" aria-pressed="${m===selected(tool)}">${text(m.display_name)}</button>`).join('')}
        </div>`;
    }
    function acceptCatalog(data){
      state.catalog=data;
      for(const tool of choices.keys())if(!candidates(tool).some(m=>m.model_id===choices.get(tool)))choices.delete(tool);
      closeModal();
    }
    function previewReceipt(model){
      if(!model)return [];
      const counts=[sample.input_tokens-sample.cache_read_tokens,sample.cache_read_tokens,sample.output_tokens];
      const components=[model.input_price_cny,model.cache_read_price_cny,model.output_price_cny].map((price,i)=>{
        const [whole,part='']=price.split('.');
        return BigInt(counts[i])*BigInt(whole+part.padEnd(2,'0'));
      });
      return [{...sample,tool:model.tools[0],model:model.display_name,
        component_units:components.map(String),charged_units:String(components.reduce((a,b)=>a+b,0n))}];
    }
    const params = new URLSearchParams(location.search);
    const preview = params.has('preview');
    const platform = /^Mac/.test(navigator.platform) ? 'mac' : /^Win/.test(navigator.platform) ? 'windows' : 'other';
    if (!preview) document.documentElement.dataset.native = platform;
    if (preview) {
      document.documentElement.dataset.preview = 'true';
      state.lang = params.get('lang') === 'en' ? 'en' : 'zh';
      state.tab = params.get('preview') === 'billing' ? 'billing' : 'tools';
      state.snapshot.available = '12840000000';
      state.snapshot.savings = '2410000000';
      document.addEventListener('onebridge-preview-view', ({detail}) => {
        if (!detail || !['tools','billing'].includes(detail.tab) || !['zh','en'].includes(detail.lang)) return;
        if (state.tab === detail.tab && state.lang === detail.lang && state.previewModel===detail.model) return;
        state.previewModel=detail.model;
        state.snapshot.recent=previewReceipt(detail.model);
        state.tab = detail.tab;
        state.lang = detail.lang;
        render();
      });
      state.snapshot.local = Object.fromEntries(Object.keys(toolNames).map(tool => [tool, {managed:true}]));
    }

    function requestCharge(units) {
      if (!/^\d+$/.test(units ?? '')) return '—';
      const amount = BigInt(units);
      // Only the website example rounds charges to four decimal places.
      if (preview) return money((amount + 5000n) / 10000n * 10000n);
      return '¥' + (amount / 100000000n) + '.' + (amount % 100000000n).toString().padStart(8, '0');
    }

    function requestRow(r) {
      const zh = state.lang === 'zh';
      const fields = [[zh ? '总输入 Token' : 'Total input tokens', r.input_tokens],
        [zh ? '缓存读 Token' : 'Cache-read tokens', r.cache_read_tokens],
        [zh ? '输出 Token' : 'Output tokens', r.output_tokens]];
      const breakdown = r.component_units ? '<dl class="border-t border-cream-200 pt-3 space-y-1">' +
        [(zh?'未缓存输入':'Uncached input')+' · '+(r.input_tokens-r.cache_read_tokens), (zh?'缓存读取':'Cache reads')+' · '+r.cache_read_tokens,
         (zh?'输出':'Output')+' · '+r.output_tokens].map((label,i) => '<div class="flex justify-between gap-2"><dt>'+label+'</dt><dd class="font-mono">'+requestCharge(r.component_units[i])+'</dd></div>').join('')+'</dl>' : '';
      return `<article data-request class="claude-card rounded-xl px-4 py-3.5 space-y-3 text-xs"><div class="flex flex-wrap justify-between gap-2"><span class="font-semibold">${text(toolNames[r.tool])} · ${text(r.model)}</span><strong class="font-mono tabular-nums">${requestCharge(r.charged_units)}</strong></div><dl class="grid grid-cols-3 gap-2">${fields.map(([label,count]) => `<div><dt class="text-charcoal-500">${label}</dt><dd class="font-mono tabular-nums">${text(count)}</dd></div>`).join('')}</dl>${breakdown}</article>`;
    }

    function action(name, fields={}) {
      if (port && !preview) port.postMessage({name,fields});
      else showToast(state.lang==='zh'?'请在桌面客户端中进行此操作':'Open the desktop app to use this action');
    }
    function isManaged(tool) {return state.snapshot.local?.[tool]?.managed===true;}
    function prefer(key,value) { actionPreference(key,value); render(); }
    function actionPreference(key,value) {
      state[key]=value;
      if (!preview) { try {localStorage.setItem('onebridge.window.'+key,value);} catch {} }
      port?.postMessage({name:'preference',fields:{key,value}});
    }
    function showToast(msg) {
      const container = document.getElementById('toast-container');
      const el = document.createElement('div');
      el.className = 'pointer-events-auto fade-in flex items-center gap-2.5 px-4 py-3 rounded-xl bg-charcoal-950 text-cream-50 text-xs font-medium shadow-xl border border-white/10';
      el.innerHTML = `<span class="w-1.5 h-1.5 rounded-full bg-clay-500 shrink-0"></span><span>${text(msg)}</span>`;
      container.appendChild(el);
      setTimeout(() => { el.style.opacity = '0'; el.style.transition = 'opacity .25s ease'; setTimeout(() => el.remove(), 260); }, 2600);
    }

    function toolHeader(tool, description) {
      const d = I18N[state.lang], connected = isManaged(tool);
      const badge = `<span class="shrink-0 whitespace-nowrap rounded-full text-[11px] font-semibold ${preview ? 'px-2 py-0.5' : 'px-2.5 py-1'} ${connected ? 'bg-teal-50 text-tealcta-700 border border-teal-200/70' : 'bg-cream-100 text-charcoal-500'}">${connected ? d.connected : d.ready}</span>`;
      const subtitle = `<p class="text-xs text-charcoal-500 mt-1">${description}</p>`;
      if (!preview) {
        const icon = {claude_code:'terminal',codex_cli:'square-code',workbuddy:'panels-top-left'}[tool];
        return `<div class="tool-title">
          <span class="tool-icon"><i data-lucide="${icon}"></i></span>
          <div><h3>${toolNames[tool]}</h3>${subtitle}</div>
          ${badge}
        </div>`;
      }
      const title = tool === 'codex_cli' ? `Codex <span class="sr-only ${state.lang === 'zh' ? 'lg:not-sr-only' : ''} text-[11px] font-medium text-charcoal-500">(CLI / Desktop)</span>` : toolNames[tool];
      return `<div>
        <div class="flex items-center justify-between gap-1">
          <h3 class="font-heading font-bold text-sm text-charcoal-950">${title}</h3>
          ${badge}
        </div>
        ${subtitle}
      </div>`;
    }

    function render() {
      const d = I18N[state.lang];
      const nav = preview ? [
        {id:'tools',label:state.lang==='zh'?'一键接通工具':'Connect tools',icon:'terminal'},
        {id:'billing',label:state.lang==='zh'?'透明用量与账单':'Usage and billing',icon:'wallet'}
      ] : state.mode === 'simple'
        ? [
            { id: 'tools', label: d.navTools, icon: 'terminal' },
            { id: 'billing', label: d.navBilling, icon: 'wallet' },
            { id: 'devices', label: d.navDevices, icon: 'key-round' }
          ]
        : [
            { id: 'tools', label: d.navTools, icon: 'terminal' },
            { id: 'providers', label: d.navProviders, icon: 'server' },
            { id: 'mcp', label: d.navMcp, icon: 'blocks' },
            { id: 'billing', label: d.navBilling, icon: 'wallet' },
            { id: 'devices', label: d.navDevices, icon: 'key-round' }
          ];
      if (!nav.some(x => x.id === state.tab)) state.tab = 'tools';

      let main = '';
      if (state.tab === 'tools') {
        main = `
          <div class="space-y-6 ${preview ? '' : 'fade-in'}">
            <div class="connect-banner rounded-2xl bg-clay-50/75 border border-clay-200/80 p-6 flex flex-col sm:flex-row sm:items-center justify-between gap-4">
              <div class="space-y-1">
                <div class="font-heading font-bold text-base text-charcoal-950">${d.bannerTitle}</div>
                <div class="text-sm text-charcoal-500">${d.bannerSub}</div>
              </div>
              <button id="d-enable-all" type="button" class="shrink-0 px-5 py-2.5 rounded-xl btn-primary text-xs font-semibold">${Object.keys(toolNames).every(isManaged) ? d.enabledAll : d.enableAll}</button>
            </div>
            ${preview?'':catalogView()}
            <div class="tool-cards grid grid-cols-1 md:grid-cols-3 gap-2 sm:gap-4">
              <article class="claude-card lift-card min-w-0 rounded-2xl p-3 ${preview ? 'lg:p-4' : 'sm:p-5'} flex flex-col justify-between gap-4 md:grid md:grid-rows-subgrid md:row-span-3 md:justify-stretch">
                <div>${toolHeader('claude_code', d.claudeSub)}${picker('claude_code')}</div>
                <div data-config-path class="claude-well rounded-xl px-2 py-2 min-w-0 font-mono text-[11px] text-charcoal-700 whitespace-nowrap overflow-x-auto">~/.claude/settings.json</div>
                <div class="flex items-center justify-between pt-2 border-t border-cream-100">
                  <button id="d-cfg-claude" type="button" class="text-xs font-medium text-charcoal-500 hover:text-charcoal-950">${d.cfgBtn}</button>
                  <span class="text-[11px] font-medium text-charcoal-400">${state.lang === 'zh' ? '直连原生配置' : 'Native Config'}</span>
                </div>
              </article>
              <article class="claude-card lift-card min-w-0 rounded-2xl p-3 ${preview ? 'lg:p-4' : 'sm:p-5'} flex flex-col justify-between gap-4 md:grid md:grid-rows-subgrid md:row-span-3 md:justify-stretch">
                <div>${toolHeader('codex_cli', d.codexSub)}${picker('codex_cli')}</div>
                <div data-config-path class="claude-well rounded-xl px-2 py-2 min-w-0 font-mono text-[11px] text-charcoal-700 whitespace-nowrap overflow-x-auto">~/.codex/config.toml</div>
                <div class="flex items-center justify-between pt-2 border-t border-cream-100">
                  <button id="d-cfg-codex" type="button" class="text-xs font-medium text-charcoal-500 hover:text-charcoal-950">${d.cfgBtn}</button>
                  <span class="text-[11px] font-medium text-charcoal-400">${state.lang === 'zh' ? '直连原生配置' : 'Native Config'}</span>
                </div>
              </article>
              <article class="claude-card lift-card min-w-0 rounded-2xl p-3 ${preview ? 'lg:p-4' : 'sm:p-5'} flex flex-col justify-between gap-4 md:grid md:grid-rows-subgrid md:row-span-3 md:justify-stretch">
                <div>${toolHeader('workbuddy', d.wbSub)}${picker('workbuddy')}</div>
                <div data-config-path class="claude-well rounded-xl px-2 py-2 min-w-0 font-mono text-[11px] text-charcoal-700 whitespace-nowrap overflow-x-auto">~/.workbuddy/models.json</div>
                <div class="flex items-center justify-between pt-2 border-t border-cream-100">
                  <button id="d-cfg-wb" type="button" class="text-xs font-medium text-charcoal-500 hover:text-charcoal-950">${d.cfgBtn}</button>
                  <span class="text-[11px] font-medium text-charcoal-400">${state.lang === 'zh' ? '直连原生配置' : 'Native Config'}</span>
                </div>
              </article>
            </div>
          </div>`;
      } else if (state.tab === 'providers') {
        main = `
          <div class="space-y-6 fade-in">
            <div class="claude-dark-card rounded-2xl p-6 text-cream-50 flex flex-col sm:flex-row sm:items-center justify-between gap-4">
              <div><div class="font-heading font-bold text-base text-white">${d.proTitle}</div><div class="text-xs text-stone-300 mt-1">${d.proSub}</div></div>
              <button id="d-pro-sw" type="button" class="shrink-0 px-4 py-2.5 rounded-xl btn-primary text-xs font-semibold">${d.proSwitch}</button>
            </div>
            <div class="grid grid-cols-1 md:grid-cols-2 gap-5">
              ${state.snapshot.providers.map(p => `<article class="claude-card rounded-2xl p-6 space-y-2.5"><div class="font-bold text-charcoal-950">${text(p.name)}</div><div class="text-xs text-charcoal-500">${text(p.tool)}</div></article>`).join('')}
            </div>
          </div>`;
      } else if (state.tab === 'mcp') {
        main = `
          <div class="space-y-5 fade-in">
            <div><h2 class="font-heading text-lg font-bold text-charcoal-950">${d.mcpTitle}</h2><p class="text-xs text-charcoal-500 mt-1">${d.mcpSub}</p></div>
            <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
              ${state.snapshot.extensions.map(p => `<div class="claude-card rounded-2xl p-5 flex items-center justify-between"><div class="font-bold text-sm text-charcoal-950">${text(p)}</div></div>`).join('')}
              <button id="d-extensions" class="btn-outline rounded-xl px-4 py-2.5">${state.lang==='zh'?'管理扩展':'Manage extensions'}</button>
            </div>
          </div>`;
      } else if (state.tab === 'billing') {
        main = `
          <div class="space-y-5 ${preview ? '' : 'fade-in'}">
            <div class="flex flex-wrap items-center justify-between gap-3">
              <div><h2 class="font-heading text-lg font-bold text-charcoal-950">${d.billingTitle}</h2><p class="text-xs text-charcoal-500 mt-1">${d.billingSub}</p></div>
              <div class="ml-auto flex flex-wrap items-center justify-end gap-2">
                ${preview ? '<span data-example-label class="text-xs text-charcoal-500">'+(state.lang==='zh'?'示例数据':'Example data')+'</span>' : ''}
                <button id="d-btn-topup" type="button" class="px-4 py-2.5 rounded-xl btn-primary text-xs font-semibold">${d.topupBtn}</button></div>
            </div>
            <div class="${preview ? 'grid grid-cols-2 gap-4' : 'window-wallet'}">
              <div class="claude-well rounded-2xl p-5"><div class="text-xs text-charcoal-500">${d.avail}</div><div class="text-2xl font-extrabold font-mono text-charcoal-950 mt-1 tabular-nums">${money(state.snapshot.available)}</div></div>
              ${preview ? `<div class="claude-well rounded-2xl p-5"><div class="text-xs text-charcoal-500">${d.savings}</div><div class="text-2xl font-extrabold font-mono text-charcoal-950 mt-1 tabular-nums">${money(state.snapshot.savings)}</div></div>` : ''}
            </div>
            ${preview?'':catalogView()}
            <div class="space-y-2.5">
              ${preview && state.snapshot.recent.length ? '<p class="text-xs text-charcoal-500">'+(state.lang==='zh'?'代码审查 · 人民币元':'Code review · CNY')+'</p>' : ''}
              ${preview && !state.snapshot.recent.length ? '<div class="claude-well rounded-xl p-5 text-sm">'+(state.lang==='zh'?'精选模型接入中':'Selected models coming soon')+'</div>' : state.snapshot.recent.map(requestRow).join('')}
            </div>
          </div>`;
      } else if (state.tab === 'devices') {
        main = `
          <div class="space-y-5 fade-in">
            <div><h2 class="font-heading text-lg font-bold text-charcoal-950">${d.devicesTitle}</h2><p class="text-xs text-charcoal-500 mt-1">${d.devicesSub}</p></div>
            ${state.snapshot.bindings.map(b => `<div class="claude-card rounded-2xl p-6 flex flex-col sm:flex-row sm:items-center justify-between gap-4"><div class="space-y-1"><div class="font-bold text-charcoal-950">${text(b.label || toolNames[b.tool])}</div><div class="font-mono text-xs text-charcoal-500">${text(toolNames[b.tool])} · ${text(b.status)}</div></div><button data-manage-device type="button" class="px-4 py-2.5 rounded-xl btn-outline text-xs font-semibold">${state.lang==='zh'?'管理':'Manage'}</button></div>`).join('')}
            <button id="d-manage-devices" type="button" class="px-4 py-2.5 rounded-xl btn-outline text-xs font-semibold">${d.navDevices}</button>
          </div>`;
      }

      const win = document.getElementById('desktop-window');
      const before = win.querySelector('main');
      const scrollTop = before?.dataset.view === state.tab ? before.scrollTop : 0;
      const hasBalance = /^\d+$/.test(state.snapshot.available ?? '');
      win.innerHTML = `
        <!-- Window toolbar -->
        <div class="window-toolbar px-5 py-3.5 bg-cream-100/95 border-b border-cream-200 flex flex-wrap items-center justify-between gap-3 select-none">
          <div class="flex items-center gap-3">
            ${preview ? `<div aria-hidden="true" class="preview-lights flex items-center gap-1.5">
              <span class="w-3 h-3 rounded-full bg-[#FF5F57]"></span>
              <span class="w-3 h-3 rounded-full bg-[#FEBC2E]"></span>
              <span class="w-3 h-3 rounded-full bg-[#28C840]"></span>
            </div>` : ''}
            <div class="window-brand flex items-center gap-2 pl-2 border-l border-cream-300">
              ${buildLogoSvg(22)}
              <span class="font-heading text-sm font-bold text-charcoal-950">OneBridge</span>
            </div>
          </div>

          <div class="window-modes inline-flex items-center p-0.5 rounded-xl bg-white border border-cream-300/80">
            <button id="d-mode-simple" type="button" class="no-scale px-3.5 py-1 rounded-lg text-xs font-semibold transition ${state.mode === 'simple' ? 'bg-charcoal-950 text-cream-50' : 'text-charcoal-500 hover:text-charcoal-950'}">${d.simple}</button>
            <button id="d-mode-pro" type="button" class="no-scale px-3.5 py-1 rounded-lg text-xs font-semibold transition ${state.mode === 'pro' ? 'bg-charcoal-950 text-cream-50' : 'text-charcoal-500 hover:text-charcoal-950'}">${d.pro}</button>
          </div>

          <div class="flex items-center gap-2">
            <div class="relative">
              <button id="d-lang" type="button" class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-xs font-medium text-charcoal-700 hover:bg-cream-200/70"><i data-lucide="globe" class="w-3.5 h-3.5"></i><span>${state.lang === 'zh' ? '简体中文' : 'English'}</span><i data-lucide="chevron-down" class="w-3 h-3 text-charcoal-400"></i></button>
              <div id="d-lang-menu" class="lang-menu hidden">
                ${languages.map(l => `<button data-set-lang="${l.code}" type="button" class="no-scale w-full text-left px-3 py-2 rounded-xl text-xs flex items-center justify-between ${state.lang===l.code?'bg-cream-100 font-semibold text-charcoal-950':'text-charcoal-600 hover:bg-cream-50'}"><span>${l.label}</span>${state.lang===l.code?'<span class="w-1.5 h-1.5 rounded-full bg-tealcta-600"></span>':''}</button>`).join('')}
              </div>
            </div>
            ${preview ? '' : hasBalance
              ? `<button id="d-topup-pill" class="window-balance" type="button">${d.avail} ${money(state.snapshot.available)}</button>`
              : `<button id="d-login" type="button" class="window-login"><i data-lucide="user-round"></i>${d.login}</button>`}
            ${!preview && platform === 'windows' ? `<div class="window-controls">
              ${['minimize','maximize','close'].map((name,i)=>`<button type="button" data-control="${name}" aria-label="${state.lang==='zh'?['最小化','最大化或还原','关闭'][i]:name}"><i data-lucide="${['minus','square','x'][i]}"></i></button>`).join('')}
            </div>` : ''}
          </div>
        </div>

        <!-- Body -->
        <div class="window-body flex-1 grid grid-cols-1 md:grid-cols-12 bg-white">
          <aside class="md:col-span-3 border-b md:border-b-0 md:border-r border-cream-200/80 p-4 flex flex-col justify-between gap-4 bg-cream-50/75">
            <nav class="space-y-1.5">
              ${nav.map(item => `
                <button data-tab="${item.id}" title="${item.label}" aria-label="${item.label}" aria-pressed="${state.tab === item.id}" type="button" class="no-scale w-full flex items-center gap-2.5 px-3.5 py-2.5 rounded-xl text-[13.5px] font-semibold transition ${state.tab === item.id ? 'bg-cream-200/75 text-charcoal-950' : 'text-charcoal-500 hover:bg-cream-100 hover:text-charcoal-950'}">
                  <i data-lucide="${item.icon}" class="w-4 h-4 ${state.tab === item.id ? 'text-tealcta-600' : ''}"></i><span>${item.label}</span>
                </button>
              `).join('')}
            </nav>
            ${preview ? `
              <div data-preview-summary class="hidden md:block mt-auto space-y-3 pt-4 border-t border-cream-200">
                <div class="claude-well rounded-2xl p-3 space-y-1">
                  <div class="flex flex-wrap justify-between gap-1 text-xs text-charcoal-500">
                    <span>${state.lang==='zh'?'可用余额':'Available balance'}</span>
                    <span class="text-[11px]">${state.lang==='zh'?'示例':'Example'}</span>
                  </div>
                  <div class="font-mono text-xl font-bold tabular-nums text-charcoal-950">${money(state.snapshot.available)}</div>
                  <div class="flex items-center gap-1.5 text-xs text-charcoal-700">
                    <span class="h-2 w-2 shrink-0 rounded-full bg-tealcta-500"></span>
                    ${state.lang==='zh'?'网关直连正常':'Gateway connected'}
                  </div>
                </div>
                <div class="flex items-center justify-center gap-2 text-xs text-charcoal-500">
                  <span class="font-semibold text-charcoal-950">${d.simple}</span>
                  <span class="text-charcoal-400">/</span><span>${d.pro}</span>
                </div>
              </div>` : ''}
            <div class="window-account space-y-2.5 pt-4 border-t border-cream-200">
              <div class="flex items-center gap-1.5 text-[11px] text-charcoal-500 px-1"><i data-lucide="shield-check" class="w-3.5 h-3.5 text-tealcta-600 shrink-0"></i><span>${d.vaultBadge}</span></div>
              <button id="d-open-web" aria-label="${d.openConsole}" title="${d.openConsole}" type="button" class="w-full py-2 px-3 rounded-xl btn-outline text-xs font-semibold flex items-center justify-center gap-1.5"><i data-lucide="external-link" class="w-3.5 h-3.5"></i>${d.openConsole}</button>
              <button id="d-open-auth" aria-label="${d.switchAccount}" title="${d.switchAccount}" type="button" class="w-full py-1.5 text-xs font-medium text-charcoal-500 hover:text-charcoal-950"><i data-lucide="user-round" class="mx-auto hidden max-md:block"></i>${d.switchAccount}</button>
            </div>
          </aside>
          <main data-view="${state.tab}" class="md:col-span-9 p-6 sm:p-8">${main}</main>
        </div>`;

      if (window.lucide) lucide.createIcons();
      if (!preview) {
        win.querySelector('main').scrollTop = scrollTop;
        const toolbar = win.querySelector('.window-toolbar');
        toolbar.onmousedown = e => {
          if (e.button === 0 && !e.target.closest('button')) action(e.detail === 2 ? 'maximize' : 'drag');
        };
        for (const button of toolbar.querySelectorAll('[data-control]')) button.onclick = () => action(button.dataset.control);
      }

      const on = (id, fn) => document.getElementById(id)?.addEventListener('click',fn);
      on('d-mode-simple',()=>prefer('mode','simple')); on('d-mode-pro',()=>prefer('mode','pro'));
      on('d-lang',e=>{e.stopPropagation();document.getElementById('d-lang-menu').classList.toggle('hidden');});
      win.querySelectorAll('[data-set-lang]').forEach(b=>b.onclick=()=>prefer('lang',b.dataset.setLang));
      win.querySelectorAll('[data-tab]').forEach(b=>b.onclick=()=>{
        if (state.tab === b.dataset.tab) return;
        state.tab=b.dataset.tab;
        render();
      });
      on('d-refresh-models',()=>action('refreshModels'));
      on('d-catalog-chat',()=>action('support'));
      on('d-enable-all',()=>action('connect',{models:Object.fromEntries(Object.keys(toolNames).map(t=>[t,selected(t)?.model_id]))}));
      const connect=win.querySelector('#d-enable-all');
      if(connect&&!preview)connect.disabled=!state.catalog?.items.length;
      for(const b of win.querySelectorAll('[data-tool-model]'))b.onclick=()=>{
        choices.set(b.dataset.toolModel,b.dataset.choice);
        for(const item of b.parentElement.querySelectorAll('button'))item.setAttribute('aria-pressed',String(item===b));
      };
      win.querySelectorAll('[data-manage-device]').forEach(b=>b.onclick=()=>action('devices'));
      for (const [id,name] of Object.entries({'d-login':'auth','d-open-auth':'auth','d-open-web':'web','d-topup-pill':'billing','d-btn-topup':'billing','d-pro-sw':'providers','d-extensions':'extensions','d-manage-devices':'devices'})) on(id,()=>action(name));
      for(const [id,tool] of Object.entries({'d-cfg-claude':'claude_code','d-cfg-codex':'codex_cli','d-cfg-wb':'workbuddy'})) on(id,()=>config(tool));
      document.documentElement.lang=state.lang==='zh'?'zh-CN':'en';
    }
    function config(tool) {
      const model=(preview?state.previewModel:selected(tool))?.model_id || (state.lang==='zh'?'待选模型':'Selected model');
      const origin=state.snapshot.origin || 'https://api.onebridge.site';
      const mask='••••••••';
      const examples={
        claude_code:JSON.stringify({env:{ANTHROPIC_BASE_URL:origin,ANTHROPIC_AUTH_TOKEN:mask,ANTHROPIC_MODEL:model}},null,2),
        codex_cli:`model_provider = "onebridge"\nmodel = ${JSON.stringify(model)}\n[model_providers.onebridge]\nbase_url = ${JSON.stringify(origin+'/v1')}\nwire_api = "responses"\nexperimental_bearer_token = "${mask}"`,
        workbuddy:JSON.stringify({models:[{id:model,name:'OneBridge · '+model,vendor:'OpenAI',url:origin+'/v1/chat/completions',apiKey:mask,supportsToolCall:true,supportsImages:false}]},null,2)
      };
      const file={claude_code:'~/.claude/settings.json',codex_cli:'~/.codex/config.toml',workbuddy:'~/.workbuddy/models.json'}[tool];
      const box=document.getElementById('modal-box');
      box.innerHTML=`<div class="px-6 py-5 border-b border-cream-200 flex items-center justify-between"><div class="font-heading text-base font-bold text-charcoal-950">${file}</div><button id="m-close" class="p-1.5 rounded-lg text-charcoal-400 hover:bg-cream-100" aria-label="Close"><i data-lucide="x" class="w-4 h-4"></i></button></div><div class="p-6"><pre class="dark-code p-4 rounded-2xl bg-charcoal-950 text-cream-50 font-mono text-xs overflow-x-auto leading-relaxed"></pre></div>`;
      box.querySelector('pre').textContent=examples[tool];document.getElementById('m-close').onclick=closeModal;document.getElementById('modal-overlay').classList.remove('hidden');window.lucide?.createIcons();
    }
    function closeModal(){document.getElementById('modal-overlay').classList.add('hidden');}
    document.getElementById('modal-overlay').onclick=e=>{if(e.target===e.currentTarget)closeModal();};
    function closeMenu(){document.getElementById('d-lang-menu')?.classList.add('hidden');}
    document.addEventListener('click',closeMenu);
    document.addEventListener('keydown',e=>{if(e.key==='Escape'){closeMenu();closeModal();}});
    window.addEventListener('message', e=>{
      if(preview || e.source!==window.parent || e.origin!==location.origin || e.data!=='onebridge-window' || !e.ports[0])return;
      port?.close();port=e.ports[0];
      port.onmessage=({data})=>{
        if(data.snapshot && !preview) state.snapshot=data.snapshot;
        if(Object.hasOwn(data,'catalog'))acceptCatalog(data.catalog);
        if(languages.some(l=>l.code===data.lang))state.lang=data.lang;
        if(['simple','pro'].includes(data.mode))state.mode=data.mode;
        if(data.notice)showToast(data.notice);
        render();
      };port.start();port.postMessage({name:'ready'});
    });
    if(!preview)try{
      const lang=localStorage.getItem('onebridge.window.lang'),mode=localStorage.getItem('onebridge.window.mode');
      if(languages.some(l=>l.code===lang))state.lang=lang;
      if(['simple','pro'].includes(mode))state.mode=mode;
    }catch{}
    render();
