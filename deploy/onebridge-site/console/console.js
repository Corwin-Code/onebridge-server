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
        'header.consoleTag': '网页控制台',
        'header.status': '网关状态',
        'header.topup': '扫码充值',
        'role.user': '用户端',
        'role.admin': '管理员端',
        u: {
          navOverview: '账户总览',
          navLedger: '透明账单',
          navKeys: '设备与密钥',
          navTariffs: '公开价目',
          navReferral: '邀请返佣',
          dlDesktop: '下载桌面客户端',
          backSite: '返回官网 onebridge.site',
          avail: '可用余额（人民币面值）',
          frozen: '严格预冻结 (ε = 0)',
          trialBadge: '新用户专享体验金',
          monthSpent: '本月实付消费',
          cacheSaved: '粘性缓存节省',
          cacheRate: 'Prompt Cache 命中率',
          chartTitle: '近 7 日消耗与缓存节省趋势',
          chartSub: '源自不可变账本实时汇总 · 单位：人民币（元）',
          quickTopup: '微信 / 支付宝扫码充值',
          quickKey: '新建 API 密钥',
          ledgerTitle: '10⁻⁸ 元级不可变消费账单',
          ledgerSub: '每笔请求公开输入、输出、缓存读取与锁定价目版本，支持逐笔核验',
          keysTitle: '设备与 API 密钥管理',
          keysSub: '单台设备独立绑定密钥，支持随时轮换或即时吊销，互不影响',
          tariffsTitle: '公开透明价目表',
          tariffsSub: '请求按发起时生效的 OneBridge 官方价目表结算。',
          refTitle: '邀请好友共同使用 OneBridge',
          refSub: '邀请链接及已关联的注册人数',
          copyCode: '复制邀请链接'
        },
        a: {
          navProfit: '营收与毛利',
          navPool: '模型账号池',
          navRouting: '线路与风控策略',
          navUsers: '用户与赠额',
          navSync: '客户端发布与价目',
          navTickets: '工单与诊断',
          revMonth: '本月总营收',
          costMonth: '模型服务成本',
          margin: '净毛利 / 毛利率',
          activeUsers: '近 7 日活跃开发者',
          chartTitle: '近 7 日平台营收 vs 模型服务成本',
          chartSub: '实扣账本与模型服务逐笔对账汇总 · 单位：人民币（元）',
          poolTitle: '服务通道与并发健康度',
          poolSub: '加州生产边缘节点实时路由状态，按当前发布的计价版本显示',
          routingTitle: '协议路由与低余额保护策略',
          routingSub: '控制 Messages / Responses 粘性会话与低余额并发封顶策略',
          usersTitle: '用户账本与风控管理',
          usersSub: '查看账户余额、严格冻结金额、体验金发放状态与限流控制',
          syncTitle: '桌面客户端版本与全局价目发布',
          syncSub: '管理 macOS / Windows 签名安装包下发与 tariff_version 版本切换',
          ticketsTitle: '用户工单与脱敏诊断回执',
          ticketsSub: '查看脱敏连通性诊断报告并快速处理账单或配置问题'
        }
      },
      en: {
        'header.consoleTag': 'Web Console',
        'header.status': 'Gateway status',
        'header.topup': 'Top Up',
        'role.user': 'User',
        'role.admin': 'Admin',
        u: {
          navOverview: 'Overview',
          navLedger: 'Token Ledger',
          navKeys: 'Devices & Keys',
          navTariffs: 'Public Tariffs',
          navReferral: 'Referrals',
          dlDesktop: 'Download Desktop App',
          backSite: 'Back to onebridge.site',
          avail: 'Available Balance (CNY)',
          frozen: 'Strict Pre-Freeze (ε = 0)',
          trialBadge: 'New User Trial Credit',
          monthSpent: 'Spend This Month',
          cacheSaved: 'Saved via Sticky Cache',
          cacheRate: 'Prompt Cache Hit Rate',
          chartTitle: '7-Day Spend & Cache Savings',
          chartSub: 'Immutable ledger aggregation · Currency: CNY',
          quickTopup: 'WeChat / Alipay QR Top-Up',
          quickKey: 'New API key',
          ledgerTitle: '10⁻⁸ CNY Immutable Usage Ledger',
          ledgerSub: 'Per-request input, output, cache-read tokens, and locked tariff version',
          keysTitle: 'Devices & API Keys',
          keysSub: 'Isolated per-device keys—rotate or revoke any machine independently',
          tariffsTitle: 'Transparent Public Tariffs',
          tariffsSub: 'Each request uses the OneBridge prices in effect when it starts.',
          refTitle: 'Invite Builders to OneBridge',
          refSub: 'Your invitation link and the number of referred accounts',
          copyCode: 'Copy Invite Link'
        },
        a: {
          navProfit: 'Revenue & Margin',
          navPool: 'Model service accounts',
          navRouting: 'Routing & Guardrails',
          navUsers: 'Users & Grants',
          navSync: 'Releases & Tariffs',
          navTickets: 'Support & Diagnostics',
          revMonth: 'Monthly Revenue',
          costMonth: 'Model service cost',
          margin: 'Net Margin / Rate',
          activeUsers: '7-Day Active Devs',
          chartTitle: '7-Day Platform Revenue vs. Model service cost',
          chartSub: 'Reconciled against immutable ledger · Currency: CNY',
          poolTitle: 'Model services & Concurrency Health',
          poolSub: 'Channel status for each published tariff version',
          routingTitle: 'Protocol Routing & Low-Balance Guardrails',
          routingSub: 'Manage sticky session_id routing and low-balance (≤ ¥5) concurrency caps',
          usersTitle: 'User Ledgers & Risk Controls',
          usersSub: 'Inspect balances, held_units freeze, trial grants, and rate limits',
          syncTitle: 'Desktop Releases & Global Tariff Publishing',
          syncSub: 'Manage signed macOS/Windows installers and active tariff_version rollouts',
          ticketsTitle: 'Support Tickets & Redacted Diagnostics',
          ticketsSub: 'Inspect sanitized connectivity receipts and resolve billing inquiries'
        }
      }
    };

    const languages=[{code:'zh',label:'简体中文'},{code:'en',label:'English'}];
    const state = {role:'user', lang:'zh', userTab:'overview',adminTab:'chats',balance:'—',held:'—',keys:[],ledger:[],tariffs:[],pools:[],adminUsers:[],tickets:[],daily:[],guardrails:{stickySession:true,lowBalCap:true,strictFreeze:true},methods:[],products:[],method:'',product:''};
    const esc=v=>String(v??'—').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
    const units=v=>{if(!/^-?\d+$/.test(v??''))return '—';const n=BigInt(v),a=n<0n?-n:n;return (n<0n?'−¥':'¥')+a/100000000n+'.'+(a%100000000n).toString().padStart(8,'0').replace(/0+$/,'').padEnd(2,'0');};
    const tools={claude_code:'Claude Code',codex_cli:'Codex (CLI / Desktop)',workbuddy:'WorkBuddy',universal:'API'};
    const label=(zh,en)=>state.lang==='zh'?zh:en;
    let port;
    function act(name, fields={}){port?.postMessage({name,fields});}
    function ingest(x) {
      if(['account','ledger','keys','tariffs','referral'].includes(x.tab) && x.tab!==state.routeTab)state.userTab=x.tab;
      state.routeTab=x.tab;
      state.denominations=x.denominations||[];state.person=x.person||{};state.orders=x.orders||[];state.commission=x.commission||{};
      state.isAdmin=x.isAdmin===true;state.role=x.role==='admin' && state.isAdmin?'admin':'user';
      state.balance=units(x.summary?.available_units);state.held=units(x.summary?.held_units);
      const activity=x.activity||{},ops=x.ops||{};
      state.hitRate=activity.cache_hit_percent==null?"—":esc(activity.cache_hit_percent)+"%";state.month=units(activity.spent_units);state.saved=units(activity.savings_units);state.daily=(state.role==='admin'?ops.daily:activity.daily)||[];
      state.active=ops.active_users??'—';state.revenue=units(ops.revenue_units);state.grant=units(ops.default_grant_units);
      state.count=x.referral?.aff_count??'—';state.ref=x.referral?.aff_code?'https://api.onebridge.site/register?aff='+encodeURIComponent(x.referral.aff_code):'';
      state.ledger=(x.summary?.recent_usage||[]).map(r=>({id:esc(r.request_id),tool:esc(tools[r.tool]),model:esc(r.model),inTok:esc(r.input_tokens),outTok:esc(r.output_tokens),cacheRead:esc(r.cache_read_tokens),cost:units(r.charged_units),tariff:esc(r.tariff_version),time:esc(new Date(r.occurred_at).toLocaleString())}));
      state.keys=(x.devices?.items||[]).map(k=>({id:esc(k.binding_id),name:esc(k.label||tools[k.tool]),status:esc(k.status),tool:esc(tools[k.tool])}));
      state.tariffs=(x.catalog?.items||[]).map(r=>({model:esc(r.model_id),proto:esc(r.protocol),input:'¥'+esc(r.input_price_cny),output:'¥'+esc(r.output_price_cny),cacheRead:'¥'+esc(r.cache_read_price_cny),ver:esc(x.catalog.pricing_version)}));
      state.managementView=state.isAdmin?x.managementView:'';
      state.products=x.profile?.topup_products||[];state.claimable=x.profile?.capabilities?.includes('trial')===true;
      state.pools=(ops.channels||[]).map(p=>({id:esc(p.tariff_version),name:esc(p.model),proto:'/v1/'+esc(p.protocol),enabled:p.enabled}));
      state.adminUsers=(ops.wallets||[]).map(w=>({email:esc(w.email),avail:units(w.available),frozen:units(w.held),trial:units(w.trial),status:w.low_balance?'low_cap':'normal'}));
      state.tickets=(x.tickets||[]).map(t=>({id:esc(t.refund_request_id),subjectZh:'退款申请',subjectEn:'Refund request',status:t.state==='requested'?'open':esc(t.state),user:esc(t.order_id),time:esc(t.state)}));
      render();
    }
    let activeChart = null;

    function showToast(msg) {
      const container = document.getElementById('toast-container');
      const el = document.createElement('div');
      el.className = 'pointer-events-auto fade-in flex items-center gap-2.5 px-4 py-3 rounded-xl bg-charcoal-950 text-cream-50 text-xs font-medium shadow-xl border border-white/10';
      el.innerHTML = `<span class="w-1.5 h-1.5 rounded-full bg-clay-500 shrink-0"></span><span>${esc(msg)}</span>`;
      container.appendChild(el);
      setTimeout(() => { el.style.opacity = '0'; el.style.transition = 'opacity .25s ease'; setTimeout(() => el.remove(), 260); }, 2600);
    }

    function updateHeader() {
      const dict = I18N[state.lang];
      document.getElementById('console-email').textContent=state.person?.email||'';
      const nickname=state.person?.username?.trim()||state.person?.email?.split('@')[0]||'';
      document.getElementById('console-name').textContent=nickname;
      const avatar=document.getElementById('console-initial');
      const initial=Array.from(nickname)[0]?.toUpperCase()||'•';
      avatar.textContent=initial;
      if(state.person?.avatar) {
        const image=new Image();image.alt='';image.className='w-full h-full object-cover rounded-full';
        image.onerror=()=>{if(avatar.contains(image))avatar.textContent=initial;};
        avatar.replaceChildren(image);image.src=state.person.avatar;
      }
      document.getElementById('console-role').textContent=state.isAdmin?label('系统管理员','Administrator'):label('个人账号','Personal account');
      document.querySelectorAll('[data-i18n]').forEach(el => {
        const k = el.getAttribute('data-i18n');
        if (dict[k]) el.textContent = dict[k];
      });
      document.getElementById('lang-label').textContent = state.lang === 'zh' ? '简体中文' : 'English';
      document.querySelectorAll('[data-web-lang]').forEach(btn => {
        const code = btn.getAttribute('data-web-lang');
        const label=languages.find(l=>l.code===code).label;
        const isAct = state.lang === code;
        btn.className = 'no-scale w-full text-left px-3 py-2 rounded-xl text-xs flex items-center justify-between ' + (isAct ? 'bg-cream-100 font-semibold text-charcoal-950' : 'text-charcoal-600 hover:bg-cream-50');
        btn.innerHTML = `<span>${label}</span>${isAct ? '<span class="w-1.5 h-1.5 rounded-full bg-tealcta-600"></span>' : ''}`;
      });
      const uBtn = document.getElementById('role-user');
      const aBtn = document.getElementById('role-admin');
      document.getElementById('role-switch').hidden=state.isAdmin!==true;
      uBtn.setAttribute('aria-selected',String(state.role==='user'));
      aBtn.setAttribute('aria-selected',String(state.role==='admin'));
      if (state.role === 'user') {
        uBtn.className = 'no-scale px-3.5 py-1.5 rounded-lg text-xs font-semibold bg-charcoal-950 text-cream-50 shadow-sm flex items-center gap-1.5 transition';
        aBtn.className = 'no-scale px-3.5 py-1.5 rounded-lg text-xs font-medium text-charcoal-500 hover:text-charcoal-950 flex items-center gap-1.5 transition';
      } else {
        aBtn.className = 'no-scale px-3.5 py-1.5 rounded-lg text-xs font-semibold bg-clay-600 text-white shadow-sm flex items-center gap-1.5 transition';
        uBtn.className = 'no-scale px-3.5 py-1.5 rounded-lg text-xs font-medium text-charcoal-500 hover:text-charcoal-950 flex items-center gap-1.5 transition';
      }
    }

    function render() {
      document.documentElement.lang=state.lang==='zh'?'zh-CN':'en'; updateHeader(); document.getElementById('role-admin').hidden=!state.isAdmin;
      document.dispatchEvent(new CustomEvent('onebridge-console-mode',{detail:state.role}));
      if (activeChart) { activeChart.destroy(); activeChart = null; }
      const root = document.getElementById('console-root');
      if (state.role === 'user') renderUserPortal(root);
      else renderAdminPortal(root);
      operatorUI.mount(document.getElementById('managed-content'),state,act);
      if (window.lucide) lucide.createIcons();
    }

    function renderUserPortal(root) {
      const u = I18N[state.lang].u;
      const nav = [
        { id: 'overview', label: u.navOverview, icon: 'layout-dashboard' },
        { id: 'ledger', label: u.navLedger, icon: 'receipt' },
        { id: 'keys', label: u.navKeys, icon: 'key-round' },
        { id: 'tariffs', label: u.navTariffs, icon: 'tag' },
        { id: 'referral', label: u.navReferral, icon: 'gift' },
        { id: 'account', label: label('账号与安全','Account & security'), icon: 'user-round' }
      ];

      let content = '';
      if (state.userTab === 'overview') {
        content = `
          <div class="space-y-6 fade-in">
            ${state.person?.alerts?.below_threshold?'<p role="status" class="px-4 py-3 rounded-xl bg-clay-50 text-clay-700">'+label('可用余额已低于提醒阈值。','Your available balance is below your alert threshold.')+'</p>':''}
            <div class="grid grid-cols-1 lg:grid-cols-12 gap-5">
              <article class="lg:col-span-6 claude-dark-card rounded-3xl p-7 text-cream-50 flex flex-col justify-between gap-6">
                <div class="space-y-2">
                  <div class="flex items-center justify-between"><span class="text-xs text-stone-400">${u.avail}</span><span class="px-2.5 py-0.5 rounded-full bg-clay-500/20 text-clay-200 text-[11px]">${u.trialBadge}</span></div>
                  <div class="text-4xl font-extrabold font-mono text-white tabular-nums">${state.balance}</div>
                  <div class="text-xs text-stone-400 font-mono">${label('冻结中','On hold')} · ${state.held}</div>
                </div>
                <div class="flex flex-wrap gap-2.5">
                  <button id="u-btn-topup" type="button" class="px-4 py-2.5 rounded-xl btn-primary text-xs font-semibold">${u.quickTopup}</button>${state.claimable?`<button id="u-trial" class="px-4 py-2.5 rounded-xl btn-outline text-xs font-semibold">${label('领取体验金','Claim trial credit')}</button>`:''}
                </div>
              </article>
              <div class="lg:col-span-6 grid grid-cols-2 gap-4">
                <article class="claude-card rounded-3xl p-6 flex flex-col justify-between"><span class="text-xs text-charcoal-500">${u.monthSpent}</span><div class="text-2xl font-extrabold font-mono text-charcoal-950 mt-4">${state.month}</div><span class="text-xs text-charcoal-400 mt-2">Claude Code · Codex · WorkBuddy</span></article>
                <article class="claude-card rounded-3xl p-6 flex flex-col justify-between"><span class="text-xs text-charcoal-500">${label('可转入余额的返佣','Available commission')}</span><div class="text-2xl font-extrabold font-mono text-clay-600 mt-4">${units(state.commission?.available_units)}</div><button id="u-quick-ref" type="button" class="text-left text-xs font-semibold text-tealcta-600 mt-2">${label('转入可用余额 →','Transfer to balance →')}</button></article>
              </div>
            </div>
          </div>`;
      } else if (state.userTab === 'ledger') {
        content = invoiceOrders() + `
          <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-6 fade-in">
            <div><button type="button" id="u-orders" class="float-right ml-2 px-4 py-2 rounded-xl btn-outline text-xs font-semibold">${state.lang==="zh"?"订单与退款":"Orders & refunds"}</button><button type="button" id="u-export" class="float-right px-4 py-2 rounded-xl btn-outline text-xs font-semibold">CSV</button><h2 class="font-heading text-xl font-bold text-charcoal-950">${u.ledgerTitle}</h2><p class="text-sm text-charcoal-500 mt-1">${u.ledgerSub}</p></div>
            <div class="overflow-x-auto">
              <table class="w-full text-left border-collapse">
                <thead><tr class="border-b border-cream-200 text-xs font-semibold text-charcoal-500"><th class="py-3 pr-4">Time / ID</th><th class="py-3 pr-4">Tool / Model</th><th class="py-3 pr-4">In / Cache Read / Out</th><th class="py-3 pr-4 text-right">Cost</th><th class="py-3 text-right">Tariff</th></tr></thead>
                <tbody class="divide-y divide-cream-100 text-sm">
                  ${state.ledger.map(r => `
                    <tr class="hover:bg-cream-50/80"><td class="py-4 pr-4"><div class="font-mono text-xs font-semibold text-charcoal-950">${r.time}</div><div class="font-mono text-[11px] text-charcoal-400">${r.id}</div></td><td class="py-4 pr-4"><div class="font-semibold text-charcoal-950">${r.tool}</div><div class="font-mono text-xs text-charcoal-500">${r.model}</div></td><td class="py-4 pr-4 font-mono text-xs text-charcoal-700 tabular-nums">${r.inTok} / <span class="text-clay-600 font-semibold">${r.cacheRead}</span> / ${r.outTok}</td><td class="py-4 pr-4 text-right font-mono font-bold text-charcoal-950 tabular-nums">${r.cost}</td><td class="py-4 text-right"><span class="px-2 py-0.5 rounded-md claude-well font-mono text-[11px] text-charcoal-700">${r.tariff}</span></td></tr>
                  `).join('')}
                </tbody>
              </table>
            </div>
          </article>`;
        content += `            <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-5">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div><h2 class="font-heading text-lg font-bold text-charcoal-950">${u.chartTitle}</h2><p class="text-xs text-charcoal-500 mt-0.5">${u.chartSub}</p></div>
                <span class="skill-tag px-3 py-1 rounded-full claude-well text-xs font-mono text-charcoal-700">${state.role==="admin"?(state.pools[0]?.id||"—"):(state.tariffs[0]?.ver||"—")}</span>
              </div>
              <div class="relative h-64"><canvas id="console-chart"></canvas></div>
            </article>`;
      } else if (state.userTab === 'keys') {
        content = `
          <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-6 fade-in">
            <div class="flex flex-wrap items-center justify-between gap-4">
              <div><h2 class="font-heading text-xl font-bold text-charcoal-950">${u.keysTitle}</h2><p class="text-sm text-charcoal-500 mt-1">${u.keysSub}</p></div>
              <button id="u-btn-newkey-2" type="button" class="px-4 py-2.5 rounded-xl btn-primary text-xs font-semibold flex items-center gap-1.5"><i data-lucide="plus" class="w-3.5 h-3.5"></i>${u.quickKey}</button>
            </div>
            <div class="space-y-3.5">
              ${state.keys.map(k => `
                <div class="p-5 rounded-2xl border border-cream-200 bg-cream-50/50 flex flex-col sm:flex-row sm:items-center justify-between gap-4">
                  <div class="space-y-1">
                    <div class="flex items-center gap-2.5"><span class="font-bold text-charcoal-950">${k.name}</span><span class="px-2 py-0.5 rounded-full text-[11px] font-medium ${k.status === 'active' ? 'bg-teal-50 text-tealcta-700 border border-teal-200/70' : 'bg-cream-200 text-charcoal-500'}">${k.status}</span></div>
                    <div class="text-xs text-charcoal-500 font-mono">${k.tool}</div>
                  </div>
                  <div class="flex items-center gap-2 shrink-0">
                    <button data-rot-k="${k.id}" type="button" class="px-3.5 py-2 rounded-xl btn-outline text-xs font-semibold">${state.lang === 'zh' ? '轮换' : 'Rotate'}</button>
                    <button data-rev-k="${k.id}" type="button" class="px-3.5 py-2 rounded-xl border border-clay-200 bg-clay-50 text-clay-700 text-xs font-semibold">${state.lang === 'zh' ? '吊销' : 'Revoke'}</button>
                  </div>
                </div>
              `).join('')}
            </div>
          </article>`;
      } else if (state.userTab === 'tariffs') {
        content = `
          <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-6 fade-in">
            <div><h2 class="font-heading text-xl font-bold text-charcoal-950">${u.tariffsTitle}</h2><a class="text-tealcta-700 underline" href="https://onebridge.site/pricing" target="_blank" rel="noopener">${label('查看模型参考价和长上下文档位','View reference prices and long-context rates')}</a><p class="text-sm text-charcoal-500 mt-1">${label('本账号适用的人民币单价','CNY prices for this account')}</p></div>
            <div class="overflow-x-auto">
              <table class="w-full text-left border-collapse">
                <thead><tr class="border-b border-cream-200 text-xs font-semibold text-charcoal-500"><th class="py-3 pr-4">Model</th><th class="py-3 pr-4 text-right">Input (/1M)</th><th class="py-3 pr-4 text-right">Cache Read</th><th class="py-3 pr-4 text-right">Output (/1M)</th><th class="py-3 text-right">Version</th></tr></thead>
                <tbody class="divide-y divide-cream-100 text-sm">
                  ${state.tariffs.map(t => `
                    <tr class="hover:bg-cream-50/80"><td class="py-4 pr-4"><div class="font-bold font-mono text-charcoal-950">${t.model}</div><div class="font-mono text-xs text-charcoal-400">${t.proto}</div></td><td class="py-4 pr-4 text-right font-mono font-semibold text-charcoal-950">${t.input}</td><td class="py-4 pr-4 text-right font-mono font-bold text-clay-600">${t.cacheRead}</td><td class="py-4 pr-4 text-right font-mono text-charcoal-700">${t.output}</td><td class="py-4 text-right"><span class="px-2.5 py-0.5 rounded-md claude-well font-mono text-xs text-charcoal-700">${t.ver}</span></td></tr>
                  `).join('')}
                </tbody>
              </table>
            </div>
          </article>`;
      } else if (state.userTab === 'referral') {
        content = `
          <article class="claude-card rounded-3xl p-7 sm:p-9 space-y-6 fade-in">
            <div><h2 class="font-heading text-xl font-bold text-charcoal-950">${u.refTitle}</h2><p class="text-sm text-charcoal-500 mt-1">${u.refSub}</p></div>
            <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div class="claude-well rounded-2xl p-5"><div class="text-xs text-charcoal-500">${state.lang === 'zh' ? '已邀请开发者' : 'Invited Builders'}</div><div class="text-2xl font-extrabold font-mono text-charcoal-950 mt-1 tabular-nums">${esc(state.count)}</div></div>
              <div class="claude-well rounded-2xl p-5"><div class="text-xs text-charcoal-500">${label('可转入的返佣','Available commission')}</div><div class="text-2xl font-extrabold font-mono text-clay-600 mt-1 tabular-nums">${units(state.commission?.available_units)}</div>
                ${state.commission?.currency_review_required?label('历史返佣币种待核对','Historical commission currency is under review'):''}
                <button id="u-transfer" type="button" class="mt-3 px-4 py-2 rounded-xl btn-outline text-xs font-semibold" ${/^[1-9]\d*$/.test(state.commission?.available_units)?'':'disabled'}>${label('转入我的可用余额','Transfer to my OneBridge balance')}</button></div>
            </div>
            <div class="flex flex-col sm:flex-row items-stretch sm:items-center gap-3">
              <div class="flex-1 px-4 py-3 rounded-xl claude-well font-mono text-xs text-charcoal-700">${esc(state.ref || "—")}</div>
              <button id="u-copy-ref" type="button" class="px-5 py-3 rounded-xl btn-primary text-xs font-semibold">${u.copyCode}</button>
            </div>
          </article>`;
      } else if (state.userTab === 'account') {
        const person=state.person||{};
        const info=[
          [label('邮箱','Email'),person.email], [label('昵称','Display name'),person.username],
          [label('账号状态','Account status'),person.status==='active'?label('正常','Active'):person.status],
          [label('账号权限','Role'),state.isAdmin?label('管理员','Administrator'):label('用户','User')],
          [label('注册日期','Joined'),person.created && new Date(person.created).toLocaleDateString(state.lang)],
          [label('网页会话','Web session'),label('30 天滑动续期；连续 30 天未使用后需重新登录。','Each active visit renews the session. Sign in again after 30 days of inactivity.')]
        ];
        content=`<article class="claude-card rounded-3xl p-7 space-y-6"><h2 class="font-heading text-xl font-bold">${label('账号与安全','Account & security')}</h2>
          <dl class="grid grid-cols-1 sm:grid-cols-2 gap-4">${info.map(([k,v])=>`<div class="claude-well rounded-2xl p-5"><dt class="text-xs text-charcoal-500">${k}</dt><dd class="font-semibold">${esc(v||'—')}</dd></div>`).join('')}</dl>
          <details id="u-profile"><summary class="inline-flex cursor-pointer px-4 py-2 rounded-xl btn-primary">${label('编辑资料与安全设置','Edit profile and security')}</summary>
            <form id="profile-form" class="mt-4 grid gap-4 max-w-md">
              <label class="text-sm font-semibold">${label('昵称','Display name')}<input name="nickname" required maxlength="60" value="${esc(person.username||person.email?.split('@')[0]||'')}" class="mt-1 block w-full rounded-xl border border-cream-300 p-2"></label>
              <label class="text-sm font-semibold">${label('更新头像','Update avatar')}<input name="avatar" type="file" accept="image/jpeg,image/png,image/webp" class="mt-1 block w-full text-xs"></label>
              <button class="justify-self-start px-4 py-2 rounded-xl btn-primary" type="submit">${label('保存资料','Save profile')}</button>
            </form>
          </details>
          <div class="border-t border-cream-200 pt-4 space-y-2"><h3 class="font-semibold">${label('第三方登录','Linked sign-in methods')}</h3>
            ${['google','github'].map(provider=>{
              const bound=person.bindings?.[provider]?.bound,canRemove=person.bindings?.[provider]?.can_unbind;
              return `<div class="flex items-center gap-3 text-sm"><strong>${provider==='google'?'Google':'GitHub'}</strong><span>${bound?label('已绑定','Linked'):label('未绑定','Not linked')}</span><button type="button" data-provider="${provider}" data-linked="${!!bound}" ${bound&&!canRemove?'disabled':''} class="text-tealcta-700 underline disabled:opacity-50">${bound?label('解除绑定','Unlink'):label('绑定账号','Link account')}</button></div>`;
            }).join('')}
          </div>
          <form id="balance-alert-form" class="claude-well rounded-2xl p-5 space-y-3">
            <label class="flex items-center gap-2 font-semibold"><input type="checkbox" name="enabled" role="switch" ${person.alerts?.enabled?'checked':''}>${label('低余额提醒','Low-balance alert')}</label>
            <label class="flex flex-wrap items-center gap-2 text-sm">${label('预警阈值（元）','Alert threshold (CNY)')}<input name="threshold" type="number" min="0.01" max="999999999.99" step="0.01" required value="${((person.alerts?.threshold_fen??5000)/100).toFixed(2)}" class="rounded-xl border border-cream-300 p-2 w-36"></label>
            <button class="px-4 py-2 rounded-xl btn-outline text-sm" type="submit">${label('保存提醒设置','Save alert settings')}</button>
          </form>
          <button type="button" id="u-logout" class="px-4 py-2 rounded-xl btn-outline">${label('退出登录','Sign out')}</button></article>`;
      }

      root.innerHTML = `
        <div class="grid grid-cols-1 lg:grid-cols-12 gap-6 items-start">
          <aside class="lg:col-span-3 claude-card rounded-3xl p-4 space-y-5">
            <nav class="space-y-1.5">
              ${nav.map(item => `
                <button data-u-tab="${item.id}" type="button" class="no-scale w-full flex items-center gap-3 px-4 py-3 rounded-2xl text-sm font-semibold transition ${state.userTab === item.id ? 'bg-cream-100 text-charcoal-950' : 'text-charcoal-500 hover:bg-cream-50 hover:text-charcoal-950'}">
                  <i data-lucide="${item.icon}" class="w-4 h-4 ${state.userTab === item.id ? 'text-tealcta-600' : ''}"></i><span>${item.label}</span>
                </button>
              `).join('')}
            </nav>
            <div class="pt-4 border-t border-cream-200 space-y-2 px-1">
              <button id="u-dl-desk" type="button" class="w-full py-2.5 px-3.5 rounded-xl btn-outline text-xs font-semibold flex items-center justify-center gap-1.5"><i data-lucide="download" class="w-3.5 h-3.5 text-tealcta-600"></i>${u.dlDesktop}</button>
              <button id="u-open-chat" type="button" class="w-full py-2 text-xs font-semibold text-tealcta-700"><i data-lucide="message-square" class="inline w-4 h-4"></i> ${label('在线咨询','Contact support')}</button>
              <button id="u-back-site" type="button" class="w-full py-2 text-xs font-medium text-charcoal-400 hover:text-charcoal-950 text-center">${u.backSite}</button>
            </div>
          </aside>
          <section class="lg:col-span-9">${content}</section>
        </div>`;

      root.querySelectorAll('[data-u-tab]').forEach(b => b.addEventListener('click', () => { state.userTab = b.getAttribute('data-u-tab'); render(); }));
      document.getElementById('u-quick-ref')?.addEventListener('click',()=>{state.userTab='referral';render();});
      for(const [id,fn] of Object.entries({'u-btn-topup':()=>openModal('topup'),'u-trial':()=>act('trial'),'u-btn-newkey':()=>act('createAPIKey'),'u-btn-newkey-2':()=>act('createAPIKey'),'u-dl-desk':()=>act('download'),'u-back-site':()=>act('site'),'u-copy-ref':()=>state.ref && navigator.clipboard.writeText(state.ref).catch(()=>showToast(state.ref))}))document.getElementById(id)?.addEventListener('click',fn);
      root.querySelectorAll('[data-rot-k]').forEach(b=>b.onclick=()=>act('deviceHelp'));
      root.querySelectorAll('[data-rev-k]').forEach(b=>b.onclick=()=>{if(confirm(state.lang==='zh'?'吊销此设备的密钥？':'Revoke this device key?'))act('revoke',{id:b.dataset.revK});});
      const form=root.querySelector('#profile-form');
      form?.addEventListener('submit',async event=>{
        event.preventDefault();const nickname=form.elements.nickname.value.trim(),file=form.elements.avatar.files[0];
        if(!nickname)return;
        try{
          const fields={nickname};
          if(file){
            if(file.size>8*1024*1024 || !['image/jpeg','image/png','image/webp'].includes(file.type))throw Error();
            const bitmap=await createImageBitmap(file),canvas=document.createElement('canvas');
            const scale=Math.min(1,192/Math.max(bitmap.width,bitmap.height));
            canvas.width=Math.max(1,Math.round(bitmap.width*scale));canvas.height=Math.max(1,Math.round(bitmap.height*scale));
            const ctx=canvas.getContext('2d');ctx.fillStyle='#FFFFFF';ctx.fillRect(0,0,canvas.width,canvas.height);
            ctx.drawImage(bitmap,0,0,canvas.width,canvas.height);bitmap.close();fields.avatar=canvas.toDataURL('image/jpeg',.85);
          }
          act('saveProfile',fields);
        }catch{showToast(label('请选择小于 8 MB 的 PNG、JPEG 或 WebP 图片。','Choose a PNG, JPEG or WebP image under 8 MB.'));}
      });
      root.querySelector('#balance-alert-form')?.addEventListener('submit',event=>{
        event.preventDefault();const fields=event.target.elements;
        act('saveAlert',{enabled:fields.enabled.checked,threshold_fen:Math.round(Number(fields.threshold.value)*100)});
      });
      root.querySelectorAll('[data-provider]').forEach(b=>b.onclick=()=>{
        if(b.dataset.linked==='true'&&!confirm(label('解除后需重新登录。继续？','Unlink and sign in again?')))return;
        act(b.dataset.linked==='true'?'unlinkProvider':'linkProvider',{provider:b.dataset.provider});
      });
      document.getElementById('u-orders')?.addEventListener('click',()=>act('orders'));
      for(const [id,action] of [['u-logout','logout'],['u-transfer','referralTransfer']]){
        const button=document.getElementById(id);
        if(button)button.onclick=()=>{act(action);};
      }
      root.querySelectorAll('[data-invoice]').forEach(b=>b.onclick=()=>act(b.dataset.invoice==='apply'?'invoice':'invoiceFile',{id:b.dataset.order,download:b.dataset.invoice==='download'}));
      document.getElementById('u-export')?.addEventListener('click',()=>act('export'));
      if (state.userTab === 'ledger') mountChart('user');
    }

    function invoiceOrders(){
      const rows=(state.orders||[]).map(o=>{
        const action=(kind,caption)=>`<button class="px-3 py-2 rounded-xl btn-outline text-xs" data-invoice="${kind}" data-order="${esc(o.order_id)}">${caption}</button>`;
        let invoice='';
        if(o.invoice_state==='issued')invoice=action('view',label('查看发票','View invoice'))+' '+action('download',label('下载','Download'));
        else if(o.invoice_state==='requested')invoice=label('已登记，等待开票服务接入','Requested · awaiting issuer integration');
        else if(o.invoice_state==='review')invoice=label('退款变动，待复核','Refund under review');
        else if(o.invoice_eligible)invoice=action('apply',label('申请电子发票','Request e-invoice'));
        return `<tr class="border-b border-cream-200"><td class="py-3 pr-4">${esc(o.order_id)}</td><td>${units((BigInt(o.amount_fen)*1000000n).toString())}</td><td>${esc(o.state)}</td><td>${invoice||'—'}</td></tr>`;
      }).join('');
      return `<article class="claude-card rounded-3xl p-6 mb-6 space-y-4"><h2 class="font-heading text-xl font-bold">${label('充值订单与发票','Top-ups and invoices')}</h2>
        <p class="text-sm text-charcoal-500">${label('单笔实付满 ¥500 可申请电子发票。','Request an e-invoice for a single net payment of ¥500 or more.')}</p>
        ${rows?`<div class="overflow-x-auto"><table class="w-full text-left text-sm"><thead><tr><th>${label('订单','Order')}</th><th>${label('金额','Amount')}</th><th>${label('状态','State')}</th><th>${label('电子发票','Invoice')}</th></tr></thead><tbody>${rows}</tbody></table></div>`:`<p class="text-sm text-charcoal-500">${label('暂无充值订单','No top-up orders yet')}</p>`}</article>`;
    }

    function renderAdminPortal(root) {
      const a = I18N[state.lang].a;
      const nav = [
        { id: 'chats', label: label('客户咨询会话','Customer conversations'), icon:'message-square' },
        { id: 'pricing_mgr', label: label('价目表管理与发布','Pricing & publication'), icon:'tag' },
        { id: 'profit', label: a.navProfit, icon: 'trending-up' },
        { id: 'pool', label: a.navPool, icon: 'server' },
        { id: 'routing', label: a.navRouting, icon: 'git-branch' },
        { id: 'users', label: a.navUsers, icon: 'users' },
        { id: 'sync', label: a.navSync, icon: 'package' },
        { id: 'tickets', label: a.navTickets, icon: 'life-buoy' }
      ];

      let content = '';
      if (['chats','pricing_mgr'].includes(state.adminTab)) {content='<div id="managed-content"></div>';} else if (state.adminTab === 'profit') {
        content = `
          <div class="space-y-6 fade-in">
            <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
              <article class="claude-dark-card lift-card rounded-3xl p-6 text-cream-50">
                <div class="text-xs text-stone-400">${a.revMonth}</div>
                <div class="text-2xl font-extrabold font-mono text-white mt-3 tabular-nums whitespace-nowrap">${state.revenue}</div>
                <div class="text-xs text-clay-200 mt-2"></div>
              </article>
              <article class="claude-card lift-card rounded-3xl p-6">
                <div class="text-xs text-charcoal-500">${a.costMonth}</div>
                <div class="text-2xl font-extrabold font-mono text-charcoal-950 mt-3 tabular-nums whitespace-nowrap">—</div>
                <div class="text-xs text-charcoal-400 mt-2"></div>
              </article>
              <article class="claude-card lift-card rounded-3xl p-6">
                <div class="text-xs text-charcoal-500">${a.margin}</div>
                <div class="text-2xl font-extrabold font-mono text-tealcta-600 mt-3 tabular-nums whitespace-nowrap">—</div>
                <div class="text-xs text-tealcta-700 font-semibold mt-2"></div>
              </article>
              <article class="claude-card lift-card rounded-3xl p-6">
                <div class="text-xs text-charcoal-500">${a.activeUsers}</div>
                <div class="text-2xl font-extrabold font-mono text-charcoal-950 mt-3 tabular-nums whitespace-nowrap">${state.active}</div>
                <div class="text-xs text-charcoal-400 mt-2"></div>
              </article>
            </div>
            <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-5">
              <div><h2 class="font-heading text-lg font-bold text-charcoal-950">${a.chartTitle}</h2><p class="text-xs text-charcoal-500 mt-0.5">${a.chartSub}</p></div>
              <div class="relative h-64"><canvas id="console-chart"></canvas></div>
            </article>
          </div>`;
      } else if (state.adminTab === 'pool') {
        content = `
          <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-6 fade-in">
            <div><button type="button" id="a-channels" class="float-right px-4 py-2 rounded-xl btn-outline text-xs font-semibold">${state.lang==="zh"?"管理账号":"Manage accounts"}</button><h2 class="font-heading text-xl font-bold text-charcoal-950">${a.poolTitle}</h2><p class="text-sm text-charcoal-500 mt-1">${a.poolSub}</p></div>
            <div class="space-y-3.5">
              ${state.pools.map(p => `
                <div class="p-5 rounded-2xl border border-cream-200 bg-cream-50/50 flex flex-col sm:flex-row sm:items-center justify-between gap-4">
                  <div class="space-y-1">
                    <div class="flex items-center gap-2.5"><span class="font-bold text-charcoal-950">${p.name}</span><span class="font-mono text-xs px-2 py-0.5 rounded-md claude-well text-charcoal-700">${p.proto}</span></div>
                    <div class="font-mono text-xs text-charcoal-500">${p.id}</div>
                  </div>
                  <button disabled data-toggle-pool="${p.id}" type="button" class="px-4 py-2 rounded-xl text-xs font-semibold ${p.enabled ? 'btn-primary' : 'btn-outline'}">${p.enabled ? (state.lang === 'zh' ? '运行中' : 'Active') : (state.lang === 'zh' ? '已暂停' : 'Paused')}</button>
                </div>
              `).join('')}
            </div>
          </article>`;
      } else if (state.adminTab === 'routing') {
        content = `
          <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-6 fade-in">
            <div><h2 class="font-heading text-xl font-bold text-charcoal-950">${a.routingTitle}</h2><p class="text-sm text-charcoal-500 mt-1">${a.routingSub}</p></div>
            <div class="space-y-3.5">
              ${[
                { key: 'stickySession', zh: '粘性会话路由（session_id 锚定边缘加速节点）', en: 'Sticky Session Routing (Pin an edge node via session_id)' },
                { key: 'lowBalCap', zh: '低余额与体验金保护（≤ ¥5 并发限制为 1，输出封顶 4096）', en: 'Low-Balance & Trial Guardrail (≤ ¥5 concurrency=1, 4096 cap)' },
                { key: 'strictFreeze', zh: '严格预冻结账本（ε = 0，余额不足立即拒绝）', en: 'Strict Pre-Freeze Ledger (ε = 0, reject on insufficient funds)' }
              ].map(g => `
                <div class="p-5 rounded-2xl border border-cream-200 bg-white flex items-center justify-between gap-4">
                  <span class="font-semibold text-sm text-charcoal-950">${state.lang === 'zh' ? g.zh : g.en}</span>
                  <button disabled data-toggle-guard="${g.key}" type="button" class="px-4 py-1.5 rounded-full text-xs font-semibold ${state.guardrails[g.key] ? 'bg-teal-50 text-tealcta-700 border border-teal-200' : 'bg-cream-100 text-charcoal-500'}">${state.guardrails[g.key] ? 'ON' : 'OFF'}</button>
                </div>
              `).join('')}
            </div>
          </article>`;
      } else if (state.adminTab === 'users') {
        content = `
          <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-6 fade-in">
            <div><h2 class="font-heading text-xl font-bold text-charcoal-950">${a.usersTitle}</h2><p class="text-sm text-charcoal-500 mt-1">${a.usersSub}</p></div>
            <div class="overflow-x-auto">
              <table class="w-full text-left border-collapse">
                <thead><tr class="border-b border-cream-200 text-xs font-semibold text-charcoal-500"><th class="py-3 pr-4">Account</th><th class="py-3 pr-4 text-right">Available</th><th class="py-3 pr-4 text-right">Frozen</th><th class="py-3 pr-4">Trial Grant</th><th class="py-3 text-right">Policy</th></tr></thead>
                <tbody class="divide-y divide-cream-100 text-sm">
                  ${state.adminUsers.map(usr => `
                    <tr class="hover:bg-cream-50/80"><td class="py-4 pr-4 font-mono text-xs font-semibold text-charcoal-950">${usr.email}</td><td class="py-4 pr-4 text-right font-mono font-bold text-charcoal-950">${usr.avail}</td><td class="py-4 pr-4 text-right font-mono text-charcoal-500">${usr.frozen}</td><td class="py-4 pr-4 text-xs text-charcoal-600">${usr.trial}</td><td class="py-4 text-right"><span class="px-2.5 py-0.5 rounded-full text-[11px] font-medium ${usr.status === 'normal' ? 'bg-teal-50 text-tealcta-700' : 'bg-clay-50 text-clay-700'}">${usr.status === 'normal' ? 'Standard' : 'Low-Bal Cap'}</span></td></tr>
                  `).join('')}
                </tbody>
              </table>
            </div>
          </article>`;
      } else if (state.adminTab === 'sync') {
        content = `
          <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-6 fade-in">
            <div><h2 class="font-heading text-xl font-bold text-charcoal-950">${a.syncTitle}</h2><p class="text-sm text-charcoal-500 mt-1">${a.syncSub}</p></div>
            <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div class="claude-well rounded-2xl p-5 space-y-2"><div class="text-xs text-charcoal-500">Desktop Release Channel</div><div class="font-mono font-bold text-lg text-charcoal-950">OneBridge Desktop</div><div class="text-xs text-charcoal-500">macOS (.dmg) · Windows (.exe)</div></div>
              <div class="claude-well rounded-2xl p-5 space-y-2"><div class="text-xs text-charcoal-500">Active Global Tariff</div><div class="font-mono font-bold text-lg text-clay-600">${state.role==="admin"?(state.pools[0]?.id||"—"):(state.tariffs[0]?.ver||"—")}</div><div class="text-xs text-charcoal-500">${state.lang==="zh"?"默认体验金":"Default trial credit"} · ${state.grant}</div></div>
            </div>
            <button id="a-btn-publish" type="button" class="px-5 py-2.5 rounded-xl btn-primary text-xs font-semibold">${state.lang === 'zh' ? '查看发布' : 'View releases'}</button>
          </article>`;
      } else if (state.adminTab === 'tickets') {
        content = `
          <article class="claude-card rounded-3xl p-6 sm:p-8 space-y-6 fade-in">
            <div><h2 class="font-heading text-xl font-bold text-charcoal-950">${a.ticketsTitle}</h2><p class="text-sm text-charcoal-500 mt-1">${a.ticketsSub}</p></div>
            <div class="space-y-3.5">
              ${state.tickets.map(tk => `
                <div class="p-5 rounded-2xl border border-cream-200 bg-white flex flex-col sm:flex-row sm:items-center justify-between gap-3">
                  <div><div class="font-bold text-sm text-charcoal-950">${tk.id} · ${state.lang === 'zh' ? tk.subjectZh : tk.subjectEn}</div><div class="font-mono text-xs text-charcoal-400 mt-0.5">${tk.user} · ${tk.time}</div></div>
                  <button data-resolve-tk="${tk.id}" type="button" class="px-3.5 py-1.5 rounded-xl text-xs font-semibold ${tk.status === 'open' ? 'btn-primary' : 'btn-outline'}">${tk.status === 'open' ? (state.lang === 'zh' ? '查看申请' : 'Review') : (state.lang === 'zh' ? '已解决' : 'Resolved')}</button>
                </div>
              `).join('')}
            </div>
          </article>`;
      }

      root.innerHTML = `
        <div class="grid grid-cols-1 lg:grid-cols-12 gap-6 items-start">
          <aside class="lg:col-span-3 claude-card rounded-3xl p-4 space-y-4">
            <div class="px-3 py-2 rounded-xl bg-clay-50 border border-clay-200/70 text-xs font-semibold text-clay-700 flex items-center gap-2">
              <i data-lucide="shield" class="w-3.5 h-3.5"></i><span>${state.lang === 'zh' ? '管理员运营视图' : 'Admin Operations'}</span>
            </div>
            <nav class="space-y-1.5">
              ${nav.map(item => `
                <button data-a-tab="${item.id}" type="button" class="no-scale w-full flex items-center gap-3 px-4 py-3 rounded-2xl text-sm font-semibold transition ${state.adminTab === item.id ? 'bg-cream-100 text-charcoal-950' : 'text-charcoal-500 hover:bg-cream-50 hover:text-charcoal-950'}">
                  <i data-lucide="${item.icon}" class="w-4 h-4 ${state.adminTab === item.id ? 'text-clay-600' : ''}"></i><span>${item.label}</span>
                </button>
              `).join('')}
            </nav>
          </aside>
          <section class="lg:col-span-9">${content}</section>
        </div>`;

      root.querySelectorAll('[data-a-tab]').forEach(b => b.addEventListener('click', () => { state.adminTab = b.getAttribute('data-a-tab'); render(); }));
      document.getElementById('a-btn-publish')?.addEventListener('click',()=>act('download'));
      root.querySelectorAll('[data-resolve-tk]').forEach(b=>b.onclick=()=>act('review'));
      document.getElementById('a-channels')?.addEventListener('click',()=>act('channels'));
      if (state.adminTab === 'profit') mountChart('admin');
    }

    function mountChart(mode) {
      const canvas = document.getElementById('console-chart');
      if (!canvas || !window.Chart) return;
      const datasets = mode === 'user'
        ? [
            { label: state.lang === 'zh' ? '实付消费 (¥)' : 'Actual Spend (¥)', data: state.daily.map(d=>d.spent_units==null?null:Number(d.spent_units)/1e8), borderColor: '#0F766E', backgroundColor: 'rgba(15,118,110,.08)', borderWidth: 2.5, fill: true, tension: 0.35 },
            { label: state.lang === 'zh' ? '缓存节省 (¥)' : 'Cache Saved (¥)', data: state.daily.map(d=>d.savings_units==null?null:Number(d.savings_units)/1e8), borderColor: '#D97757', borderWidth: 2, borderDash: [5, 4], fill: false, tension: 0.35 }
          ]
        : [
            { label: state.lang === 'zh' ? '平台营收 (¥)' : 'Revenue (¥)', data: state.daily.map(d=>d.spent_units==null?null:Number(d.spent_units)/1e8), borderColor: '#0F766E', backgroundColor: 'rgba(15,118,110,.08)', borderWidth: 2.5, fill: true, tension: 0.35 },
            { label: state.lang === 'zh' ? '模型服务成本 (¥)' : 'Model service cost (¥)', data: state.daily.map(d=>d.cost_units==null?null:Number(d.cost_units)/1e8), borderColor: '#D97757', borderWidth: 2, borderDash: [5, 4], fill: false, tension: 0.35 }
          ];
      activeChart = new Chart(canvas.getContext('2d'), {
        type: 'line',
        data: { labels: state.daily.map(d=>d.day.slice(5)), datasets },
        options: {
          responsive: true,
          maintainAspectRatio: false,
          plugins: { legend: { position: 'bottom', labels: { boxWidth: 12, color: '#6E6D68' } } },
          scales: { x: { grid: { display: false } }, y: { grid: { color: '#EAE8E1' }, ticks: { callback: v => '¥' + v } } }
        }
      });
    }

    function openModal(type) {
      const overlay = document.getElementById('modal-overlay');
      const box = document.getElementById('modal-box');
      let html = '';
      const lang=state.lang==='zh';
      if(type==='topup'){
        const methods=[...new Set(state.products.flatMap(p=>p.methods))];
        if(!methods.includes(state.method))state.method=methods[0]||'';
        const offers=state.products.filter(p=>p.methods.includes(state.method));
        if(!offers.some(p=>p.product_id===state.product))state.product=offers[0]?.product_id||'';
        html=`<div class="px-6 py-5 border-b border-cream-200 flex items-center justify-between"><strong>${lang?'扫码充值':'QR top-up'}</strong><button id="m-close" aria-label="Close">×</button></div><div class="p-6 space-y-4"><div class="grid grid-cols-2 gap-3">${methods.map(m=>`<button class="py-2.5 rounded-xl btn-outline" data-method="${esc(m)}">${m==='wechat_native'?(lang?'微信支付':'WeChat Pay'):(lang?'支付宝':'Alipay')}</button>`).join('')}</div><div class="grid grid-cols-4 gap-2">${!methods.length?(state.denominations||[]).map(f=>`<span class="py-2.5 text-center rounded-xl claude-well text-charcoal-500">${units((BigInt(f)*1000000n).toString())}</span>`).join(''):''}${offers.map(p=>`<button data-product="${esc(p.product_id)}" class="py-2.5 rounded-xl btn-outline">${units((BigInt(p.amount_cny_fen)*1000000n).toString())}</button>`).join('')}</div><button id="m-pay" ${state.product?'':'disabled'} class="w-full py-3 rounded-xl btn-primary text-sm font-semibold">${state.product?(lang?'生成扫码订单':'Generate QR order'):(lang?'暂无可用充值通道':'Top-up currently unavailable')}</button></div>`;
      }else{html=`<div class="p-6 space-y-3"><button id="m-close" aria-label="Close">×</button><p>${lang?'网关状态请以实际请求回执为准。':'Gateway status is available in request receipts.'}</p></div>`;}
      box.innerHTML=html; overlay.classList.remove('hidden');document.getElementById('m-close').onclick=closeModal;
      box.querySelectorAll('[data-product]').forEach(b=>b.onclick=()=>{state.product=b.dataset.product;openModal('topup');});
      box.querySelectorAll('[data-method]').forEach(b=>b.onclick=()=>{state.method=b.dataset.method;openModal('topup');});
      const pay=document.getElementById('m-pay');if(pay)pay.onclick=()=>{pay.disabled=true;act('checkout',{product:state.product,method:state.method});};
    }

    function closeModal() { document.getElementById('modal-overlay').classList.add('hidden'); }

    document.getElementById('nav-logo-slot').innerHTML = buildLogoSvg(30);
    document.getElementById('role-user').onclick=()=>act('user');
    document.getElementById('role-admin').onclick=()=>{if(state.isAdmin)act('admin');};
    const menu=document.getElementById('web-lang-menu'),template=menu.querySelector('button').cloneNode(false);
    menu.replaceChildren(...languages.map(l=>{const b=template.cloneNode(false);b.dataset.webLang=l.code;b.onclick=()=>{state.lang=l.code;localStorage.setItem('onebridge.console.lang',l.code);menu.classList.add('hidden');render();};return b;}));
    const saved=localStorage.getItem('onebridge.console.lang');if(languages.some(l=>l.code===saved))state.lang=saved;
    document.getElementById('btn-lang-toggle').onclick=e=>{e.stopPropagation();menu.classList.toggle('hidden');};
    document.addEventListener('click',()=>menu.classList.add('hidden'));
    document.addEventListener('keydown',e=>{if(e.key==='Escape'){menu.classList.add('hidden');closeModal();}});
    const accountMenu=document.getElementById('account-dropdown'),accountButton=document.getElementById('btn-account-menu');
    accountButton.onclick=()=>{accountMenu.classList.toggle('hidden');accountButton.setAttribute('aria-expanded',String(!accountMenu.classList.contains('hidden')));};
    document.addEventListener('click',e=>{if(!accountMenu.contains(e.target)&&!accountButton.contains(e.target))accountMenu.classList.add('hidden');});
    document.addEventListener('keydown',e=>{if(e.key==='Escape')accountMenu.classList.add('hidden');});
    document.getElementById('menu-go-account').onclick=()=>{accountMenu.classList.add('hidden');if(state.role==='admin'){act('account');return;}state.userTab='account';render();};
    document.getElementById('menu-logout').onclick=()=>act('logout');
    document.getElementById('btn-topup-header').onclick=()=>openModal('topup');
    document.getElementById('modal-overlay').onclick=e=>{if(e.target===e.currentTarget)closeModal();};
    document.getElementById('role-admin').hidden=true;
    window.addEventListener('message',e=>{
      if(e.source!==parent||e.origin!==location.origin||e.data!=='onebridge-console'||!e.ports[0])return;
      const dashboard = parent.location;
      if (dashboard.pathname === '/dashboard' && new URLSearchParams(dashboard.search).get('tab') === 'keys') {
        state.userTab = 'keys';
      }
      const initialTab=new URLSearchParams(dashboard.search).get('tab');
      if(dashboard.pathname==='/dashboard' && ['account','ledger','tariffs','referral'].includes(initialTab))state.userTab=initialTab;
      port?.close();port=e.ports[0];port.onmessage=({data})=>{
        if(data.rpc)operatorUI.resolve(data);
        if(data.snapshot) ingest(data.snapshot);
        if(data.notice){closeModal();showToast(data.notice);}
        if(typeof data.invoicePdf==='string' && data.invoicePdf.startsWith('blob:'+location.origin+'/')){
          const overlay=document.getElementById('modal-overlay'),box=document.getElementById('modal-box');
          const close=document.createElement('button');close.textContent=label('关闭','Close');close.onclick=closeModal;
          const viewer=document.createElement('iframe');viewer.title=label('电子发票','Electronic invoice');viewer.src=data.invoicePdf;
          viewer.style.cssText='width:100%;height:65vh';box.replaceChildren(close,viewer);overlay.classList.remove('hidden');
        }
        if(data.qr && /^data:image\/png;base64,/.test(data.qr)){
          const overlay=document.getElementById('modal-overlay'),box=document.getElementById('modal-box');box.replaceChildren();
          const img=new Image();img.alt=state.lang==='zh'?'支付二维码':'Payment QR code';img.src=data.qr;img.className='m-auto p-4';box.append(img);
          const status=document.createElement('p');status.className='p-4 text-center text-sm';status.textContent=data.status;box.append(status);
          const close=document.createElement('button');close.textContent=state.lang==='zh'?'关闭':'Close';close.onclick=closeModal;box.append(close);overlay.classList.remove('hidden');
        }
      };port.start();act('ready');
    });
