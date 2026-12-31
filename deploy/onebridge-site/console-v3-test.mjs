import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

// Exercise the shipped iframe through its real same-origin MessagePort. No
// network login, user data, model requests or financial writes are needed.
export async function consoleRegression(browser,configure,origin) {
  const ctx=await browser.newContext({locale:'zh-CN'});
  try {
    await configure(ctx);
    await ctx.route(origin+'/dashboard',r=>r.fulfill({contentType:'text/html',
      body:'<body style="margin:0"><iframe title="OneBridge" src="/site-assets/console/index.html" style="width:100vw;height:100vh;border:none"></iframe>'}));
    const pg=await ctx.newPage();
    const errors=[];
    pg.on('pageerror',e=>errors.push(e.name));
    await pg.goto(origin+'/?ref=EXAMPLE123');
    assert.equal(await pg.evaluate(()=>new URL(onebridgeAuthURL('/register')).searchParams.get('ref')),'EXAMPLE123');
    await pg.goto(origin+'/guide');
    assert.equal(await pg.locator('#btn-signup').evaluate(n=>new URL(n.href).searchParams.get('ref')),'EXAMPLE123');
    await pg.goto(origin+'/dashboard');
    const f=pg.frameLocator('iframe');
    await pg.evaluate(()=>{
      const ch=new MessageChannel();
      window.consoleActions=[];
      window.passwordAsked=[];
      window.bonusSaves=[];
      window.bonusOffers=[25,50,100,200,500,1000].map(n=>({amount_cny_fen:String(n*100),paid_units:String(n*1e8),bonus_units:'0'}));
      window.giftSaves=[];
      window.gift={enabled:false,grant_units:'500000000',daily_budget_units:null,since:null,
        granted_today:{accounts:0,units:'0'},granted_total:{accounts:3,units:'1500000000'}};
      window.setCatalog=items=>ch.port1.postMessage({catalog:{items}});
      window.operatorSnapshot=(managementView,role='admin')=>ch.port1.postMessage({snapshot:{
        role,isAdmin:true,managementView,person:{email:'operator@example.invalid'},
        summary:{available_units:'0',arrears_units:'54080000'},
        ops:{revenue_units:'0',cost_units:'0',gross_profit_units:'0',models:[],active_users:0,arrears_units:'54080000',
          arrears:[{user_id:7,email:'owing@example.invalid',arrears_units:'54080000',last_charged_at:'2026-12-16T10:00:00Z'}],
          reconciliation:[
            {day:'2026-12-07',requests:12,charged_units:'350000000',cost_units:'103060000',extra_requests:3,searches:1204,code_runs:2,other_tools:1,side_input_tokens:5000,side_output_tokens:90,regional_requests:1},
            {day:'2026-12-04',requests:2,charged_units:'3000000',cost_units:null,extra_requests:0,searches:0,code_runs:0,other_tools:0,side_input_tokens:0,side_output_tokens:0,regional_requests:0}],
          daily:Array.from({length:7},(_,i)=>({day:'2026-12-0'+(i+1),spent_units:'0',cost_units:'0'}))}
      }});
      ch.port1.onmessage=({data})=>{
        window.consoleActions.push(data.name);
        if(data.name==='admin'||data.name==='user')window.operatorSnapshot(window.operatorTemplate,data.name);
        if(data.name==='manage'){
          const {action,call}=data.fields;
          if(action==='saveTopupBonus'){
            window.bonusSaves.push(data.fields.offers);
            // The first save meets a bonus someone else has just changed.
            if(window.bonusSaves.length===1){
              window.bonusOffers[0].bonus_units='125000000';
              return ch.port1.postMessage({rpc:call,ok:false,reason:'bonus_changed'});
            }
            for(const c of data.fields.offers){
              const o=window.bonusOffers.find(o=>o.amount_cny_fen===c.amount_cny_fen);
              o.bonus_units=String(Number(o.paid_units)*c.bonus_bps/10000);
            }
          }
          if(action==='saveSignupGift'){
            const change=data.fields.change;
            window.giftSaves.push(change);
            // The first save meets a budget someone else has just set.
            if(window.giftSaves.length===1){
              window.gift.daily_budget_units='10000000000';
              return ch.port1.postMessage({rpc:call,ok:false,reason:'signup_gift_changed'});
            }
            Object.assign(window.gift,{enabled:change.enabled,daily_budget_units:change.daily_budget_units,since:change.enabled?'2026-12-31T08:00:00Z':null});
          }
          const values={
            inbox:{items:[{session_id:'local',unread_admin_count:1,status:'closed',visitor_label:'#001',source_path:'/guide',preview:'Test'}]},
            messages:{messages:[]},codes:{items:[],total:0},announcements:{items:[],total:0},
            modelOptions:[],
            topupOffers:{offers:window.bonusOffers,max_bonus_bps:5000},
            saveTopupBonus:{offers:window.bonusOffers,max_bonus_bps:5000},
            signupGift:{gift:window.gift,max_daily_budget_units:'10000000000000'},
            saveSignupGift:{gift:window.gift,max_daily_budget_units:'10000000000000'},
            models:{catalog_version:1,published_count:1,published_model_ids:['claude-example'],pending_model_ids:[],
              items:[{model_id:'claude-example',display_name:'Claude example',family:'Claude',tools:['claude_code'],status:'published'},
                {model_id:'gpt-example',display_name:'GPT example',family:'GPT',tools:['codex_cli'],status:'draft'}]
                .map(m=>({...m,input_price_cny:'1.00',cache_read_price_cny:'0.10',output_price_cny:'2.00',sort_order:0,routes:[]}))}
          };
          ch.port1.postMessage({rpc:call,ok:true,value:values[action]});
        }
        if(data.name==='password'){
          // What the gateway answers, in the order the dialog below asks.
          const {call,...asked}=data.fields;
          window.passwordAsked.push(asked);
          const sent=window.passwordAsked.filter(a=>a.action==='code').length;
          ch.port1.postMessage(asked.action==='code'
            ? sent===1 ? {passwordReply:call,ok:false,reason:'rate_limited',wait:1}
              : {passwordReply:call,ok:true,value:{challenge_id:'c'.repeat(43),expires_in:300,resend_after_seconds:60}}
            : asked.code==='000000' ? {passwordReply:call,ok:false,reason:'invalid_or_expired_code'} : {passwordReply:call,ok:true});
        }
        if(data.name==='ready'){
          ch.port1.postMessage({snapshot:{
            role:'user',isAdmin:false,
            person:{email:'developer.with.a.very.long.name@example.invalid',status:'active',alerts:{enabled:true,threshold_fen:5000}},
            profile:{topup_products:[20,25,50,100,200,500,1000].map(n=>({
              product_id:'cny-'+n,amount_cny_fen:String(n*100),grant_units:String(n*(n===200?110:100)*1e6),methods:['wechat_native']}))},
            summary:{available_units:'8652880000',recent_usage:['418000000','420000','0','1'].map((charged_units,i)=>({
              charged_units,occurred_at:'2026-12-16T10:00:00Z',model:'Example',tool:'codex_cli',request_id:String(i)}))},
            activity:{daily:[{day:'2026-12-16',spent_units:'418000000',savings_units:'420000'}]},
            orders:[20000,1000,2000].map((net_fen,i)=>({order_id:'order-'+i,method:'wechat_native',state:'credited',
              invoice_eligible:i===0,amount_fen:String(net_fen),net_fen,updated_at:'2026-12-16T10:00:00Z'})),
            denominations:['2500','5000','10000','20000','50000','100000'],commission:{available_units:'999999999'},
            referral:{aff_code:'EXAMPLE123',aff_count:0},
            catalog:{items:[]}
          }});
          ch.port1.postMessage({announcements:[{id:1,read:false,title:'Notice',category:'service',published_at:new Date().toISOString()}]});
        }
      };
      document.querySelector('iframe').contentWindow.postMessage('onebridge-console',location.origin,[ch.port2]);
    });
    await f.locator('#notice-dot').waitFor();
    assert.equal(await f.locator('#role-switch').isVisible(),false);
    assert.equal(await f.locator('footer,#chat-fab,input[type="checkbox"]').count(),0);
    for(const [width,height] of [[1440,900],[1280,800]]){
      await pg.setViewportSize({width,height});
      for(const tab of ['overview','billing','keys','pricing','referral','account']){
        await f.locator('[data-user-tab='+tab+']').click();
        await f.locator('#view-'+tab).waitFor();
        const sidebar=await f.locator('#sidebar-user>div').boundingBox();
        assert.equal(sidebar.y,88);
        assert.ok(sidebar.height>=height-112);
        const current=f.locator('.user-nav-btn[aria-current="page"]');
        assert.equal(await current.getAttribute('data-user-tab'),tab);
        const colors=await current.evaluate(async el=>{
          await Promise.all(el.getAnimations().map(a=>a.finished));
          const css=getComputedStyle(el);
          return [css.backgroundColor,css.color,css.fontWeight,getComputedStyle(el.querySelector('svg')).stroke];
        });
        assert.deepEqual(colors,['rgb(244, 243, 238)','rgb(15, 118, 110)','500','rgb(15, 118, 110)']);
        if(tab==='keys'||tab==='pricing'){
          const card=await f.locator('#view-'+tab+'>div').boundingBox();
          assert.deepEqual([card.y,card.height],[sidebar.y,sidebar.height]);
        }
        assert.doesNotMatch(await f.locator('body').innerText(),/10⁻⁸|不可变账本|锁定价目版本|冻结中|0600 权限|\/v1\/(?:messages|responses)|Time \/ ID|Tool \/ Model|In \/ Cache Read \/ Out|\b(?:Tariff|Version|Cost)\b/);
      }
      if(width===1440){
        // The account page has one way to set or change the password: a code
        // sent to the mailbox of the account, and no old password.
        const status=f.locator('#password-status'), send=f.locator('#password-send'), save=f.locator('#password-save');
        const fill=async(code,first,second)=>{
          await f.locator('#password-code-input').fill(code);
          await f.locator('#password-new-input').fill(first);
          await f.locator('#password-again-input').fill(second);
        };
        await f.locator('[data-action=password]').click();
        await f.locator('#password-modal').waitFor();
        assert.match(await f.locator('#password-intro').innerText(),/developer\.with\.a\.very\.long\.name@example\.invalid.*其他浏览器和桌面端的登录都会退出.*设备密钥不受影响/);
        assert.deepEqual(await f.locator('#password-modal input').evaluateAll(a=>a.map(i=>i.placeholder)),['6 位数字','至少 8 位','']);
        assert.ok(await f.locator('#password-code-input').evaluate(n=>n===document.activeElement));
        await fill('123456','long enough','long enough');
        await save.click();
        assert.equal(await status.innerText(),'请先点“发送验证码”。');
        await send.click();
        await f.getByText('发送太频繁，请 1 秒后再试。',{exact:true}).waitFor();
        await f.locator('#password-send:enabled').waitFor();
        assert.equal(await send.innerText(),'发送验证码');
        await send.click();
        await f.getByText('验证码已发送，5 分钟内有效。',{exact:true}).waitFor();
        assert.ok(await send.isDisabled());
        assert.match(await send.innerText(),/^重新发送（(?:60|59) 秒）$/);
        for(const [code,first,second,refusal] of [
          ['12345','long enough','long enough','请输入邮件里的 6 位验证码。'],
          ['123456','seven77','seven77','密码至少需要 8 位。'],
          ['123456','x'.repeat(73),'x'.repeat(73),'密码太长了，请缩短到 72 个英文字符（约 24 个汉字）以内。'],
          ['123456','long enough','long enoug','两次输入的密码不一致。'],
        ]){
          await fill(code,first,second);
          await save.click();
          assert.equal(await status.innerText(),refusal);
        }
        // None of those reached the gateway.
        assert.deepEqual(await pg.evaluate(()=>window.passwordAsked.map(a=>a.action)),['code','code']);
        await fill('000000','八个字的密码很长','八个字的密码很长');
        await save.click();
        await f.getByText('验证码不对或已过期。输错 5 次后需要重新发送。',{exact:true}).waitFor();
        assert.match(await status.getAttribute('class'),/text-\[#B91C1C\]/);
        assert.ok(await f.locator('#password-modal').isVisible());
        await fill('123456','八个字的密码很长','八个字的密码很长');
        await save.click();
        await f.locator('#password-modal').waitFor({state:'hidden'});
        assert.equal(await f.locator('#toast').innerText(),'密码已保存，其他设备上的登录已退出。');
        assert.deepEqual(await pg.evaluate(()=>window.passwordAsked.slice(2)),[
          {action:'set',challenge:'c'.repeat(43),code:'000000',password:'八个字的密码很长'},
          {action:'set',challenge:'c'.repeat(43),code:'123456',password:'八个字的密码很长'}]);
        // A password typed into the dialog does not stay in the page.
        assert.deepEqual(await f.locator('#password-modal input').evaluateAll(a=>a.map(i=>i.value)),['','','']);
        await f.locator('[data-action=password]').click();
        assert.equal(await status.innerText(),'');
        await f.locator('#password-modal [data-action=close]').first().click();
        await f.locator('#password-modal').waitFor({state:'hidden'});
      }
      assert.equal(await f.locator('#low-balance-switch').getAttribute('role'),'switch');
      await f.locator('#low-balance-switch').click();
      assert.equal(await f.locator('#threshold-input').isDisabled(),true);
      await f.locator('#low-balance-switch').click();
      await f.locator('#btn-account-menu').click();
      assert.equal(await f.locator('#dropdown-email').evaluate(n=>getComputedStyle(n).whiteSpace),'nowrap');
      await f.locator('#menu-go-ledger').click();
      assert.deepEqual(await f.locator('#view-billing th').allInnerTexts(),['调用时间','工具与模型','输入 / 缓存读取 / 缓存写入 / 输出','实付费用','结算状态']);
      await f.locator('[data-user-tab=pricing]').click();
      await f.getByText('精选模型接入中',{exact:true}).waitFor();
      assert.equal(await f.locator('#console-pricing-body tr,[data-price-filter]').count(),0);
      await pg.evaluate(()=>window.setCatalog([{model_id:'deepseek-example',display_name:'deepseek-example',family:'DeepSeek',tools:['workbuddy'],
        input_price_cny:'1.00',cache_read_price_cny:'0.10',cache_write_price_cny:'1.25',output_price_cny:'2.00'}]));
      await f.locator('[data-price-filter="DeepSeek"]').click();
      assert.deepEqual(await f.locator('[data-price-filter]').allInnerTexts(),['全部 (1)','DeepSeek (1)']);
      assert.deepEqual(await f.locator('#console-pricing-body tr td:first-child').allInnerTexts(),['deepseek-example']);
      assert.doesNotMatch(await f.locator('#view-pricing').innerText(),/暂未开放调用|单一透明人民币单价|粘性缓存自动省费|在线开具电子发票/);
      assert.equal(await f.locator('#view-pricing>div').evaluate(el=>el.getBoundingClientRect().bottom),height-24);
      assert.deepEqual(await f.locator('#view-pricing th').allInnerTexts(),['模型名称','所属系列','输入 (¥/1M)','缓存读取 (¥/1M)','缓存写入 (¥/1M)','输出 (¥/1M)','适用工具']);
      assert.deepEqual(await f.locator('#console-pricing-body tr td:nth-child(n+3):nth-child(-n+6)').allInnerTexts(),['¥1.00','¥0.10','¥1.25','¥2.00']);
      assert.equal(await f.locator('#console-pricing-body .price-note').count(),0);
      await pg.evaluate(()=>window.setCatalog([{model_id:'claude-example',display_name:'claude-example',family:'Claude',tools:['claude_code'],
          input_price_cny:'0.33',cache_read_price_cny:'0.033',cache_write_price_cny:'0.4125',output_price_cny:'1.65',
          cache_write_price_cny_by_ttl:{'5m':'0.4125','1h':'0.66'},
          price_bands:[{max_context_tokens_inclusive:200000,input_price_cny:'0.33',cache_read_price_cny:'0.033',output_price_cny:'1.65',cache_write_price_cny_by_ttl:{'5m':'0.4125','1h':'0.66'}},
            {max_context_tokens_inclusive:null,input_price_cny:'0.66',cache_read_price_cny:'0.066',output_price_cny:'2.475',cache_write_price_cny_by_ttl:{'5m':'0.825','1h':'1.32'}}],
          time_prices:{timezone:'Asia/Shanghai',weekdays_only:true,periods:[{start:'09:00',end:'12:00',price_factor:'2'},{start:'14:00',end:'18:00',price_factor:'1.5'}]}}]));
      await f.locator('[data-price-filter="Claude"]').waitFor();
      assert.deepEqual(await f.locator('#console-pricing-body tr:not(.price-note) td:nth-child(n+3):nth-child(-n+6)').allInnerTexts(),['¥0.33','¥0.033','¥0.4125','¥1.65']);
      assert.deepEqual(await f.locator('#console-pricing-body tr.price-note p').allInnerTexts(),['缓存写入：保留 1 小时 ¥0.66',
          '输入超过 200K Token 的请求：输入 ¥0.66 · 缓存读取 ¥0.066 · 缓存写入 ¥0.825（保留 1 小时 ¥1.32） · 输出 ¥2.475',
          '工作日 09:00–12:00 按表中价格的 2 倍计费，14:00–18:00 按表中价格的 1.5 倍计费（北京时间）']);
      assert.equal(await f.locator('#console-pricing-body tr.price-note td').getAttribute('data-label'),null);
      await pg.evaluate(()=>window.setCatalog([]));
      await f.getByText('精选模型接入中',{exact:true}).waitFor();
      await f.locator('[data-user-tab=referral]').click();
      assert.equal(await f.locator('#referral-url-text').textContent(),'https://onebridge.site/?ref=EXAMPLE123');
      assert.ok(await f.locator('#transfer-commission').isDisabled());
      await f.locator('[data-user-tab=overview]').click();
      await f.locator('#u-redeem').click();
      await f.locator('#redeem-code-input').focus();
      await pg.waitForTimeout(250);
      const style=await f.locator('#redeem-code-input').evaluate(n=>[getComputedStyle(n).borderColor,getComputedStyle(n).boxShadow]);
      assert.equal(style[0],'rgb(15, 118, 110)');
      assert.match(style[1],/0\.14/);
      await pg.keyboard.press('Escape');
      await f.locator('#redeem-modal').waitFor({state:'hidden'});
    }
    for (const width of [1440,390,320]) {
      await pg.setViewportSize({width,height:900});
      await f.locator('[data-user-tab=overview]').click();
      for (const id of ['header-balance','overview-balance']) {
        const value=f.locator('#'+id);
        assert.equal(await value.innerText(),'¥86.53');
        assert.equal(await value.getAttribute('data-precise'),'¥86.528800');
      }
      assert.equal(await f.locator('#overview-arrears').isVisible(),false);
      const labels=await f.locator('#billingTrendChart').evaluate(c=>{
        const chart=c.ownerDocument.defaultView.Chart.getChart(c);
        const label=chart.options.plugins.tooltip.callbacks.label;
        return chart.data.datasets.map((dataset,datasetIndex)=>label({dataset,datasetIndex,dataIndex:0}));
      });
      assert.match(labels[0],/¥4\.18$/);
      assert.match(labels[1],/¥0\.0042$/);
      await f.locator('#btn-topup-header').click();
      const tiers=f.locator('#tier-list');
      assert.deepEqual(await tiers.locator('button').allTextContents(),['¥25','¥50','¥100','¥200送 ¥20.00','¥500','¥1000']);
      assert.equal(await tiers.evaluate(el=>getComputedStyle(el).gridTemplateColumns.split(' ').length),3);
      assert.equal(await tiers.locator('[aria-pressed=true]').innerText(),'¥100');
      await tiers.locator('[data-fen="2500"]').click();
      assert.equal(await tiers.locator('[aria-pressed=true]').getAttribute('data-product'),'cny-25');
      await pg.keyboard.press('Escape');
      await f.locator('[data-user-tab=billing]').click();
      assert.equal(await f.locator('#order-list [data-invoice=apply]').count(),1);
      assert.match(await f.locator('#order-list').innerText(),/¥10\.00[\s\S]+¥20\.00/);
      assert.deepEqual(await f.locator('#usage-table-body td:nth-child(4)').allTextContents(),['¥4.18','¥0.0042','¥0.00','< ¥0.0001']);
      assert.ok(await f.locator('html').evaluate(el=>el.scrollWidth<=el.clientWidth+1),'billing overflow at '+width);
    }
    // The password dialog is the only part of this walk that asks the host for anything.
    assert.deepEqual(await pg.evaluate(()=>[...new Set(window.consoleActions)].sort()),['password','ready']);
    // The admin panel must be a sibling of the six user views. Nesting it
    // inside the hidden account view leaves a functional but invisible form.
    assert.equal(await f.locator('main > section.user-view').count(),6);
    assert.equal(await f.locator('main > #managed-content').count(),1);
    const operator=await readFile(new URL('../../backend/internal/handler/portal_operator.html',import.meta.url),'utf8');
    await pg.evaluate(html=>{window.operatorTemplate=html;window.operatorSnapshot(html);},operator);
    for(const [width,height] of [[1440,900],[1280,800]]){
      await pg.setViewportSize({width,height});
      const roleSwitch=f.locator('#role-switch');
      await roleSwitch.waitFor();
      const initial=await roleSwitch.boundingBox();
      assert.equal(initial.x+initial.width/2,width/2);
      for(const role of ['user','admin','user','admin']){
        await f.locator('#role-'+role).click();
        await f.locator('#role-'+role+'[aria-selected=true]').waitFor();
        assert.equal((await roleSwitch.boundingBox()).x,initial.x);
        // An account that owes sees zero available and the amount owed.
        if(role==='user'){
          await f.locator('[data-user-tab=overview]').click();
          assert.equal(await f.locator('#overview-balance').innerText(),'¥0.00');
          assert.equal(await f.locator('#overview-arrears').innerText(),'欠费 ¥0.54。结清前不能发起新请求，充值会先抵扣欠费。');
        }
      }
      await f.locator('[data-a-tab=chats]').click();
      await f.locator('#chat-closed-banner').waitFor();
      assert.equal(await f.locator('#chat-reply-form').isVisible(),false);
      assert.equal(await f.locator('#chat-header-status').evaluate(n=>getComputedStyle(n).color),'rgb(110, 109, 104)');
      assert.equal(await f.locator('#chat-toggle-status-btn').textContent(),'重新打开');
      assert.equal(await f.locator('header #notice-wrap:visible,header #btn-topup-header:visible,main > .user-view:visible').count(),0);
      assert.equal(await f.locator('#sidebar-admin>div').evaluate(n=>n.getBoundingClientRect().bottom),height-24);
      assert.equal(await f.locator('#view-support>div').evaluate(n=>n.getBoundingClientRect().bottom),height-24);
      assert.equal(await f.locator('#sidebar-admin a[href="/admin/accounts"]').getAttribute('target'),'_blank');
      await f.locator('#btn-account-menu').click();
      assert.equal(await f.locator('#account-popover').evaluate(n=>n.offsetWidth),240);
      assert.equal(await f.locator('#dropdown-email').evaluate(n=>getComputedStyle(n).whiteSpace),'nowrap');
      await pg.keyboard.press('Escape');
      await f.locator('[data-a-tab=prices]').click();
      const nav=await f.locator('.admin-nav-btn > span:first-child').evaluateAll(spans=>spans.map(el=>{
        const icon=el.querySelector('svg').getBoundingClientRect();
        const label=new Range();
        label.selectNodeContents(el.querySelector(".truncate"));
        return [icon.left,label.getBoundingClientRect().left-icon.right];
      }));
      assert.equal(nav.length,5);
      assert.ok(nav.every(([left,gap])=>left===nav[0][0] && gap===10));
      await f.locator('[data-pfilter=draft]').click();
      await f.locator('#admin-pricing-tbody [data-op=edit]').waitFor();
      await f.locator('#price-search-input').fill('Codex');
      assert.equal(await f.locator('#admin-pricing-tbody [data-op=edit]').count(),1);
      assert.doesNotMatch(await f.locator('#managed-content').innerText(), /参考价|预告/);
      for(const [tab,field] of [['notices','#ann-title-input'],['codes','#code-qty-input']]){
        await f.locator('[data-a-tab='+tab+']').click();
        const panel=f.locator('#managed-content');
        assert.equal(await panel.locator('select,input[type=checkbox],form:visible').count(),0);
        await panel.locator('[data-create]').click();
        await f.locator(field).focus();
        await pg.waitForTimeout(225);
        assert.match(await f.locator(field).evaluate(n=>getComputedStyle(n).boxShadow),/0\.14/);
        await pg.keyboard.press('Escape');
        await panel.locator('[role=dialog]').waitFor({state:'hidden'});
      }
      if(width===1440){
        // The bonus tab replaces the code list and saves only on a second click.
        const panel=f.locator('#managed-content'), save=f.locator('#bonus-save');
        const row=n=>'#bonus-tbody tr:nth-child('+n+') ';
        await f.locator('#tab-code-bonus').click();
        await f.locator(row(6)+'input').waitFor();
        assert.equal(await panel.locator('[data-codes-only]:visible,[data-pages]:visible,[role=dialog]:visible').count(),0);
        assert.deepEqual(await f.locator('#bonus-tbody td:first-child').allInnerTexts(),['¥25','¥50','¥100','¥200','¥500','¥1000']);
        assert.deepEqual(await f.locator(row(3)+'td:nth-child(n+3)').allInnerTexts(),['¥0.00','¥100.00']);
        assert.equal(await save.isDisabled(),true);
        await f.locator('#bonus-all-input').fill('10');
        await f.locator('#bonus-all-apply').click();
        assert.deepEqual(await f.locator(row(3)+'td:nth-child(n+3)').allInnerTexts(),['¥10.00','¥110.00']);
        assert.equal(await save.isDisabled(),false);
        await f.locator(row(2)+'input').fill('50.01');
        assert.equal(await save.isDisabled(),true);
        assert.match(await f.locator('#bonus-status').innerText(),/0 到 50 之间/);
        await f.locator(row(2)+'input').fill('0');
        await save.click();
        assert.equal(await save.innerText(),'确认保存');
        assert.equal(await pg.evaluate(()=>window.bonusSaves.length),0);
        // Editing after the first click withdraws it.
        await f.locator(row(6)+'input').fill('12.5');
        assert.equal(await save.innerText(),'保存赠送比例');
        await save.click();
        await save.click();
        // The refused save reloads what is in effect and keeps nothing typed.
        await f.locator(row(1)+'input[value="5"]').waitFor();
        assert.deepEqual(await pg.evaluate(()=>window.bonusSaves[0].map(c=>[c.amount_cny_fen,c.bonus_bps,c.expected_bonus_units])),
          [['2500',1000,'0'],['10000',1000,'0'],['20000',1000,'0'],['50000',1000,'0'],['100000',1250,'0']]);
        assert.deepEqual(await f.locator(row(1)+'td:nth-child(n+3)').allInnerTexts(),['¥1.25','¥26.25']);
        assert.equal(await f.locator(row(3)+'input').inputValue(),'0');
        await f.locator(row(1)+'input').fill('10');
        await save.click();
        await save.click();
        await f.locator(row(1)+'input[value="10"]').waitFor();
        assert.deepEqual(await pg.evaluate(()=>window.bonusSaves[1]),[{amount_cny_fen:'2500',bonus_bps:1000,expected_bonus_units:'125000000'}]);
        assert.deepEqual(await f.locator(row(1)+'td:nth-child(n+3)').allInnerTexts(),['¥2.50','¥27.50']);
        assert.equal(await save.isDisabled(),true);
        // The sign-up gift tab takes the bonus panel's place.
        const keep=f.locator('#gift-save'), given=f.locator('#gift-enabled'), cap=f.locator('#gift-budget-input'), said=f.locator('#gift-status');
        await f.locator('#tab-code-gift').click();
        await f.locator('#gift-amount:has-text("¥5.00")').waitFor();
        assert.equal(await f.locator('#bonus-panel').isVisible(),false);
        assert.equal(await panel.locator('[data-codes-only]:visible,[data-pages]:visible,[role=dialog]:visible').count(),0);
        assert.equal(await given.getAttribute('aria-checked'),'false');
        assert.equal(await cap.inputValue(),'');
        assert.equal(await f.locator('#gift-since').innerText(),'');
        assert.equal(await f.locator('#gift-today').innerText(),'0 个账号，共 ¥0.00');
        assert.equal(await f.locator('#gift-total').innerText(),'3 个账号，共 ¥15.00');
        assert.match(await said.innerText(),/未开启/);
        assert.equal(await keep.isDisabled(),true);
        await given.click();
        assert.equal(await keep.isDisabled(),false);
        // A budget below one gift would give nothing.
        await cap.fill('4');
        assert.equal(await keep.isDisabled(),true);
        assert.match(await said.innerText(),/¥5\.00 到 ¥100000\.00/);
        await cap.fill('');
        await keep.click();
        assert.equal(await keep.innerText(),'确认保存');
        assert.match(await said.innerText(),/每个到账 ¥5\.00/);
        assert.equal(await pg.evaluate(()=>window.giftSaves.length),0);
        // Changing something after the first click withdraws it.
        await cap.fill('50');
        assert.equal(await keep.innerText(),'保存');
        await keep.click();
        await keep.click();
        // The refused save reloads what is in effect and keeps nothing typed.
        await f.locator('#gift-status:has-text("未开启")').waitFor();
        assert.deepEqual(await pg.evaluate(()=>window.giftSaves[0]),
          {enabled:true,daily_budget_units:'5000000000',expected_enabled:false,expected_daily_budget_units:null});
        assert.equal(await cap.inputValue(),'100');
        assert.equal(await given.getAttribute('aria-checked'),'false');
        await given.click();
        await cap.fill('');
        await keep.click();
        await keep.click();
        await f.locator('#gift-status:has-text("发放中")').waitFor();
        assert.deepEqual(await pg.evaluate(()=>window.giftSaves[1]),
          {enabled:true,daily_budget_units:null,expected_enabled:false,expected_daily_budget_units:'10000000000'});
        assert.equal(await given.getAttribute('aria-checked'),'true');
        assert.match(await f.locator('#gift-since').innerText(),/^20\d\d-\d\d-\d\d \d\d:\d\d 起注册的账号$/);
        assert.equal(await keep.isDisabled(),true);
        await f.locator('#tab-code-promo').click();
        assert.equal(await f.locator('#bonus-panel').isVisible(),false);
        assert.equal(await f.locator('#gift-panel').isVisible(),false);
        assert.equal(await panel.locator('[data-codes-only]:visible').count(),3);
        assert.equal(await f.locator('#code-search-input').getAttribute('placeholder'),'搜索优惠码或活动备注…');
      }
      await f.locator('[data-a-tab=profit]').click();
      await f.locator('#revenueChart').waitFor();
      const scale=await f.locator('#revenueChart').evaluate(n=>{
        const y=n.ownerDocument.defaultView.Chart.getChart(n).scales.y;
        return [y.min,y.max,Math.min(...y.ticks.map(t=>t.value))];
      });
      assert.deepEqual(scale,[0,100,0]);
      assert.equal(await f.locator('#kpi-cost').innerText(),'¥0.00');
      assert.equal(await f.locator('#kpi-profit').innerText(),'¥0.00');
      assert.match(await f.locator('#kpi-margin').innerText(),/0\.0%/);
      assert.equal(await f.locator('#arrears-total').innerText(),'合计 ¥0.54');
      assert.deepEqual(await f.locator('#arrears-body td:nth-child(-n+2)').allInnerTexts(),['owing@example.invalid','¥0.54']);
      assert.deepEqual(await f.locator('#reconciliation-body tr:first-child td').allInnerTexts(),
        ['2026-12-07','12','¥3.50','¥1.03','1,204','2','1','5,000 / 90','1']);
      // A day with a charge that has no usage record has no cost to show.
      assert.equal(await f.locator('#reconciliation-body tr:nth-child(2) td:nth-child(4)').innerText(),'待核对');
    }
    await checkConsoleLayout(pg,f);
    assert.equal(errors.length,0);
  } finally {
    await ctx.close();
  }
}

// Measure the active panel, not just its wrapper. Force scroll between tabs
// so that long and short pages exercise the same scrollbar reservation.
async function checkConsoleLayout(page, frame) {
  const main = frame.locator('#main-content');
  await main.evaluate(() => document.fonts.ready.then(() => true));
  for (const width of [1440,1280,1024,900,768,640,414,375,320]) {
    await page.setViewportSize({width,height:width===1440 ? 900 : 800});
    let baseline;
    for (const lang of ['zh','en']) {
      await frame.locator('#btn-lang-toggle').click();
      await frame.locator('[data-web-lang='+lang+']').click();
      const chat = await frame.locator('#chat-drawer').textContent();
      assert.ok(chat.includes(lang==='zh'?'官方技术支持 · 通常几分钟内回复':'Official Support · Typically replies in minutes'));
      assert.doesNotMatch(chat, /@/);
      for (const role of ['user','admin']) {
        await frame.locator('#role-'+role).click();
        await frame.locator('#role-'+role+'[aria-selected=true]').waitFor();
        const buttons = frame.locator('#sidebar-'+role+' nav button');
        assert.equal(await buttons.count(), role==='user'?6:5);
        const labels = await buttons.locator('.truncate').evaluateAll(spans => spans.map(el => {
          const style = getComputedStyle(el);
          return [el.textContent,style.whiteSpace,style.textAlign,el.scrollWidth-el.clientWidth];
        }));
        assert.equal(labels.length,await buttons.count());
        if (lang==='en' && role==='admin') {
          assert.equal(labels[0][0],'Conversations');
          assert.equal(labels[3][0],'Codes & coupons');
        }
        for (const [label,wrap,align,over] of labels) {
          assert.deepEqual([wrap,align,over],['nowrap','left',0],width+' '+label);
        }
        for (const button of await buttons.all()) {
          await button.click();
          const result = await main.evaluate(el => {
            const rect = selector => document.querySelector(selector).getBoundingClientRect();
            const fixed = () => {
              const header = rect('body>header'), roleSwitch = rect('#role-switch');
              const sidebar = rect('aside:not(.hidden)'), status = rect('aside:not(.hidden) nav+div');
              return [header.left,header.top,header.bottom,roleSwitch.left,roleSwitch.top,sidebar.left,sidebar.top,status.bottom];
            };
            const panel = rect('.user-view:not(.hidden),.admin-view');
            const before = fixed(), top = el.scrollTop;
            const overflow = Math.max(document.documentElement.scrollWidth - innerWidth,el.scrollWidth - el.clientWidth);
            el.scrollTop = 80;
            return {
              page:el.dataset.page, before, after:fixed(), top, overflow,
              axes:[...before,el.getBoundingClientRect().left,panel.left,panel.top],
              gutter:getComputedStyle(el).scrollbarGutter
            };
          });
          const id = [width,lang,result.page].join('/');
          baseline ??= result.axes;
          assert.deepEqual(result.axes,baseline,'page shift '+id);
          assert.deepEqual(result.after,result.before,'scroll shift '+id);
          assert.equal(result.top,0,id);
          assert.equal(result.overflow,0,id);
          assert.equal(result.gutter,'stable',id);
        }
        await main.evaluate(el=>{el.scrollTop=0;});
      }
    }
  }
}
