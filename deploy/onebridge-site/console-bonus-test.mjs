import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright-core';

// Called by TestOperatorTopupBonusBrowser with a loopback-only server and a
// disposable PostgreSQL schema. The top-up bonus API is not mocked.
const origin = new URL(process.argv[2]).origin;
assert.match(origin,/^http:\/\/127\.0\.0\.1:\d+$/);
const output = process.env.ONEBRIDGE_E2E_EVIDENCE;
if (output) await mkdir(output,{recursive:true});
const person = {id:1,role:'admin',username:'Operator',email:'operator@example.invalid',status:'active',onebridge_managed:true};
const shell = new Map(Object.entries({
  '/api/v1/auth/me':person,
  '/api/v1/settings/public':{site_name:'OneBridge',subscription_enabled:false,custom_menu_items:[]},
  '/api/v1/client/account/profile':{nickname:'Operator',bindings:[]},
  '/api/v1/client/account/balance-alert':{enabled:false,threshold_fen:0},
  '/api/v1/admin/onebridge/operations':{daily:[],models:[]}
}));
const browser = await chromium.launch({
  headless:true,
  executablePath:process.env.ONEBRIDGE_E2E_BROWSER || undefined,
  args:['--disable-background-networking','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']
});
const context = await browser.newContext({viewport:{width:1440,height:900},locale:'zh-CN',serviceWorkers:'block',colorScheme:'light'});
const page = await context.newPage();
page.setDefaultTimeout(15000);
const errors=[], requests=[], external=[];
page.on('pageerror',err=>errors.push(err.message));
page.on('console',msg=>{if (msg.type()==='error') errors.push(msg.text());});
page.on('response',res=>{if (res.status()>=400) errors.push(res.status()+' '+new URL(res.url()).pathname);});
page.on('dialog',async d=>{errors.push('native dialog');await d.dismiss();});
await context.addInitScript(user=>{
  localStorage.setItem('auth_user',JSON.stringify(user));
  localStorage.setItem('auth_token','offline-operator');
  localStorage.setItem('onebridge.console.lang','zh');
},person);
await context.route('**/*',async route=>{
  const req=route.request(), url=new URL(req.url());
  if (url.origin!==origin) {
    // The shared site session frame has no role in the admin console.
    if (url.pathname==='/session-status.html')
      return route.fulfill({contentType:'text/html',body:'<script>onmessage=e=>e.source.postMessage({type:"onebridge-session",authenticated:false},e.origin)</script>'});
    external.push(url.pathname);
    return route.abort();
  }
  if (url.pathname==='/setup/status') return route.fulfill({json:{code:0,data:{needs_setup:false}}});
  if (shell.has(url.pathname)) return route.fulfill({json:{code:0,data:shell.get(url.pathname)}});
  if (url.pathname.startsWith('/api/')) requests.push(req.method()+' '+url.pathname);
  return route.continue();
});

const f = page.frameLocator('iframe[title=OneBridge]').first();
const row = n => '#bonus-tbody tr:nth-child('+n+') ';
const save = f.locator('#bonus-save');
const shown = () => f.locator('#bonus-tbody input').evaluateAll(inputs=>inputs.map(i=>i.value));
async function open() {
  await f.locator('[data-a-tab=codes]').click();
  await f.locator('#tab-code-bonus').click();
  await f.locator(row(6)+'input').waitFor();
}
// The first click asks; the second one saves.
async function confirm() {
  await save.click();
  assert.equal(await save.innerText(),'确认保存');
  await save.click();
}
try {
  await page.goto(origin+'/admin/dashboard');
  await open();
  assert.deepEqual(await shown(),['0','0','0','0','0','0']);
  await f.locator('#bonus-all-input').fill('10');
  await f.locator('#bonus-all-apply').click();
  await confirm();
  // A row is drawn again from what the server stored.
  await f.locator(row(6)+'input[value="10"]').waitFor();
  assert.deepEqual(await f.locator(row(3)+'td:nth-child(n+3)').allInnerTexts(),['¥10.00','¥110.00']);
  if (output) await page.screenshot({path:join(output,'bonus-saved.png'),animations:'disabled'});
  await page.reload();
  await open();
  assert.deepEqual(await shown(),['10','10','10','10','10','10']);
  await f.locator(row(1)+'input').fill('0');
  await confirm();
  await f.locator(row(1)+'input[value="0"]').waitFor();
  assert.deepEqual(await f.locator(row(1)+'td:nth-child(n+3)').allInnerTexts(),['¥0.00','¥25.00']);
  assert.deepEqual(requests.filter(v=>v.endsWith('/topup-offers')),
    ['GET','PUT','GET','PUT'].map(m=>m+' /api/admin/commerce/topup-offers'));
  assert.deepEqual(errors,[]);
  assert.deepEqual(external,[]);
  console.log(JSON.stringify({saves:2,errors:errors.length,external:external.length}));
} catch (err) {
  if (output) await page.screenshot({path:join(output,'bonus-failure.png')}).catch(()=>{});
  console.error({errors,external,requests:requests.slice(-12),url:page.url()});
  throw err;
} finally {
  await browser.close();
}
