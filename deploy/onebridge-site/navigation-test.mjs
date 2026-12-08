import assert from 'node:assert/strict';
import { mkdir, readFile, writeFile } from 'node:fs/promises';
import { extname, resolve, sep } from 'node:path';
import { createServer } from 'node:http';
import { createHash } from 'node:crypto';
import { parseArgs } from 'node:util';
import { chromium } from 'playwright-core';

const { values } = parseArgs({options:{dir:{type:'string'},target:{type:'string'},browser:{type:'string'},screenshots:{type:'string'}}});
if (Boolean(values.dir) === Boolean(values.target)) throw new Error('Supply either --dir or --target');
const origin = values.target ? new URL(values.target).origin : 'https://onebridge.site';
const browser = await chromium.launch({executablePath:values.browser,headless:true});
const widths = [320,360,375,389,390,414,640,767,768,800,853,900,960,1023,1024,1025,1080,1152,1180,1260,1279,1280,1440];
const downloads = [
  'https://claude.ai/api/desktop/darwin/universal/dmg/latest/redirect',
  'https://claude.ai/api/desktop/win32/x64/setup/latest/redirect',
  'https://claude.ai/api/desktop/win32/arm64/setup/latest/redirect',
  'https://apps.microsoft.com/detail/9P6K58THS811',
  'https://claude.com/download',
  'https://formulae.brew.sh/cask/claude'
];
const mime={'.html':'text/html','.css':'text/css','.js':'application/javascript','.woff2':'font/woff2','.svg':'image/svg+xml','.png':'image/png'};
let checked=0;
try {
  let member=false;
  async function configure(context) {
    if (values.dir) {
      const dir=resolve(values.dir);
      await context.route(origin+'/**',async route=>{
        const url=new URL(route.request().url());
        if (url.pathname==='/installers/manifest.json') return route.fulfill({contentType:'application/json',body:'{}'});
        const name=url.pathname.slice(1);
        const filename=['','downloads','guide','pricing','privacy','terms'].includes(name)
          ? (name || 'index')+(url.searchParams.get('lang')==='en'?'.en':'')+'.html'
          : name.endsWith('/') ? name+'index.html' : name;
        const file=resolve(dir,filename);
        if (!file.startsWith(dir+sep)) return route.abort();
        try { await route.fulfill({body:await readFile(file),contentType:mime[extname(file)] || 'application/octet-stream'}); }
        catch { await route.fulfill({status:404}); }
      });
    }
    await context.route('https://api.onebridge.site/session-status.html',r=>r.fulfill({contentType:'text/html',
      body:"<script>onmessage=e=>e.source.postMessage({type:'onebridge-session',authenticated:"+member+"},e.origin)</script>"}));
  }
  const context=await browser.newContext({permissions:['clipboard-read','clipboard-write']});
  await configure(context);
  const page=await context.newPage(), errors=[];
  page.on('pageerror',error=>errors.push(error.message));
  const menu=page.locator('#btn-site-nav'), panel=page.locator('#site-nav-menu');
  const destinations=page.locator('#site-nav-inline a:visible, #site-nav-destinations a:visible');
  for (const lang of ['zh','en']) {
    for (member of [false,true]) {
      await page.goto(origin+'/?lang='+lang);
      await page.waitForFunction(expected=>document.documentElement.dataset.session===expected, member?'member':'guest');
      await page.evaluate(()=>document.fonts.ready);
      for (const width of widths) {
        await page.setViewportSize({width,height:844});
        const measurements=await page.evaluate(()=>{
          const header=document.querySelector('#site-header');
          const inline=[...header.querySelectorAll('#site-nav-inline a')].filter(a=>a.offsetWidth);
          const multiline=inline.filter(link=>{
            const range=document.createRange();
            range.selectNodeContents(link);
            const tops=[...range.getClientRects()].map(r=>r.top);
            return Math.max(...tops)-Math.min(...tops)>4;
          }).map(a=>a.textContent.trim());
          const controls=[...header.querySelectorAll(':scope > div > a,#site-nav-inline a,button')].filter(e=>e.offsetWidth)
            .map(e=>e.getBoundingClientRect()).sort((a,b)=>a.left-b.left);
          const overflow=controls.some((r,i)=>r.left < -1 || r.right>document.documentElement.clientWidth+1 ||
            (i>0 && r.left<controls[i-1].right-1));
          return {inline:inline.length,multiline,overflow};
        });
        assert.deepEqual(measurements,{inline:width>=1024?5:0,multiline:[],overflow:false},lang+' '+width+' '+(member?'member':'guest')+' '+JSON.stringify(measurements));
        const header=page.locator('#site-header');
        assert.equal(await header.locator('#btn-header-console').isVisible(),member);
        assert.equal(await header.locator('#btn-header-login').isVisible(),!member);
        assert.equal(await header.locator('#btn-header-signup').isVisible(),!member);
        assert.equal(await header.locator('#btn-status').count(),0);
        assert.deepEqual(await page.locator('#site-nav-inline a').evaluateAll(a=>a.map(x=>x.getAttribute('href'))),['#why','#desktop','#pricing','/guide','/downloads']);
        assert.equal(await header.locator('a[href$="#faq"]').count(),0);
        assert.equal(await page.locator('footer a[href="#faq"]').innerText(),lang==='zh'?'常见问题':'FAQ');
        assert.ok(await header.locator('a,button').evaluateAll(items=>items.every(el=>el.classList.contains('whitespace-nowrap') && el.classList.contains('shrink-0'))));
        if (width<1024) {
          await menu.click();
          assert.equal(await menu.getAttribute('aria-expanded'),'true');
          assert.equal(await destinations.count(),5);
          assert.equal(new Set(await destinations.evaluateAll(links=>links.map(a=>a.getAttribute('href')))).size,5);
          const rect=await panel.boundingBox();
          assert.ok(rect && rect.x>0 && Math.abs(rect.x+rect.width-width)<=1 && rect.y===0 && rect.height===844,'modal drawer fills the right edge');
          assert.ok(await panel.evaluate(el=>el.matches(':modal') && el.contains(document.activeElement)));
          const signup=page.locator('#btn-header-signup:visible, #site-nav-menu a[href$="/register"]:visible');
          const signin=page.locator('#btn-header-login:visible, #site-nav-menu a[href$="/login"]:visible');
          assert.equal(await signup.count(),member?0:1);
          assert.equal(await signin.count(),member?0:1);
          await page.keyboard.press('Escape');
          await panel.waitFor({state:'hidden'});
          assert.equal(await menu.getAttribute('aria-expanded'),'false');
          assert.ok(await menu.evaluate(b=>b===document.activeElement));
        } else {
          assert.ok(await menu.isHidden());
          assert.ok(await panel.isHidden());
          assert.deepEqual(await destinations.allTextContents(),lang==='zh'?['核心优势','客户端预览','透明价目','用户手册','下载中心']:['Key benefits','Desktop preview','Pricing','User guide','Downloads']);
          assert.equal(await page.locator('#site-nav-inline').evaluate(el=>getComputedStyle(el).columnGap),width>=1280?'28px':'20px');
          assert.equal(await header.locator('#lang-toggle-label').innerText(),lang==='zh'?'中文':'EN');
        }
        checked++;
      }
    }
    await page.setViewportSize({width:1023,height:844});
    await menu.click();
    await page.setViewportSize({width:1024,height:844});
    await page.waitForFunction(()=>document.getElementById('btn-site-nav').getAttribute('aria-expanded')==='false');
    assert.ok(await panel.isHidden());
    assert.ok(await page.locator('#site-nav-inline a').first().evaluate(el=>el===document.activeElement));
    await page.locator('#btn-lang-toggle').click();
    assert.deepEqual(await page.locator('#landing-lang-menu button').allTextContents(),['简体中文','English']);
    await page.keyboard.press('Escape');
    await page.setViewportSize({width:390,height:844});
    await page.goto(origin+'/downloads?lang='+lang);
    const card=page.locator('#claude-desktop-download');
    await card.locator('summary').click();
    await card.waitFor();
    assert.deepEqual(await card.locator('a').evaluateAll(links=>links.map(a=>a.href)),downloads);
    assert.equal(await card.locator('code').innerText(),'brew install --cask claude');
    await page.getByRole('heading',{name:lang==='zh'?'Claude Code 命令行':'Claude Code CLI',exact:true}).waitFor();
    await menu.click();
    assert.equal(await panel.locator('a[data-i18n="nav.why"]').getAttribute('href'),'/#why');
    await page.mouse.click(4,100);
    assert.ok(await panel.isHidden());
    await menu.click();
    await page.locator('#btn-close-nav').click();
    assert.ok(await panel.isHidden());
    await menu.click();
    await Promise.all([page.waitForURL(/\/#why$/),panel.locator('a[data-i18n="nav.why"]').click()]);
    assert.ok(await page.locator('#why').isVisible());
  }
  if (values.screenshots) await mkdir(values.screenshots,{recursive:true});
  const capture = async (element,name) => {
    await page.locator('#page-preloader').waitFor({state:'hidden'});
    await page.evaluate(()=>document.fonts.ready);
    if (values.screenshots) await element.screenshot({path:resolve(values.screenshots,name+'.png'),animations:'disabled'});
  };
  const captureWindow = async (name) => {
    if (!values.screenshots) return;
    await page.locator('#page-preloader').waitFor({state:'hidden'});
    const iframe = page.locator('#desktop-example');
    await iframe.evaluate(el=>scrollTo({top:el.getBoundingClientRect().top+scrollY-96,behavior:'instant'}));
    await page.waitForFunction(()=>{
      for(let el=document.querySelector('#desktop-example');el;el=el.parentElement) {
        if(Number(getComputedStyle(el).opacity)<0.999) return false;
      }
      return true;
    });
    await page.frameLocator('#desktop-example').locator('body').evaluate(async body=>{
      await body.ownerDocument.fonts.ready;
      await Promise.all(body.ownerDocument.getAnimations().filter(a=>Number.isFinite(a.effect?.getTiming().iterations)).map(a=>a.finished.catch(()=>{})));
    });
    const box=await iframe.evaluate(async el=>{
      await new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)));
      const r=el.getBoundingClientRect();
      return {x:Math.round(r.left+scrollX),y:Math.round(r.top+scrollY),width:Math.floor(r.width),height:Math.floor(r.height)};
    });
    const client=await context.newCDPSession(page);
    try {
      const shot=await client.send('Page.captureScreenshot',{format:'png',clip:{...box,scale:1},captureBeyondViewport:true});
      await writeFile(resolve(values.screenshots,name+'.png'),Buffer.from(shot.data,'base64'));
    } finally { await client.detach(); }
  };
  for (const [width,height] of [[1024,768],[1080,800],[1180,800],[1280,800],[1440,900],[390,844]]) {
    await page.setViewportSize({width,height});
    for (member of [false,true]) {
      await page.goto(origin+'/?lang=zh');
      await page.waitForFunction(role=>document.documentElement.dataset.session===role,member?'member':'guest');
      await page.evaluate(()=>document.fonts.ready);
      await capture(page.locator('#site-header'),width+'-nav-'+(member?'member':'guest'));
      if ([1024,1080,1180,1440].includes(width)) await capture(page,width+'-home-'+(member?'member':'guest'));
    }
    if ([1024,1080,1180].includes(width)) continue; // These sizes cover the desktop header with a browser sidebar.
    await page.locator('#desktop').scrollIntoViewIfNeeded();
    const frame=page.frameLocator('#desktop-example');
    for (const name of ['Claude Code','Codex (CLI / Desktop)','WorkBuddy']) {
      await frame.getByRole('heading',{name,exact:true}).waitFor();
    }
    assert.equal(await frame.getByText('0600',{exact:true}).count(),3);
    assert.equal(await frame.locator('article').count(),3);
    const positions=await frame.locator('article').evaluateAll(a=>a.map(n=>{const r=n.getBoundingClientRect();return [r.x,r.y]}));
    assert.ok(positions[0][0]<positions[1][0] && positions[0][1]===positions[1][1] && positions[2][1]>positions[0][1]);
    const pathTops=await frame.locator('[data-config-path]').evaluateAll(nodes=>nodes.map(n=>n.getBoundingClientRect().top));
    assert.equal(pathTops.length,3);
    assert.ok(Math.abs(pathTops[0]-pathTops[1])<=1, 'Configuration paths are aligned at '+width);
    await captureWindow(width+'-tools');
    const renderedInPlace=await page.locator('#desktop-example').evaluate(iframe=>{
      const original=iframe.contentDocument;
      for(const [id,selector] of [['mock-btn-pro','[data-example-label]'],['mock-btn-simple','[data-config-path]'],['mock-btn-pro','[data-request]']]){
        document.getElementById(id).click();
        const panel=iframe.contentDocument.querySelector('main > div');
        if(original!==iframe.contentDocument || !panel?.querySelector(selector) || getComputedStyle(panel).opacity!=='1') return false;
      }
      return true;
    });
    assert.ok(renderedInPlace,'Both scenes render synchronously in the same document at '+width);
    await page.locator('#mock-btn-pro').click();
    const row=frame.locator('[data-request]');
    await row.getByText('¥0.00854400',{exact:true}).waitFor();
    for(const amount of ['¥0.00256000','¥0.00038400','¥0.00560000']) await row.getByText(amount,{exact:true}).waitFor();
    assert.equal(await frame.locator('[data-example-label]').innerText(),'示例数据');
    for(const label of ['¥128.40','冻结中','¥0.00']) await frame.getByText(label,{exact:true}).waitFor();
    await captureWindow(width+'-billing');
    await page.goto(origin+'/guide');
    assert.ok(await page.locator('article#tools li').count()>=4);
    assert.ok((await page.locator('#tools').innerText()).includes('重启 Codex'));
    assert.ok((await page.locator('#recovery').innerText()).includes('请妥善保管设备密钥和验证码'));
    const toc=page.locator('#guide-contents'), article=page.locator('#account');
    if(width>=1024) {
      const left=await toc.boundingBox(),right=await article.boundingBox();
      assert.ok(left.x+left.width<right.x && Math.abs(left.y-right.y)<20);
      assert.equal(await toc.evaluate(el=>getComputedStyle(el).position),'sticky');
    } else {
      await page.locator('#guide-select').selectOption('recovery');
      await page.waitForFunction(()=>location.hash==='#recovery');
      await page.locator('#guide-select').selectOption('account');
    }
    await page.evaluate(()=>scrollTo({top:0,behavior:'instant'}));
    await capture(page,width+'-guide');
    await page.goto(origin+'/downloads');
    const cols=await page.locator('#companion-tools').evaluate(e=>getComputedStyle(e).gridTemplateColumns.split(' ').length);
    assert.equal(cols,width>=1024?3:1);
    assert.equal(await page.locator('#companion-tools > article').count(),3);
    const primary=page.locator('#primary-download');
    assert.ok(['mac','win'].includes(await page.locator('#installer-os').inputValue()));
    assert.equal(await page.locator('#installer-os option[value=""]').count(),0);
    for(const pre of await page.locator('#companion-tools pre').all()) assert.deepEqual(await pre.evaluate(e=>[getComputedStyle(e).overflowX,getComputedStyle(e).whiteSpace]),['auto','pre']);
    assert.equal(await page.locator('#companion-tools a[href*="myqcloud.com"]').count(),0);
    await page.locator('#installer-os').selectOption('win');
    assert.ok(await primary.locator('[data-installer-os="win"]').isVisible());
    assert.ok(await primary.locator('[data-installer-os="mac"]').isHidden());
    assert.ok(await primary.locator('[data-installer-os="win"] a[data-package]').getAttribute('data-package').then(p=>p.endsWith('.exe')));
    await capture(page,width+'-downloads');
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  }
  // The fixture section below intentionally exercises rejected downloads. Collect console errors on the actual pages separately.
  const surfaceErrors=[];
  const recordError=msg=>{if(msg.type()==='error')surfaceErrors.push(msg.text());};
  page.on('console',recordError);
  for(const [lang,privacy,terms] of [['zh','隐私政策','服务条款'],['en','Privacy Policy','Terms of Service']]){
    for(const path of ['/','/guide','/downloads','/pricing']){
      await page.goto(origin+path+'?lang='+lang,{waitUntil:'networkidle'});
      assert.equal(await page.locator('#btn-open-privacy').innerText(),privacy);
      assert.equal(await page.locator('#btn-open-terms').innerText(),terms);
      if(path==='/'){
        assert.equal(await page.locator('[data-i18n="calc.perMonth"]').first().evaluate(e=>getComputedStyle(e).whiteSpace),'nowrap');
        assert.match(await page.locator('#why img[src$="architecture.svg"]').getAttribute('alt'),/WorkBuddy/);
      }
      if(path==='/pricing')assert.ok(await page.getByText(lang==='zh'?'规划参考':'Planned',{exact:true}).count()>=4);
    }
  }
  page.off('console',recordError);
  assert.deepEqual(surfaceErrors,[]);
  for(const [agent,expected] of [['Mozilla/5.0 (Windows NT 10.0; Win64; x64)','win'],['Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15)','mac'],['Mozilla/5.0 (iPhone; CPU iPhone OS 17_0)','mac'],['Mozilla/5.0 (X11; Linux x86_64)','mac']]){
    const ctx=await browser.newContext({userAgent:agent});
    await configure(ctx);
    const download=await ctx.newPage();
    await download.goto(origin+'/downloads');
    assert.equal(await download.locator('#installer-os').inputValue(),expected);
    await ctx.close();
  }
  for (const scale of [1.25,1.5]) {
    const size={width:Math.floor(1280/scale),height:Math.floor(800/scale)};
    const scaled=await browser.newContext({viewport:size,deviceScaleFactor:scale});
    await configure(scaled);
    const display=await scaled.newPage();
    for (member of [false,true]) {
      await display.goto(origin+'/?lang=zh');
      await display.waitForFunction(role=>document.documentElement.dataset.session===role,member?'member':'guest');
      assert.deepEqual(await display.evaluate(()=>[innerWidth,devicePixelRatio]),[size.width,scale]);
      await display.locator('#page-preloader').waitFor({state:'hidden'});
      await display.evaluate(()=>document.fonts.ready);
      assert.equal(await display.locator('#site-nav-inline a:visible').count(),size.width>=1024?5:0);
      assert.equal(await display.locator('#btn-site-nav').isHidden(),size.width>=1024);
      const fits=await display.locator('#site-header').evaluate(header=>{
        const items=[...header.querySelectorAll(':scope > div > a,#site-nav-inline a,button')].filter(el=>el.offsetWidth);
        const boxes=items.map(el=>el.getBoundingClientRect()).sort((a,b)=>a.x-b.x);
        return items.every(el=>getComputedStyle(el).whiteSpace==='nowrap') &&
          boxes.every((r,i)=>r.x>=0 && r.right<=innerWidth+1 && (!i || r.x>=boxes[i-1].right-1));
      });
      assert.ok(fits,'navigation at 1280 physical pixels and '+scale+' scale');
      if(values.screenshots) await display.locator('#site-header').screenshot({path:resolve(values.screenshots,'1280-scale-'+scale+'-'+(member?'member':'guest')+'.png'),scale:'device',animations:'disabled'});
    }
    await scaled.close();
  }
  await page.goto(origin+'/?lang=zh');
  await page.waitForFunction(()=>document.documentElement.dataset.session==='member');
  const dashboard='https://api.onebridge.site/dashboard';
  await page.route(dashboard,r=>r.fulfill({contentType:'text/html',body:'<main>Console</main>'}));
  await Promise.all([page.waitForURL(dashboard),page.locator('#btn-header-console').click()]);
  await page.unroute(dashboard);

  // Exercise the publication gate with local test responses. No fixture is uploaded.
  const filenames=['OneBridge-macOS-universal.dmg','OneBridge-windows-x64.exe'];
  const payload=Buffer.from('OneBridge download test');
  const hash=createHash('sha256').update(payload).digest('hex');
  const manifest=Object.fromEntries(filenames.map(name=>['/installers/'+name,{sha256:hash,bytes:payload.length}]));
  let mismatch=false;
  const publishedPage=await (await page.goto(origin+'/downloads')).body();
  const fixture=createServer(async(req,res)=>{
    const path=new URL(req.url,'http://localhost').pathname;
    if(path==='/downloads') {res.writeHead(200,{'Content-Type':'text/html; charset=utf-8'});return res.end(publishedPage);}
    if(path==='/installers/manifest.json'){res.writeHead(200,{'Content-Type':'application/json'});return res.end(JSON.stringify(manifest));}
    if(Object.hasOwn(manifest,path)){
      res.writeHead(200,{'Content-Type':'application/octet-stream','Content-Disposition':'attachment','Content-Length':String(payload.length+(mismatch?1:0))});
      return res.end(req.method==='HEAD'?undefined:payload);
    }
    if(values.dir && path.startsWith('/site-assets/')){
      const dir=resolve(values.dir),file=resolve(dir,'.'+path);
      if(file.startsWith(dir+sep)) try {
        const bytes=await readFile(file);res.writeHead(200,{'Content-Type':mime[extname(file)]||'application/octet-stream'});return res.end(bytes);
      }catch{}
    }
    if(path.startsWith('/site-assets/')||path==='/brand.svg'){res.writeHead(302,{Location:origin+path});return res.end();}
    res.writeHead(404);res.end();
  });
  await new Promise(resolve=>fixture.listen(0,'127.0.0.1',resolve));
  try {
  await page.goto('http://127.0.0.1:'+fixture.address().port+'/downloads');
  for(const [i,os] of ['mac','win'].entries()){
    await page.locator('#installer-os').selectOption(os);
    const link=page.locator('[data-installer-os="'+os+'"] a[data-package]');
    await link.waitFor({state:'visible'});
    const [file]=await Promise.all([page.waitForEvent('download'),link.click()]);
    assert.equal(file.suggestedFilename(),filenames[i]);
    assert.deepEqual(await readFile(await file.path()),payload);
  }
  const command=page.locator('#companion-tools [data-copy-command]').first();
  await command.click();
  assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),'brew install --cask claude-code');
  mismatch=true;
  const rejected=page.waitForResponse(r=>r.request().method()==='HEAD' && r.url().endsWith(filenames[1]));
  await page.reload();await rejected;
  assert.equal(await page.locator('[data-package][href]').count(),0);
  const fallback=page.locator('[data-installer-os]:visible [data-package-pending]');
  assert.ok(await fallback.isVisible());
  assert.deepEqual(await fallback.locator('a').evaluateAll(links=>links.map(a=>a.getAttribute('href'))),['https://api.onebridge.site/dashboard','/guide#tools']);
  } finally { fixture.closeAllConnections();await new Promise(resolve=>fixture.close(resolve)); }
  assert.deepEqual(errors,[]);
  console.log(JSON.stringify({layouts:checked,widths,languages:['zh','en'],roles:['guest','member'],scales:[1.25,1.5],signedPublicationFixtures:filenames.length,desktopDownloadLinks:downloads.length,pageErrors:errors.length,publicConsoleErrors:surfaceErrors.length}));
} finally { await browser.close(); }
