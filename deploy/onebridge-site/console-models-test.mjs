import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { join } from 'node:path';
import { openSurfaces } from './catalog-sync-test.mjs';
import { chromium } from 'playwright-core';

// Called by TestOperatorModelsBrowser with a loopback-only server and a
// disposable PostgreSQL schema. No catalog, routing or pricing API is mocked.
const origin = new URL(process.argv[2]).origin;
assert.match(origin,/^http:\/\/127\.0\.0\.1:\d+$/);
const width = Number(process.argv[3]), height = width===1440 ? 900 : 800;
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
const context = await browser.newContext({viewport:{width,height},locale:'zh-CN',serviceWorkers:'block',colorScheme:'light'});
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
const at = sel => f.locator(sel);
const click = sel => at(sel).click();
const fill = (sel,value) => at(sel).fill(value);
const model = '#admin-pricing-tbody tr[data-model="example-pro"]';
const field = name => '#model-form [name="'+name+'"]';
const route = i => '#model-routes .mc-route:nth-child('+i+')';
const api = async () => {
  const result = await context.request.get(origin+'/api/v1/public/models');
  assert.equal(result.status(),200);
  return (await result.json()).data;
};
async function openCatalog(reload=false) {
  if (reload) await page.reload();
  else await page.goto(origin+'/admin/dashboard');
  await click('[data-a-tab=prices]');
  await at('#model-add:enabled').waitFor();
}
async function check(name) {
  await at('#managed-content').evaluate(el=>el.ownerDocument.fonts.ready.then(()=>true));
  const overflow=await at('#view-admin-pricing').evaluate(root=>{
    const doc=root.ownerDocument;
    const nodes=[doc.documentElement,doc.body,root,...root.querySelectorAll('#catalog-list,table,dialog[open],#model-scroll,fieldset,.mc-route,.mc-route-fields,.mc-money-grid')];
    return nodes.filter(n=>n.clientWidth && n.scrollWidth>n.clientWidth+1).map(n=>[n.id||n.className,n.scrollWidth,n.clientWidth]);
  });
  assert.deepEqual(overflow,[],name+' inner overflow');
  const padded = await at('#model-editor[open] .mc-money-grid input').evaluateAll(inputs =>
    inputs.every(input=>parseFloat(getComputedStyle(input).paddingLeft)>=24));
  assert.ok(padded,'Currency symbols need space before the amount');
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  assert.equal(await at('#view-admin-pricing select,#view-admin-pricing input[type=checkbox],#view-admin-pricing input[type=number]').count(),0);
  assert.doesNotMatch(await at('#view-admin-pricing').textContent(),/参考价|预告|50 条|上游均价|发布至官网/);
  if (output) await page.screenshot({path:join(output,width+'-'+name+'.png'),animations:'disabled'});
}
async function expectText(sel,value) {
  await at(sel).filter({hasText:new RegExp('^'+value+'$')}).waitFor();
}
async function addGroup(index,id,costs) {
  await click('#route-add');
  const row=route(index);
  await click(row+' [aria-haspopup=listbox]');
  await click(row+' [role=option][data-group="'+id+'"]');
  await fill(row+' [name=upstream_model]','mapped-'+id);
  assert.equal(await at(row+' [name=priority]').inputValue(),String(index));
  for (const [i,key] of ['input','cache_read','output'].entries()) await fill(row+' [name='+key+'_per_million]',costs[i]);
}
async function identity(display) {
  await click('#model-add');
  await fill('#model-id','example-pro');
  await fill('#model-name',display);
  await fill('#model-family','Example');
  await fill('#model-sort','2');
  await click('[data-tool=codex_cli]');
  await click('[data-tool=workbuddy]');
}
async function save() {
  await click('#model-save');
  await at('#model-editor').waitFor({state:'hidden'});
  await at('#model-add:enabled').waitFor();
}
async function publish(n) {
  await click('#model-publish:enabled');
  await expectText('#catalog-version','v'+n);
  await expectText('#catalog-pending','0');
}
let surfaces;
try {
  if(process.env.ONEBRIDGE_E2E_DESKTOP) surfaces=await openSurfaces(browser,origin,width,height,output);
  await openCatalog();
  await surfaces?.check(0);
  await check('empty');
  await expectText('#catalog-version','v0');
  assert.equal((await api()).items.length,0);
  await identity('Example Pro');
  await at('#model-id').focus();
  await at('#model-id').evaluate(async el=>{await Promise.all(el.getAnimations().map(a=>a.finished));});
  assert.match(await at('#model-id').evaluate(el=>getComputedStyle(el).boxShadow),/0\.14/);
  await check('editor');
  await click('#model-listed');
  assert.equal(await at('#model-listed').getAttribute('aria-checked'),'false');
  assert.match(await at('#editor-error').textContent(),/至少一个/);
  await addGroup(1,1,['2.01','0.10','8.55']);
  await addGroup(2,2,['2.50','0.08','9.00']);
  await click(route(2)+' [role=switch]');
  assert.equal(await at(route(2)+' [role=switch]').getAttribute('aria-checked'),'false');
  await click(route(2)+' [role=switch]');
  await check('routes');
  await click('[data-step="-1"]');
  await click('[data-step="-1"]');
  assert.ok(await at('[data-step="-1"]').isDisabled());
  await click('#model-calculate');
  assert.equal(await at(field('input_price_cny')).inputValue(),'3.22');
  await click('[data-step="1"]');
  await click('[data-step="1"]');
  await click('#model-calculate');
  assert.equal(await at(field('input_price_cny')).inputValue(),'3.62');
  assert.equal(await at(field('output_price_cny')).inputValue(),'15.39');
  await click('[data-basis=highest]');
  await click('[data-step="1"]');
  await click('[data-step="1"]');
  await click('#model-calculate');
  assert.equal(await at(field('input_price_cny')).inputValue(),'5.00');
  assert.equal(await at(field('cache_read_price_cny')).inputValue(),'0.20');
  assert.equal(await at(field('output_price_cny')).inputValue(),'18.00');
  assert.ok(await at('[data-step="1"]').isDisabled());
  await fill(field('output_price_cny'),'17.50');
  await click('#model-listed');
  assert.equal(await at('#model-listed').getAttribute('aria-checked'),'true');
  // The cache write price has no default. A blank one stops the save.
  assert.equal(await at(field('cache_write_price_cny')).inputValue(),'');
  await click('#model-save');
  assert.match(await at('#editor-error').textContent(),/缓存写入单价/);
  assert.equal(requests.filter(v=>v==='POST /api/admin/models').length,0);
  await fill(field('cache_write_price_cny'),'6.25');
  await fill(route(2)+' [name=priority]','1');
  await click('#model-save');
  assert.match(await at('#editor-error').textContent(),/不能重复/);
  await fill(route(2)+' [name=priority]','2');
  await save();
  await expectText('#catalog-pending','1');
  await expectText('#catalog-live','0');
  assert.deepEqual((await api()).items,[]);
  await openCatalog(true);
  await expectText('#catalog-pending','1');
  await check('pending');
  await publish(1);
  await expectText('#catalog-live','1');
  await click('[data-pfilter=published]');
  await fill('#price-search-input','not-present');
  assert.equal(await at(model).count(),0);
  await fill('#price-search-input','pro');
  assert.match(await at(model).innerText(),/主力 #1/);
  assert.match(await at(model).innerText(),/备用 #2/);
  assert.match(await at(model).innerText(),/¥17\.50/);
  await check('published');
  await surfaces?.check(1,'5.00','0.20','17.50');
  const publicModel=(await api()).items[0];
  assert.equal(publicModel.output_price_cny,'17.50');
  assert.equal(publicModel.cache_read_price_cny,'0.20');
  assert.equal(publicModel.cache_write_price_cny,'6.25');
  assert.doesNotMatch(JSON.stringify(publicModel),/mapped-|cost_cny|routes|group_id/);
  await click(model+' [data-op=edit]');
  assert.ok(await at('#model-id').evaluate(el=>el.readOnly));
  assert.equal(await at(route(2)+' [name=upstream_model]').inputValue(),'mapped-2');
  assert.equal(await at(route(1)+' [name=input_per_million]').inputValue(),'2.01');
  await fill(field('input_price_cny'),'5.75');
  await save();
  await expectText('#catalog-live','1');
  await expectText('#catalog-pending','1');
  assert.equal((await api()).items[0].input_price_cny,'5.00');
  await publish(2);
  await surfaces?.check(2,'5.75','0.20','17.50');
  assert.equal((await api()).items[0].input_price_cny,'5.75');
  await click(model+' [data-op=toggle]');
  await expectText('#catalog-version','v3');
  assert.deepEqual((await api()).items,[]);
  await click('[data-pfilter=draft]');
  await check('unlisted');
  await surfaces?.check(3);
  await click(model+' [data-op=delete]');
  await check('confirm');
  assert.match(await at('#delete-impact').textContent(),/四端立即隐藏.*历史账单/);
  await page.keyboard.press('Escape');
  await at('#model-delete').waitFor({state:'hidden'});
  assert.equal(await at(model).count(),1);
  await click(model+' [data-op=delete]');
  await click('#model-delete-confirm');
  await expectText('#catalog-version','v4');
  assert.equal(await at(model).count(),0);
  await identity('Example Rebuilt');
  assert.equal(await at('.mc-route').count(),0);
  await fill(field('input_price_cny'),'4.25');
  await fill(field('cache_read_price_cny'),'0.50');
  await fill(field('output_price_cny'),'12.00');
  await fill(field('cache_write_price_cny'),'0');
  await save();
  await click(model+' [data-op=toggle]');
  assert.match(await at('#model-feedback').textContent(),/至少一个/);
  await click(model+' [data-op=edit]');
  await addGroup(1,2,['1.20','0.10','4.50']);
  await save();
  await click(model+' [data-op=toggle]');
  await at(model).getByText('待上架').waitFor();
  await publish(5);
  assert.equal((await api()).items[0].display_name,'Example Rebuilt');
  await check('rebuilt');
  await surfaces?.check(5,'4.25','0.50','12.00');
  assert.ok(requests.includes('GET /api/admin/model-route-options'));
  assert.equal(requests.filter(v=>v.startsWith('DELETE ')).length,1);
  assert.equal(requests.filter(v=>v==='POST /api/admin/models/publish').length,3);
  assert.equal(requests.filter(v=>v.includes('/api/admin/pricing')).length,0);
  if(surfaces){
    await click(model+' [data-op=delete]');
    await click('#model-delete-confirm');
    await expectText('#catalog-version','v6');
    await surfaces.check(6);
    await surfaces.verify();
  }
  assert.deepEqual(errors,[]);
  assert.deepEqual(external,[]);
  console.log(JSON.stringify({width,height,revision:surfaces?6:5,errors:errors.length,external:external.length,overflow:0}));
} catch (err) {
  if (output) await page.screenshot({path:join(output,width+'-failure.png')}).catch(()=>{});
  console.error({errors,external,requests:requests.slice(-12),url:page.url()});
  throw err;
} finally {
  await browser.close();
}
