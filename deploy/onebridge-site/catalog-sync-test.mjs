import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {extname,resolve,sep,join} from 'node:path';

const path='/api/v1/public/models';
const mime={'.html':'text/html','.js':'application/javascript','.css':'text/css','.woff2':'font/woff2','.svg':'image/svg+xml','.png':'image/png','.webp':'image/webp','.json':'application/json'};

// Only native IPC and the unrelated account shell are simulated. Both
// conditional reads and publication events reach the real Go application.
function desktopIPC() {
  if(window!==top)return;
  let seq=0;
  window.__TAURI_EVENT_PLUGIN_INTERNALS__={unregisterListener(){}};
  window.__TAURI_INTERNALS__={
    metadata:{currentWindow:{label:'main'},currentWebview:{label:'main'}},
    transformCallback:()=>++seq,unregisterCallback(){},convertFileSrc:s=>s,
    async invoke(command,args={}){
      if(command==='get_init_error')return null;
      if(command==='open_external'){window.__openedSupport=args.url;return;}
      if(command==='get_settings')return {language:'zh',checkUpdatesOnStartup:false};
      if(command.includes('models_dev'))return {config:{autoSyncEnabled:false,lastSyncAt:0}};
      if(command==='plugin:event|listen')return ++seq;
      if(command.endsWith('is_visible')||command.endsWith('is_focused'))return true;
      if(command!=='onebridge_action')return {};
      const {action,etag,version}=args.request;
      const url='/api/v1/public/models';
      if(action==='local')return {signed_in:false};
      if(action==='environment'||action==='workspace')return {};
      if(action==='bindings')return {items:[]};
      if(window.__nativeCatalog && (action==='catalog'||action==='watch_catalog'))
        return window.__nativeCatalog(action,action==='catalog'?etag:version);
      if(action==='catalog'){
        const res=await fetch(url,{cache:'no-cache',credentials:'omit',headers:etag?{'If-None-Match':etag}:{}});
        if(res.status===304)return {unchanged:true};
        return {etag:res.headers.get('etag'),catalog:(await res.json()).data};
      }
      if(action==='watch_catalog')return new Promise((yes,no)=>{
        const stream=new EventSource(url+'/events');
        stream.onmessage=e=>{if(+e.data!==version){stream.close();yes(+e.data);}};
        stream.onerror=()=>{stream.close();no(Error('Disconnected'));};
      });
      throw Error('Unexpected IPC action: '+action);
    }
  };
}

export async function openCatalogPages(browser,origin,width,height,deviceScaleFactor=1,readCatalog){
  assert.match(origin,/^http:\/\/127\.0\.0\.1:\d+$/);
  const errors=[], clients=[];
  const site=process.env.ONEBRIDGE_E2E_SITE, desktop=process.env.ONEBRIDGE_E2E_DESKTOP;
  async function open(name,pathname,dir){
    const ctx=await browser.newContext({viewport:{width,height},deviceScaleFactor,locale:'zh-CN',serviceWorkers:'block',colorScheme:'light'});
    const page=await ctx.newPage();
    page.setDefaultTimeout(12000);
    const state={page,name,reads:0,hits:0,events:0};
    clients.push(state);
    page.on('pageerror',e=>errors.push([name,e.message]));
    page.on('console',m=>{if(m.type()==='error')errors.push([name,m.text().slice(0,160)]);});
    page.on('response',r=>{
      const url=new URL(r.url());
      if(r.status()>=400)errors.push([name,url.pathname,r.status()]);
      if(url.pathname===path){
        state.reads++;
        if(r.status()===304)state.hits++;
      }
      if(url.pathname===path+'/events')state.events++;
    });
    if(name==='desktop'){
      if(readCatalog)await ctx.exposeFunction('__nativeCatalog',readCatalog);
      await ctx.addInitScript(desktopIPC);
    }
    if(name==='console')await ctx.addInitScript(()=>{
      localStorage.setItem('auth_token','offline-user');
      localStorage.setItem('auth_user',JSON.stringify({id:7,role:'user',username:'Example',email:'user@example.invalid',status:'active',onebridge_managed:true}));
      localStorage.setItem('onebridge.console.lang','zh');
    });
    await ctx.route('**/*',async r=>{
      const req=r.request(),url=new URL(req.url()),key=url.pathname;
      if(key==='/session-status.html')return r.fulfill({contentType:'text/html',body:'<script>onmessage=e=>e.source.postMessage({type:"onebridge-session",authenticated:false},e.origin)</script>'});
      if(url.origin!==origin){errors.push([name,'external',key]);return r.abort();}
      if(key===path || key===path+'/events'){
        if(req.headers().authorization)errors.push([name,'unexpected auth']);
        return r.continue();
      }
      if(name==='console'){
        if(key==='/setup/status')return r.fulfill({json:{code:0,data:{needs_setup:false}}});
        if(key.startsWith('/api/v1/')){
          const data=/\/(billing\/(orders|denominations)|codes\/history)$/.test(key)?[]:key.endsWith('/auth/me')?{id:7,role:'user',username:'Example',email:'user@example.invalid',status:'active',onebridge_managed:true}:
            {items:[],bindings:[],available_units:'0',available_grant:'0',recent_usage:[],topup_products:[],daily:[],enabled:false};
          return r.fulfill({json:{code:0,data}});
        }
        return r.continue();
      }
      if(key==='/installers/manifest.json')return r.fulfill({json:{}});
      const file=resolve(dir,key==='/'?'index.html':key==='/pricing'?'pricing.html':key.slice(1));
      if(!file.startsWith(resolve(dir)+sep))return r.abort();
      try{return await r.fulfill({body:await readFile(file),contentType:mime[extname(file)]||'application/octet-stream'});}
      catch{return r.fulfill({status:404});}
    });
    await page.goto(origin+pathname,{waitUntil:'domcontentloaded'});
    return page;
  }
  const [pricing,home,user,app]=await Promise.all([open('pricing','/pricing',site),open('home','/',site),
    open('console','/dashboard?tab=tariffs'),open('desktop','/',desktop)]);
  const consoleFrame=user.frameLocator('iframe[title=OneBridge]').first();
  return {pricing,home,user,app,consoleFrame,clients,errors};
}

export async function openSurfaces(browser,origin,width,height,output){
  const {pricing,home,user,app,consoleFrame,clients,errors}=await openCatalogPages(browser,origin,width,height);
  const desk=app;
  const showPrices=()=>app.locator('.v-nav[aria-label="模型与价目"]').click();
  await showPrices();
  const panels=[
    [pricing,'#pricing-tbody','#pricing-empty','[data-catalog-chat]','[data-refresh-catalog]'],
    [home,'#estimate-models','#estimate-models','[data-catalog-chat]','[data-refresh-catalog]'],
    [consoleFrame,'#console-pricing-body','#price-empty','[data-catalog-chat]','[data-refresh-catalog]'],
    [desk,'.v-table tbody','.v-empty','.v-empty .v-link','.v-card-heading button:has-text("刷新价目")']
  ];
  async function check(v,...prices){
    try{
      await Promise.all(panels.map(async ([scope,rows,empty,chat],i)=>{
        const {page,name}=clients[i];
        const label=v===5?'Example Rebuilt':'Example Pro';
        const root=scope.locator(prices.length?(i===1?'#pricing':rows):empty).first();
        if(prices.length){
          await scope.locator(rows).getByText(label,{exact:true}).first().waitFor();
          for(const p of prices)await root.filter({hasText:'¥'+p}).waitFor();
          if(i===3) {
            await app.locator('.v-nav[aria-label="我的工具"]').click();
            assert.equal(await app.locator('.v-tool .v-trigger').filter({hasText:label}).count(),2);
            assert.ok(await app.locator('.v-tool[aria-label="Claude Code"] .v-trigger').isDisabled());
            await showPrices();
          }
          if(i===1){
            const total=3*Number(prices[0])+9*Number(prices[1])+1.2*Number(prices[2]);
            assert.equal(await home.locator('#res-ours').textContent(),'¥'+(total*.8).toFixed(2)+' – ¥'+(total*1.2).toFixed(2));
            assert.equal(await home.locator('#res-saved').textContent(),'¥'+(9*(Number(prices[0])-Number(prices[1]))).toFixed(2));
          }
        }else{
          if(i===3)await root.filter({hasText:'精选模型接入中'}).waitFor();
          else await root.getByText('精选模型接入中',{exact:true}).waitFor();
          await scope.locator(chat).first().waitFor();
          assert.doesNotMatch(await scope.locator('body').innerText(),/Example Pro|Example Rebuilt/);
          if(i===3){
            assert.equal(await desk.locator('.v-table tbody tr').count(),0);
            await app.locator('.v-nav[aria-label="我的工具"]').click();
            assert.equal(await app.locator('.v-trigger:disabled').count(),3);
            await showPrices();
          }
          if(i===1)assert.equal(await home.locator('#res-ours').innerText(),'—');
        }
        const text=await scope.locator('body').innerText();
        assert.doesNotMatch(text,/上游|分组|采购|倍率|探针|Sub2API|CC[- ]Switch|柠唯科技|mapped-|参考价|预告|USD/i);
        const overflow=await scope.locator('body').evaluate(body=>{
          const doc=body.ownerDocument;
          return [doc.documentElement,body,...doc.querySelectorAll('#price-table,#pricing-table,#desktop-window,.public-models,#pricing,#estimate-models')]
            .filter(el=>el.clientWidth && el.scrollWidth>el.clientWidth+1).map(el=>[el.id||el.tagName,el.scrollWidth,el.clientWidth]);
        });
        assert.deepEqual(overflow,[],name+' overflow '+JSON.stringify(overflow));
        assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
        if(output&&[0,2].includes(v)){
          if(name==='home'&&prices.length)
            await page.screenshot({path:join(output,width+'-preview-v'+v+'.png'),animations:'disabled'});
          if(name==='home'||name==='console')
            await scope.locator(prices.length?rows:empty).first().evaluate(el=>el.scrollIntoView({block:'center',behavior:'instant'}));
          if(name==='pricing')await page.evaluate(()=>window.scrollTo({top:0,behavior:'instant'}));
          await page.screenshot({path:join(output,width+'-'+name+'-v'+v+'.png'),animations:'disabled'});
        }
      }));
      if(v===0){
        for(const [scope,,,chat] of panels){
          await scope.locator(chat).first().click();
          if(scope===desk)await app.waitForFunction(()=>window.__openedSupport==='https://onebridge.site/pricing?chat=1');
          else {
            await scope.locator('#chat-input').waitFor();
            await scope.locator('#chat-close').click();
            await scope.locator('#chat-input').waitFor({state:'hidden'});
          }
        }
      }
      if(v===2){
        for(const [scope,,,,selector] of panels)await scope.locator(selector).click();
        await Promise.all(clients.map(async client=>{
          for(let k=0;k<50&&!client.hits;k++)await client.page.waitForTimeout(100);
          assert.ok(client.hits,client.name+' missing 304');
        }));
      }
      if(v){
        const reply=await pricing.request.post(origin+'/v1/responses',{data:{model:'example-pro',input:'hello',max_output_tokens:2,prompt_cache_key:'catalog-e2e'}});
        assert.equal(reply.status(),prices.length?200:503);
        if(prices.length)assert.equal((await reply.json()).model,'example-pro');
      }
      assert.deepEqual(errors,[]);
    }catch(e){
      for(const {page,name,reads,hits,events} of clients){
        console.error(name,{v,reads,hits,events,errors:errors.slice(0,3)});
        if(output)await page.screenshot({path:join(output,width+'-'+name+'-failed.png')}).catch(()=>{});
      }
      throw e;
    }
  }
  return {check,verify:async()=>{
    for(const {page,name,reads,hits,events} of clients){
      assert.ok(reads>=6&&hits>=1&&events>=1,name+' missing network evidence');
      console.log(JSON.stringify({width,name,reads,hits,events}));
      await page.context().close();
    }
    assert.deepEqual(errors,[]);
  }};
}
