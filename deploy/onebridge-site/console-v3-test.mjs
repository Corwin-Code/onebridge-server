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
      window.operatorSnapshot=managementView=>ch.port1.postMessage({snapshot:{
        role:'admin',isAdmin:true,managementView,person:{email:'operator@example.invalid'}
      }});
      ch.port1.onmessage=({data})=>{
        window.consoleActions.push(data.name);
        if(data.name==='ready'){
          ch.port1.postMessage({snapshot:{
            role:'user',isAdmin:false,
            person:{email:'developer.with.a.very.long.name@example.invalid',status:'active',alerts:{enabled:true,threshold_fen:5000}},
            profile:{topup_products:[]},summary:{available_units:'0',recent_usage:[]},
            denominations:['5000','10000','50000','100000'],commission:{available_units:'999999999'},
            referral:{aff_code:'EXAMPLE123',aff_count:0},
            catalog:{items:[],reference_prices:{items:[{model_id:'claude-example',input_price_cny:'1.00',cache_read_price_cny:'0.10',output_price_cny:'2.00'}]}}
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
        assert.doesNotMatch(await f.locator('body').innerText(),/10⁻⁸|不可变账本|锁定价目版本|冻结中|0600 权限|\/v1\/(?:messages|responses)|Time \/ ID|Tool \/ Model|In \/ Cache Read \/ Out|\b(?:Tariff|Version|Cost)\b/);
      }
      assert.equal(await f.locator('#low-balance-switch').getAttribute('role'),'switch');
      await f.locator('#low-balance-switch').click();
      assert.equal(await f.locator('#threshold-input').isDisabled(),true);
      await f.locator('#low-balance-switch').click();
      await f.locator('#btn-account-menu').click();
      assert.equal(await f.locator('#dropdown-email').evaluate(n=>getComputedStyle(n).whiteSpace),'nowrap');
      await f.locator('#menu-go-ledger').click();
      assert.deepEqual(await f.locator('#view-billing th').allInnerTexts(),['调用时间','工具与模型','输入 / 缓存读取 / 输出','实付费用','结算状态']);
      await f.locator('[data-user-tab=pricing]').click();
      await f.getByText('暂未开放调用',{exact:true}).waitFor();
      assert.deepEqual(await f.locator('#view-pricing th').allInnerTexts(),['模型名称','所属系列','输入 (¥/1M)','缓存读取 (¥/1M)','输出 (¥/1M)','适用工具']);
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
    assert.deepEqual(await pg.evaluate(()=>[...new Set(window.consoleActions)].sort()),['ready','refreshPrices']);
    // The admin panel must be a sibling of the six user views. Nesting it
    // inside the hidden account view leaves a functional but invisible form.
    assert.equal(await f.locator('main > section.user-view').count(),6);
    assert.equal(await f.locator('main > #managed-content').count(),1);
    const operator=await readFile(new URL('../../backend/internal/handler/portal_operator.html',import.meta.url),'utf8');
    await pg.evaluate(html=>window.operatorSnapshot(html),operator);
    await f.locator('#managed-content [data-session-list]').waitFor({state:'visible'});
    await f.locator('[data-a-tab=notices]').click();
    const title=f.getByLabel('标题',{exact:true});
    await title.fill('Regression check');
    assert.equal(await title.inputValue(),'Regression check');
    await f.locator('[data-a-tab=codes]').click();
    await f.getByLabel('生成数量').waitFor();
    await f.locator('[data-a-tab=profit]').click();
    await f.locator('main > #managed-content').waitFor();
    assert.equal(await f.locator('main > .user-view:visible').count(),0);
    assert.equal(errors.length,0);
  } finally {
    await ctx.close();
  }
}
