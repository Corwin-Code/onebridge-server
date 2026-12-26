import {buildWindow} from './build-window.mjs';
import {mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {consoleRegression} from './console-v3-test.mjs';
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
const browser = await chromium.launch({executablePath:values.browser,headless:true,args:values.dir?['--disable-background-networking','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']:[]});
const mobileWidths = [320,360,375,389,390,414,439,440,479,480,519,520];
const widths = [...mobileWidths,640,767,768,800,853,900,960,1023,1024,1025,1080,1152,1180,1260,1279,1280,1440];
const mime={'.html':'text/html','.css':'text/css','.js':'application/javascript','.woff2':'font/woff2','.svg':'image/svg+xml','.png':'image/png','.webp':'image/webp'};
let checked=0;
try {
  let member=false,publicModels=[];
  async function configure(context) {
    if (values.dir) {
      const dir=resolve(values.dir);
      await context.route('**/*',r=>new URL(r.request().url()).hostname==='127.0.0.1'?r.continue():r.abort());
      await context.route(origin+'/**',async route=>{
        const url=new URL(route.request().url());
        if(url.pathname==='/api/v1/public/models/events')
          return route.fulfill({contentType:'text/event-stream',body:'data: 1\\n\\n'});
        if(url.pathname==='/api/v1/public/models'){
          assert.equal(url.search,'');
          return route.fulfill({headers:{'cache-control':'no-cache',etag:'"models-1"'},json:{code:0,
            data:{currency:'CNY',per_tokens:1000000,catalog_version:1,items:publicModels}}});
        }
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
      body:"<script>onmessage=e=>{if(e.data==='onebridge-session-check')e.source.postMessage({type:'onebridge-session',authenticated:"+member+"},e.origin);else e.ports[0]?.postMessage({ok:true,data:e.data.method==='identity'?{email:'lin@example.com',username:'Lin'}:{messages:[]}})}</script>"}));
  }
  if(values.dir)await consoleRegression(browser,configure,origin);
  const context=await browser.newContext({permissions:['clipboard-read','clipboard-write']});
  await configure(context);
  const page=await context.newPage(), errors=[];
  page.on('pageerror',error=>errors.push(error.message));
  if (values.dir) {
    // Keep the pinned shared renderer under test without publishing its
    // obsolete demonstration shell on the public site.
    const native = await context.newPage();
    const standalone = await mkdtemp(resolve(tmpdir(),'onebridge-window-'));
    await buildWindow(standalone);
    await native.route(origin+'/site-assets/window/**', route => {
      const path = resolve(standalone, new URL(route.request().url()).pathname.slice('/site-assets/window/'.length));
      if (!path.startsWith(standalone + sep)) return route.abort();
      return route.fulfill({path,contentType:mime[extname(path)]});
    });
    native.on('pageerror', error => errors.push(error.message));
    await native.setViewportSize({width:1280,height:800});
    await native.goto(origin+'/site-assets/window/index.html');
    await native.locator('#d-login').waitFor();
    assert.equal(await native.locator('.preview-lights,#d-topup-pill').count(), 0);
    await native.evaluate(() => {
      const {port1,port2}=new MessageChannel();
      const items=Array.from({length:8},(_,i)=>({
        model_id:'fixture-'+i,display_name:'Fixture '+i,tools:['codex_cli'],
        input_price_cny:'1.00',cache_read_price_cny:'0.10',output_price_cny:'5.00'
      }));
      window.postMessage('onebridge-window',location.origin,[port2]);
      port1.postMessage({snapshot:{local:{},available:'125000000'},catalog:{items}});
    });
    await native.locator('#d-topup-pill').waitFor();
    assert.equal((await native.locator('#d-topup-pill').innerText()).trim(),'可用 ¥1.25');
    assert.doesNotMatch(await native.locator('body').innerText(),/待结算/);
    for (const width of [1280,375]) {
      await native.setViewportSize({width,height:800});
      const geometry=await native.evaluate(async()=>{
        await document.fonts.ready;
        const main=document.querySelector('main');
        const fixed=()=>['.window-toolbar','aside','aside nav','.window-account'].map(selector=>{
          const {x,y,width,height}=document.querySelector(selector).getBoundingClientRect();
          return [x,y,width,height];
        });
        main.scrollTop=0;
        const before=fixed();
        main.scrollTop=main.scrollHeight;
        return {before,after:fixed(),moved:main.scrollTop,outer:[document.documentElement.scrollWidth,document.documentElement.scrollHeight],overflow:main.scrollWidth-main.clientWidth};
      });
      assert.deepEqual(geometry.outer,[width,800]);
      assert.deepEqual(geometry.before,geometry.after);
      assert.ok(geometry.moved>0);
      assert.ok(geometry.overflow<=1,'native content overflow at '+width);
    }
    await native.close();
    await rm(standalone,{recursive:true});
  }
  async function checkLanguageMenu() {
    await page.locator('#btn-lang-toggle,#btn-lang').click();
    const dropdown = page.locator('#landing-lang-menu,#lang-menu');
    await dropdown.waitFor();
    assert.ok(await dropdown.evaluate(menu=>{
      const rect = menu.getBoundingClientRect();
      return rect.left >= 0 && rect.right <= document.documentElement.clientWidth;
    }), 'Language menu clipped at '+page.url());
    await page.keyboard.press('Escape');
    await dropdown.waitFor({state:'hidden'});
  }
  const menu=page.locator('#btn-site-nav'), panel=page.locator('#site-nav-menu');
  const destinations=page.locator('#site-nav-inline a:visible, #site-nav-destinations a:visible');
  for (const lang of ['zh','en']) {
    for (member of [false,true]) {
      await page.goto(origin+'/?lang='+lang);
      await page.waitForFunction(expected=>document.documentElement.dataset.session===expected, member?'member':'guest');
      await page.evaluate(()=>document.fonts.ready);
      for (const width of widths) {
        await page.setViewportSize({width,height:844});
        const measureHeader=()=>page.evaluate(()=>{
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
        const checkHeader=async state=>{
          const measurements=await measureHeader();
          assert.deepEqual(measurements,{inline:width>=1024?5:0,multiline:[],overflow:false},lang+' '+width+' '+(member?'member':'guest')+' '+state+' '+JSON.stringify(measurements));
        };
        await checkHeader('initial');
        if (!member && width<380) {
          // A pointer left over from the drawer can land on a different control after resizing.
          for (const selector of ['#btn-lang-toggle','#btn-header-signup']) {
            const button=page.locator(selector);
            await button.hover();
            await button.evaluate(async el=>{
              await Promise.all(el.getAnimations().filter(a=>a.transitionProperty==='transform').map(a=>a.finished));
            });
            await checkHeader('hover '+selector);
          }
        }
        const header=page.locator('#site-header');
        assert.equal(await header.locator('#btn-header-console').isVisible(),member);
        assert.equal(await header.locator('#btn-header-login').isVisible(),!member);
        assert.equal(await header.locator('#btn-header-signup').isVisible(),!member);
        assert.equal(await header.locator('#btn-status').count(),0);
        assert.deepEqual(await page.locator('#site-nav-inline a').evaluateAll(a=>a.map(x=>x.getAttribute('href'))),['#why','#desktop','#pricing','/guide','/downloads']);
        assert.equal(await header.locator('a[href$="#faq"]').count(),0);
        assert.equal(await page.locator('footer a[href="/pricing"]').count(),1);
        assert.ok(await header.locator('a,button').evaluateAll(items=>items.every(el=>el.classList.contains('whitespace-nowrap') && el.classList.contains('shrink-0'))));
        if (width===320) await checkLanguageMenu();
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
          assert.equal(await header.locator('#lang-toggle-label').innerText(),lang==='zh'?'简体中文':'English');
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
    // Check both sides of the brand and account breakpoints. Continue on
    // Downloads for the tool installation and guide navigation checks below.
    for (const path of ['/pricing','/privacy','/terms','/guide','/downloads']) {
      for (member of [false,true]) {
        await page.goto(origin+path+'?lang='+lang);
        const role = member ? 'member' : 'guest';
        await page.waitForFunction(expected=>document.documentElement.dataset.session===expected,role);
        await page.evaluate(()=>document.fonts.ready);
        for (const width of mobileWidths) {
          await page.setViewportSize({width,height:844});
          const layout = await page.locator('body > header').evaluate(header=>{
            const row = header.firstElementChild;
            const frame = row.getBoundingClientRect();
            const style = getComputedStyle(row);
            const visible = selector => Boolean(header.querySelector(selector)?.offsetWidth);
            const controls = [...header.querySelectorAll('a,button')].filter(el=>el.offsetWidth)
              .map(el=>el.getBoundingClientRect()).sort((a,b)=>a.left-b.left);
            return {
              overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
              fits: controls.every((r,i)=>r.left >= frame.left + parseFloat(style.paddingLeft) - 1 &&
                r.right <= frame.right - parseFloat(style.paddingRight) + 1 &&
                r.top >= frame.top && r.bottom <= frame.bottom && (!i || r.left >= controls[i-1].right - 1)),
              signup: visible('#btn-signup,#btn-header-signup'),
              login: visible('#btn-login,#btn-header-login'),
              account: visible('#btn-user-menu')
            };
          });
          assert.deepEqual(layout,{overflow:0,fits:true,signup:!member,login:!member,account:member},
            [path,lang,role,width,JSON.stringify(layout)].join(' '));
          if (width===320) await checkLanguageMenu();
          checked++;
        }
      }
    }
    await page.setViewportSize({width:390,height:844});
    assert.equal(await page.locator('#claude-desktop-download').count(),0);
    assert.equal(await page.locator('#tool-tabs button').count(),3);
    await page.locator('[data-select-tool="claude"]').click();
    assert.ok(await page.locator('#t-open-official').getAttribute('href').then(url => url.startsWith('https://')));
    const chapterLink = page.locator('#tool-panel a[href="/guide#claude-desktop"]');
    const downloadLink = page.locator('#tool-panel a[href="https://claude.com/download"]');
    assert.equal(await downloadLink.innerText(), lang === 'zh' ? '下载 Claude 桌面端' : 'Download Claude Desktop');
    assert.equal(await downloadLink.getAttribute('target'), '_blank');
    assert.ok(await chapterLink.isVisible());
    assert.ok(await chapterLink.evaluate(link => link.previousElementSibling?.href === 'https://claude.com/download'));
    await page.setViewportSize({width:1024,height:768});
    await page.evaluate(() => document.fonts.ready);
    assert.ok(await chapterLink.evaluate(link =>
      Math.abs(link.getBoundingClientRect().top - link.previousElementSibling.getBoundingClientRect().top) < 1
    ), 'The download and setup links share a row on a laptop');
    await page.setViewportSize({width:390,height:844});
    await Promise.all([page.waitForURL(/\/guide#claude-desktop$/),chapterLink.click()]);
    const desktopChapter = page.locator('article#claude-desktop');
    const chapterTitle = lang==='zh'?'5. 进阶：接入 Claude 桌面端（Developer Mode）':'5. Advanced: Claude Desktop (Developer Mode)';
    assert.equal(await desktopChapter.locator('h2').innerText(), chapterTitle);
    assert.equal(await page.locator('#toc-nav [aria-current="location"]').innerText(), chapterTitle);
    const guideDownload = desktopChapter.getByRole('link', {name: lang === 'zh' ? '下载 Claude 桌面端' : 'Download Claude Desktop', exact:true});
    assert.equal(await guideDownload.getAttribute('href'), 'https://claude.com/download');
    assert.equal(await guideDownload.getAttribute('target'), '_blank');
    assert.ok(await guideDownload.evaluate(link =>
      link.previousElementSibling?.matches('p.doc-prose') && link.nextElementSibling?.matches('ol')
    ), 'The official installer link precedes the configuration steps');
    assert.equal(await desktopChapter.locator('li').count(),3);
    const deviceKeys = desktopChapter.locator('ol li').nth(2).getByRole('link', {
      name: lang === 'zh' ? 'OneBridge 网页控制台' : 'OneBridge web console', exact: true
    });
    assert.equal(await deviceKeys.getAttribute('href'), 'https://api.onebridge.site/dashboard?tab=keys');
    assert.equal(await deviceKeys.getAttribute('target'), '_blank');
    assert.ok((await deviceKeys.getAttribute('rel')).split(' ').includes('noopener'));
    assert.match(await desktopChapter.locator('pre').innerText(),/API Key +: <[^>]+>/);
    for (const value of ['ANTHROPIC_BASE_URL','Apply Changes','claude_desktop_config.json','https://api.onebridge.site']) assert.ok((await desktopChapter.innerText()).includes(value));
    await page.goBack();
    await page.locator('[data-select-tool="codex"]').click();
    assert.equal(await downloadLink.count(),0);
    assert.equal(await chapterLink.count(),0);
    await page.locator('[data-select-tool="workbuddy"]').click();
    assert.equal(await downloadLink.count(),0);
    assert.equal(await chapterLink.count(),0);
    await page.locator('#btn-lang').click();
    assert.deepEqual(await page.locator('#lang-menu [data-lang] span:first-child').allTextContents(), ['简体中文','English']);
    await page.keyboard.press('Escape');
    assert.ok(await page.locator('#lang-menu').isHidden());
    assert.deepEqual(await page.locator('header nav a').evaluateAll(links=>links.map(a=>a.getAttribute('href'))), ['/#why','/#desktop','/#pricing','/guide','/downloads']);
  }
  if (values.screenshots) await mkdir(values.screenshots,{recursive:true});
  const capture = async (element,name) => {
    await page.locator('#page-preloader').waitFor({state:'hidden'});
    await page.evaluate(()=>document.fonts.ready);
    if (values.screenshots) await element.screenshot({path:resolve(values.screenshots,name+'.png'),animations:'disabled'});
  };
  publicModels=[{model_id:'code-example',display_name:'Code Example',family:'Example',tools:['codex_cli'],input_price_cny:'3.20',cache_read_price_cny:'0.16',output_price_cny:'16.00'}];
  for (const [width,height] of [[1024,768],[1080,800],[1180,800],[1280,800],[1440,900],[390,844]]) {
    await page.setViewportSize({width,height});
    for (member of [false,true]) {
      await page.goto(origin+'/?lang=zh');
      await page.waitForFunction(role=>document.documentElement.dataset.session===role,member?'member':'guest');
      await page.evaluate(()=>document.fonts.ready);
      await capture(page.locator('#site-header'),width+'-nav-'+(member?'member':'guest'));
      if ([1024,1080,1180,1440].includes(width)) await capture(page,width+'-home-'+(member?'member':'guest'));
    }
    if ([1280,1440].includes(width)) {
      await page.locator('#btn-user-menu').click();
      await page.locator('#member-name').filter({hasText:/^Lin$/}).waitFor();
      assert.equal(await page.locator('#member-email').textContent(),'lin@example.com');
      const dropdown=page.locator('#user-dropdown');
      assert.ok(await dropdown.evaluate(el=>{
        const css=getComputedStyle(el), width=el.clientWidth-parseFloat(css.paddingLeft)-parseFloat(css.paddingRight);
        const actions=[...el.querySelectorAll('button')];
        return actions.length===3 && actions.every(a=>a.offsetWidth===width && a.offsetHeight>=36);
      }));
      await capture(page,width+'-account');
      await page.keyboard.press('Escape');
      await page.locator('#user-dropdown').waitFor({state:'hidden'});
    }
    if ([1080,1280,1440,390].includes(width)) {
      const footer = page.locator('footer');
      assert.deepEqual(await footer.locator('[data-i18n="footer.g1"],[data-i18n="footer.g2"]').allTextContents(), ['产品与文档','合规与支持']);
      const aligned = await footer.evaluate(el => {
        const copy = el.querySelector('[data-i18n="footer.copy"]');
        const range = new Range();
        range.selectNodeContents(copy);
        const centers = [copy, ...el.querySelectorAll('#footer-copy-mail')].map(item => {
          const rect = item.getBoundingClientRect();
          return rect.y + rect.height / 2;
        });
        return centers.length === 2 && range.getClientRects().length === 1 && (innerWidth < 640 ? centers[1] > centers[0] : Math.abs(centers[0] - centers[1]) <= 1);
      });
      assert.ok(aligned, 'copyright and contact buttons at ' + width);
      await capture(footer, width+'-footer');
      assert.equal(await page.locator('#desktop iframe').count(),0);
      assert.equal(await page.locator('#desktop img[loading=lazy][width][height]').count(),10);
      await page.locator('#desktop').scrollIntoViewIfNeeded();
      await page.locator('[data-shot="tools-dark"]').click();
      await page.locator('[data-view="tools-dark"] img').evaluate(img=>img.decode());
      await page.locator('[data-shot="tools-light"]').click();
      for (const amount of ['¥25', '¥0']) {
        assert.ok(await page.locator('#pricing .tabular-nums').evaluateAll((nodes, expected) =>
          nodes.some(node => node.firstChild.textContent.trim() === expected), amount));
      }
    }
    if ([1024,1080,1180].includes(width)) continue;
    const flow=page.locator('#connection-flow');
    assert.ok(await flow.evaluate(el=>[...el.querySelectorAll('strong')].every(title=>{
      const range=new Range();range.selectNodeContents(title);
      const box=title.parentElement.getBoundingClientRect();
      return [...range.getClientRects()].every(line=>line.left>=box.left+8 && line.right<=box.right-8);
    })), 'Connection diagram labels fit at '+width);
    await page.locator('#desktop').scrollIntoViewIfNeeded();
    for (const [i, shots] of [['tools-light','tools-dark'],['commands','widget'],['diff','snapshots','doctor'],['skills','mcp','prompts']].entries()) {
      await page.locator('[data-scene="'+i+'"]').click();
      const scene=page.locator('#scene-'+i);
      const height=await scene.evaluate(el=>el.offsetHeight);
      for(const shot of shots) {
        await scene.locator('[data-shot="'+shot+'"]').click();
        const img=scene.locator('img:visible');
        await img.scrollIntoViewIfNeeded();
        assert.deepEqual(await img.evaluate(async el=>{
          await el.decode();
          return [el.naturalWidth,el.naturalHeight,el.width<=document.documentElement.clientWidth];
        }),shot==='widget'?[488,476,true]:[2560,1600,true]);
        assert.equal(await scene.evaluate(el=>el.offsetHeight),height,'switching screenshots keeps layout stable');
        await capture(scene,width+'-'+shot);
      }
    }
    const cost=page.locator('#monthly-cost');
    await cost.scrollIntoViewIfNeeded();
    assert.equal(await cost.locator('[data-scenario]').count(),3);
    for (const [idx, m, out, hit, plan] of [[0,3,.3,60,20],[1,12,1.2,75,100],[2,60,6,85,200]]) {
      await cost.locator('[data-scenario="'+idx+'"]').click();
      assert.equal(await cost.locator('[data-plan][aria-pressed=true]').getAttribute('data-plan'),String(plan));
      if(values.dir){
        const p=publicModels[0];
        const cached=m*hit/100;
        const total=(m-cached)*p.input_price_cny+cached*p.cache_read_price_cny+out*p.output_price_cny;
        assert.equal(await cost.locator('#res-ours').textContent(),'¥'+(total*.8).toFixed(2)+' – ¥'+(total*1.2).toFixed(2));
        assert.equal(await cost.locator('#res-saved').textContent(),'¥'+(cached*(p.input_price_cny-p.cache_read_price_cny)).toFixed(2));
      }
    }
    await cost.locator('summary').click();
    await cost.locator('#calc-c-slider').press('Home');
    if(values.dir)assert.equal(await cost.locator('#res-saved').textContent(),'¥0.00');
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1));
    await page.goto(origin+'/guide?lang=zh');
    if (width>=1024){
      await page.locator('#guide-open-chat').click();
      await page.locator('#chat-input').waitFor();
      await page.keyboard.press('Escape');
      assert.equal(await page.evaluate(()=>document.activeElement.id),'guide-open-chat');
    }
    assert.deepEqual(await page.locator('#doc-content article').evaluateAll(nodes=>nodes.map(n=>n.id)), ['quickstart','tools','billing','recovery','claude-desktop']);
    assert.ok((await page.locator('#tools').innerText()).includes('重启一次 Codex'));
    assert.ok((await page.locator('#recovery').innerText()).includes('妥善保管'));
    const toc=page.locator('main aside'), article=page.locator('article#quickstart');
    const left=await toc.boundingBox(),right=await article.boundingBox();
    if(width>=1024) {
      assert.ok(left.x+left.width<right.x && Math.abs(left.y-right.y)<2);
      assert.equal(await toc.evaluate(el=>getComputedStyle(el).position),'sticky');
    } else assert.ok(right.y>=left.y+left.height);
    await page.locator('[data-toc-id="recovery"]').click();
    await page.waitForFunction(()=>location.hash==='#recovery');
    await page.evaluate(()=>scrollTo({top:0,behavior:'instant'}));
    await capture(page,width+'-guide');
    await page.goto(origin+'/downloads');
    assert.equal(await page.locator('#tool-tabs > button').count(),3);
    assert.equal(await page.locator('#tool-tabs').evaluate(n=>getComputedStyle(n).gridTemplateColumns.split(' ').length),width>=640?3:1);
    const panel=page.locator('#app-download .claude-dark-card');
    assert.ok(await panel.evaluate(el=>{
      const box=el.getBoundingClientRect(), heading=el.querySelector('h3').getBoundingClientRect(), list=el.querySelector('ul').getBoundingClientRect();
      return Math.abs(list.top-heading.bottom-20)<1 && Math.abs(heading.top-box.top-(box.bottom-list.bottom))<2;
    }));
    for(const os of ['mac','win']){
      await page.locator('#os-'+os).click();
      assert.equal(await page.locator('#os-'+os).getAttribute('aria-pressed'),'true');
      for(const tool of ['claude','codex','workbuddy']){
        await page.locator('[data-select-tool="'+tool+'"]').click();
        assert.equal(await page.locator('#tool-panel code').count(),2);
        for(const code of await page.locator('#tool-panel code').all()){
          assert.ok(await code.evaluate(el=>{
            const css=getComputedStyle(el);
            return css.whiteSpace==='pre-wrap' && css.wordBreak==='break-all' &&
              el.scrollWidth<=el.clientWidth && el.scrollHeight<=el.clientHeight &&
              el.getBoundingClientRect().right+8<=el.nextElementSibling.getBoundingClientRect().left;
          }),tool+' command must fit beside the copy button at '+width);
        }
        if(values.dir && os==='mac' && tool==='claude'){
          const command=await page.locator('#tool-panel code').first().textContent();
          assert.equal(command,'npm install -g @anthropic-ai/claude-code --registry=https://registry.npmmirror.com');
          await page.evaluate(()=>{
            window.copiedCommands=[];
            Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async text=>window.copiedCommands.push(text)}});
          });
          const button=page.locator('[data-copy-idx="0"]');
          await button.click();
          await button.click();
          assert.deepEqual(await page.evaluate(()=>window.copiedCommands),[command,command]);
          assert.equal(await page.locator('#toast-container > div').count(),1);
          await page.evaluate(()=>{delete navigator.clipboard;delete window.copiedCommands;});
        }
        if(tool==='workbuddy')assert.equal(await page.locator('#t-open-official').getAttribute('href'),'https://www.workbuddy.cn/');
      }
    }
    await page.locator('[data-select-tool="claude"]').click();
    await capture(page,width+'-downloads');
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  }
  await page.setViewportSize({width:1280,height:800});
  publicModels=[];
  await page.goto(origin+'/?lang=zh',{waitUntil:'networkidle'});
  await page.evaluate(()=>document.fonts.ready);
  assert.equal(await page.locator('#top').evaluate(el=>el===document.body),true);
  for (const id of ['why','desktop','pricing','quickstart','faq']) {
    assert.equal(await page.locator('#'+id).evaluate(el=>getComputedStyle(el).scrollMarginTop),'80px');
  }
  await page.locator('#site-nav-inline a[href="#pricing"]').click();
  await page.waitForFunction(()=>Math.abs(document.querySelector('#pricing').getBoundingClientRect().top-80)<2);
  await page.locator('#site-header a[aria-label=OneBridge]').click();
  await page.waitForFunction(()=>scrollY===0 && location.hash==='#top');
  assert.ok(await page.locator('[data-i18n="hero.badge"]').evaluate(b=>
    b.parentElement.getBoundingClientRect().top > document.querySelector('#site-header').getBoundingClientRect().bottom));

  // The fixture section below intentionally exercises rejected downloads. Collect console errors on the actual pages separately.
  const surfaceErrors=[];
  const recordError=msg=>{if(msg.type()==='error')surfaceErrors.push(msg.text());};
  page.on('console',recordError);
  for(const [lang,privacy,terms] of [['zh','隐私政策','服务条款'],['en','Privacy Policy','Terms of Service']]){
    for(const path of ['/','/guide','/downloads','/pricing','/privacy','/terms']){
      await page.goto(origin+path+'?lang='+lang,{waitUntil:'networkidle'});
      assert.equal(await page.locator('#btn-open-privacy').innerText(),privacy);
      assert.equal(await page.locator('#btn-open-terms').innerText(),terms);
      const legal = path === '/privacy' || path === '/terms';
      assert.equal(await page.locator('a[href="mailto:superagi.ai@gmail.com"]').count(),legal ? 2 : 1);
      assert.equal(await page.locator('#legal-open-chat').count(),0);
      if(legal){
        const contact = page.locator('main article:last-child a');
        assert.equal(await contact.getAttribute('href'),'mailto:superagi.ai@gmail.com');
        assert.equal(await contact.evaluate(a=>getComputedStyle(a).color),'rgb(15, 118, 110)');
        assert.equal(await page.locator('header a[aria-label=OneBridge]').getAttribute('href'),'/#top');
      }
      const footerStyles=await page.locator('#btn-open-privacy,#btn-open-terms,#footer-open-chat').evaluateAll(nodes=>
        nodes.map(n=>[getComputedStyle(n).color,getComputedStyle(n).fontWeight]));
      assert.deepEqual(footerStyles,[footerStyles[0],footerStyles[0],footerStyles[0]]);
      assert.equal(await page.locator('#footer-copy-mail').getAttribute('href'),'mailto:superagi.ai@gmail.com');
      const opener={'/':'#btn-cta-support','/guide':'#guide-open-chat'}[path];
      if(opener && (path!=='/guide' || await page.locator(opener).isVisible())){
        await page.locator(opener).click();
        await page.locator('#chat-input').waitFor();
        await page.keyboard.press('Escape');
        assert.ok(await page.locator('#chat-drawer').isHidden());
      }
      await page.evaluate(()=>scrollTo({top:document.body.scrollHeight,behavior:'instant'}));
      await page.locator('#chat-fab').waitFor({state:'hidden'});
      await page.locator('#footer-open-chat').click();
      await page.locator('#chat-input').waitFor();
      assert.equal(await page.locator('#chat-drawer a[href^="mailto:"]').count(),0);
      assert.doesNotMatch(await page.locator('footer').innerText(),/¥25|¥200/);
      assert.doesNotMatch(await page.locator('#chat-drawer').innerText(),/@/);
      const support = page.locator('#chat-drawer [data-portal-copy=supportLabel]');
      assert.equal(await support.innerText(), lang==='en'?'Official Support · Typically replies in minutes':'官方技术支持 · 通常几分钟内回复');
      assert.ok(await support.evaluate(a=>a.getBoundingClientRect().right+10 <= document.querySelector('#chat-close').getBoundingClientRect().left));
      await page.locator('#chat-close').click();
      await page.evaluate(()=>scrollTo({top:0,behavior:'instant'}));
      await page.waitForFunction(()=>document.querySelector('footer').getBoundingClientRect().top<=innerHeight || !document.querySelector('#chat-fab').inert);
      if(path==='/'){
        assert.ok(await page.locator('.ob-result').evaluate(el=>el.scrollWidth<=el.clientWidth));
        assert.equal(await page.locator('#monthly-cost h3').last().innerText(),lang==='zh'?'对比官方月付订阅':'Compare a monthly subscription');
        assert.equal(await page.locator('#connection-flow strong').first().textContent(),'Claude Code · Codex · WorkBuddy');
        assert.equal(await page.locator('[data-i18n="why.gateway"]').innerText(),lang==='zh'?'OneBridge 智能网关':'OneBridge smart gateway');
      }
      if (path === '/privacy' || path === '/terms') {
        const english = lang === 'en';
        const main = page.locator('main');
        assert.equal(await main.locator('h1').innerText(), path === '/privacy' ? privacy : terms);
        assert.equal(await main.locator('time').innerText(), english ? 'Updated December 26, 2026' : '更新于 2026 年 12 月 26 日');
        assert.match(await main.innerText(), /superagi\.ai@gmail\.com/);
        assert.ok((await main.innerText()).includes(english ? 'California, United States' : '美国加利福尼亚州'));
        assert.equal(await main.locator('section').evaluate(el => getComputedStyle(el).paddingTop), '32px');
        if (english) assert.doesNotMatch(await page.locator('body').innerText(), /\p{Script=Han}/u);
        const viewport = page.viewportSize();
        await page.setViewportSize({width:390, height:844});
        await page.locator('#chat-fab').waitFor({state:'visible'});
        const clearance = await page.evaluate(() => {
          const edge = document.querySelector('#chat-fab').getBoundingClientRect().left;
          return Math.min(...Array.from(document.querySelectorAll('main article,main header'), el => edge - el.getBoundingClientRect().right));
        });
        assert.ok(clearance >= 8, 'Support must not cover legal text');
        await page.setViewportSize(viewport);
      }
      if(path==='/pricing'&&values.dir){
        await page.getByText(lang==='en'?'Selected models coming soon':'精选模型接入中',{exact:true}).waitFor();
        assert.equal(await page.locator('#pricing-tbody tr,[data-filter]').count(),0);
        assert.equal(await page.locator('#rules article').count(),3);
        publicModels=[{model_id:'deepseek-example',display_name:'deepseek-example',family:'DeepSeek',tools:['workbuddy'],input_price_cny:'1.00',cache_read_price_cny:'0.00',cache_write_price_cny:'1.25',output_price_cny:'2.00'}];
        await page.reload();
        await page.locator('[data-filter="DeepSeek"]').waitFor();
        assert.deepEqual(await page.locator('#pricing-tbody tr td:first-child').allInnerTexts(),['deepseek-example']);
        assert.equal(await page.locator('[data-filter=Grok]').count(),0);
        assert.equal(await page.locator('#pricing-tbody').getByText('¥0.00',{exact:true}).count(),1);
        assert.deepEqual(await page.locator('#pricing-tbody tr td:nth-child(n+3):nth-child(-n+6)').allInnerTexts(),['¥1.00','¥0.00','¥1.25','¥2.00']);
        assert.equal(await page.locator('#pricing-tbody .price-note').count(),0);
        // A model billed after use lists what the four columns cannot hold under its row.
        publicModels=[{model_id:'claude-example',display_name:'claude-example',family:'Claude',tools:['claude_code'],
          input_price_cny:'0.33',cache_read_price_cny:'0.033',cache_write_price_cny:'0.4125',output_price_cny:'1.65',
          cache_write_price_cny_by_ttl:{'5m':'0.4125','1h':'0.66'},
          price_bands:[{max_context_tokens_inclusive:200000,input_price_cny:'0.33',cache_read_price_cny:'0.033',output_price_cny:'1.65',cache_write_price_cny_by_ttl:{'5m':'0.4125','1h':'0.66'}},
            {max_context_tokens_inclusive:null,input_price_cny:'0.66',cache_read_price_cny:'0.066',output_price_cny:'2.475',cache_write_price_cny_by_ttl:{'5m':'0.825','1h':'1.32'}}],
          time_prices:{timezone:'Asia/Shanghai',weekdays_only:true,periods:[{start:'09:00',end:'12:00',price_factor:'2'},{start:'14:00',end:'18:00',price_factor:'1.5'}]}}];
        await page.reload();
        await page.locator('[data-filter="Claude"]').waitFor();
        assert.deepEqual(await page.locator('#pricing-tbody tr:not(.price-note) td:nth-child(n+3):nth-child(-n+6)').allInnerTexts(),['¥0.33','¥0.033','¥0.4125','¥1.65']);
        assert.deepEqual(await page.locator('#pricing-tbody tr.price-note p').allInnerTexts(),lang==='en'?['Cache writes: 1 hour ¥0.66',
          'Requests with more than 200K input tokens: input ¥0.66 · cache read ¥0.066 · cache write ¥0.825 (1 hour ¥1.32) · output ¥2.475',
          'Weekdays 09:00–12:00 at 2× the listed prices, 14:00–18:00 at 1.5× the listed prices (Beijing time)']:['缓存写入：保留 1 小时 ¥0.66',
          '输入超过 200K Token 的请求：输入 ¥0.66 · 缓存读取 ¥0.066 · 缓存写入 ¥0.825（保留 1 小时 ¥1.32） · 输出 ¥2.475',
          '工作日 09:00–12:00 按表中价格的 2 倍计费，14:00–18:00 按表中价格的 1.5 倍计费（北京时间）']);
        assert.equal(await page.locator('#pricing-tbody tr.price-note td').getAttribute('colspan'),'7');
        assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),'price notes overflow');
        // A Responses model keeps a cache for thirty minutes or twelve hours.
        publicModels=[{model_id:'gpt-example',display_name:'gpt-example',family:'GPT',tools:['codex_cli'],
          input_price_cny:'1.00',cache_read_price_cny:'0.10',cache_write_price_cny:'1.25',output_price_cny:'4.00',
          cache_write_price_cny_by_ttl:{'30m':'1.25','12h':'2.00'},
          price_bands:[{max_context_tokens_inclusive:272000,input_price_cny:'1.00',cache_read_price_cny:'0.10',output_price_cny:'4.00',cache_write_price_cny_by_ttl:{'30m':'1.25','12h':'2.00'}},
            {max_context_tokens_inclusive:null,input_price_cny:'2.00',cache_read_price_cny:'0.20',output_price_cny:'6.00',cache_write_price_cny_by_ttl:{'30m':'2.50'}}]}];
        await page.reload();
        await page.locator('[data-filter="GPT"]').waitFor();
        assert.deepEqual(await page.locator('#pricing-tbody tr:not(.price-note) td:nth-child(n+3):nth-child(-n+6)').allInnerTexts(),['¥1.00','¥0.10','¥1.25','¥4.00']);
        assert.deepEqual(await page.locator('#pricing-tbody tr.price-note p').allInnerTexts(),lang==='en'?['Cache writes: 12 hours ¥2.00',
          'Requests with more than 272K input tokens: input ¥2.00 · cache read ¥0.20 · cache write ¥2.50 · output ¥6.00']:['缓存写入：保留 12 小时 ¥2.00',
          '输入超过 272K Token 的请求：输入 ¥2.00 · 缓存读取 ¥0.20 · 缓存写入 ¥2.50 · 输出 ¥6.00']);
        publicModels=[];
      }
      if(path==='/pricing'){assert.equal(await page.locator('#pricing-tbody').count(),1);assert.equal(await page.locator('table.table-fixed th').count(),7);assert.equal(await page.locator('footer a[href*="github.com"]').count(),0);}
    }
  }
  page.off('console',recordError);
  assert.deepEqual(surfaceErrors,[]);
  for(const [agent,expected] of [['Mozilla/5.0 (Windows NT 10.0; Win64; x64)','win'],['Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15)','mac'],['Mozilla/5.0 (iPhone; CPU iPhone OS 17_0)','mac'],['Mozilla/5.0 (X11; Linux x86_64)','mac']]){
    const ctx=await browser.newContext({userAgent:agent});
    await configure(ctx);
    const download=await ctx.newPage();
    await download.goto(origin+'/downloads');
    assert.equal(await download.locator('#os-'+expected).getAttribute('aria-pressed'),'true');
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
    await page.locator('#os-'+os).click();
    const link=page.locator('#active-installer');
    await link.waitFor({state:'visible'});
    assert.equal(await page.locator('#dl-file-meta').innerText(), 'v1.0.0 · '+filenames[i]);
    const [file]=await Promise.all([page.waitForEvent('download'),link.click()]);
    assert.equal(file.suggestedFilename(),filenames[i]);
    assert.deepEqual(await readFile(await file.path()),payload);
  }
  const command=page.locator('#tool-panel [data-copy-idx]').first();
  await command.click();
  assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),await page.locator('#tool-panel code').first().innerText());
  mismatch=true;
  const rejected=page.waitForResponse(r=>r.request().method()==='HEAD' && r.url().endsWith(filenames[1]));
  await page.reload();await rejected;
  assert.equal(await page.locator('#active-installer[href]').count(),0);
  assert.match(await page.locator('#dl-file-meta').innerText(), /^v1\.0\.0 · .*?(公证|prepared)/);
  assert.deepEqual(await page.locator('#app-download a:visible').evaluateAll(links=>links.map(a=>a.getAttribute('href'))),['#tools-install','https://api.onebridge.site/dashboard']);
  } finally { fixture.closeAllConnections();await new Promise(resolve=>fixture.close(resolve)); }
  assert.deepEqual(errors,[]);
  console.log(JSON.stringify({layouts:checked,widths,languages:['zh','en'],roles:['guest','member'],scales:[1.25,1.5],signedPublicationFixtures:filenames.length,companionToolTabs:3,pageErrors:errors.length,publicConsoleErrors:surfaceErrors.length}));
} finally { await browser.close(); }
