import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { extname, resolve, sep } from 'node:path';
import { parseArgs } from 'node:util';
import { chromium } from 'playwright-core';

const { values } = parseArgs({options:{dir:{type:'string'},target:{type:'string'},browser:{type:'string'}}});
if (Boolean(values.dir) === Boolean(values.target)) throw new Error('Supply either --dir or --target');
const origin = values.target ? new URL(values.target).origin : 'https://onebridge.site';
const browser = await chromium.launch({executablePath:values.browser,headless:true});
const widths = [320,360,375,389,390,414,640,767,768,900,1024,1279,1280,1440];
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
  const context=await browser.newContext();
  if (values.dir) {
    const dir=resolve(values.dir);
    await context.route(origin+'/**',async route=>{
      const url=new URL(route.request().url());
      const filename=url.pathname==='/' || url.pathname==='/downloads'
        ? (url.pathname==='/'?'index':'downloads')+(url.searchParams.get('lang')==='en'?'.en':'')+'.html'
        : url.pathname.slice(1);
      const file=resolve(dir,filename);
      if (!file.startsWith(dir+sep)) return route.abort();
      try { await route.fulfill({body:await readFile(file),contentType:mime[extname(file)] || 'application/octet-stream'}); }
      catch { await route.fulfill({status:404}); }
    });
  }
  let member=false;
  await context.route('https://api.onebridge.site/session-status.html',r=>r.fulfill({contentType:'text/html',
    body:"<script>onmessage=e=>e.source.postMessage({type:'onebridge-session',authenticated:"+member+"},e.origin)</script>"}));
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
        assert.deepEqual(measurements,{inline:width>=1280?6:width>=768?2:0,multiline:[],overflow:false},lang+' '+width+' '+(member?'member':'guest')+' '+JSON.stringify(measurements));
        if (width<1280) {
          await menu.click();
          assert.equal(await menu.getAttribute('aria-expanded'),'true');
          assert.equal(await destinations.count(),6);
          assert.equal(new Set(await destinations.evaluateAll(links=>links.map(a=>a.getAttribute('href')))).size,6);
          const rect=await panel.boundingBox();
          assert.ok(rect && rect.x>=0 && rect.x+rect.width<=width,'menu within viewport');
          const signup=page.locator('#btn-header-signup:visible, #site-nav-menu a[href$="/register"]:visible');
          const signin=page.locator('#btn-header-login:visible, #site-nav-menu a[href$="/login"]:visible');
          assert.equal(await signup.count(),member?0:1);
          assert.equal(await signin.count(),member?0:1);
          await page.keyboard.press('Escape');
          assert.equal(await menu.getAttribute('aria-expanded'),'false');
          assert.ok(await menu.evaluate(b=>b===document.activeElement));
        } else {
          assert.ok(await menu.isHidden());
          assert.equal(await destinations.count(),6);
        }
        checked++;
      }
    }
    await page.setViewportSize({width:390,height:844});
    await page.goto(origin+'/downloads?lang='+lang);
    const card=page.locator('article').filter({has:page.getByRole('heading',{name:lang==='zh'?'Claude 桌面端':'Claude Desktop',exact:true})});
    await card.waitFor();
    assert.deepEqual(await card.locator('a').evaluateAll(links=>links.map(a=>a.href)),downloads);
    assert.equal(await card.locator('code').innerText(),'brew install --cask claude');
    await page.getByRole('heading',{name:lang==='zh'?'Claude Code 命令行':'Claude Code CLI',exact:true}).waitFor();
    await menu.click();
    assert.equal(await panel.locator('a[data-i18n="nav.why"]').getAttribute('href'),'/#why');
    await page.locator('main h1').click();
    assert.ok(await panel.isHidden());
  }
  assert.deepEqual(errors,[]);
  console.log(JSON.stringify({layouts:checked,widths,languages:['zh','en'],roles:['guest','member'],desktopDownloadLinks:downloads.length,pageErrors:errors.length}));
} finally { await browser.close(); }
