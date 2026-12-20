import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';
import {mkdir} from 'node:fs/promises';
import {join} from 'node:path';
import {promisify} from 'node:util';
import {chromium} from 'playwright-core';
import {openCatalogPages} from './catalog-sync-test.mjs';

const origin = new URL(process.argv[2]).origin;
assert.match(origin,/^http:\/\/127\.0\.0\.1:\d+$/);
const output = process.env.ONEBRIDGE_E2E_EVIDENCE;
if (output) await mkdir(output,{recursive:true});
const reader = process.env.ONEBRIDGE_E2E_READER;
const stop = new AbortController();
const counts = [10,4,2,2,2];
const names = ['全部','Claude','GPT','Gemini','DeepSeek'];
const browser = await chromium.launch({
  executablePath:process.env.ONEBRIDGE_E2E_BROWSER || undefined,
  args:['--disable-background-networking','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']
});
async function nativeCatalog(action,arg) {
  assert.ok(['catalog','watch_catalog'].includes(action));
  const args = [origin,action];
  if (arg != null) args.push(String(arg));
  const {stdout} = await promisify(execFile)(reader,args,{signal:stop.signal});
  return JSON.parse(stdout);
}
async function shot(page,name,fullPage=false) {
  if (!output) return;
  await page.mouse.move(0,0);
  await page.evaluate(()=>document.fonts.ready);
  await page.screenshot({path:join(output,name+'.png'),animations:'disabled',fullPage});
}
async function layout(scope) {
  assert.doesNotMatch(await scope.locator('body').innerText(),/4C|\bv[78]\b|上游|采购|倍率|探针|参考价|预告价|Sub2API|CC[- ]?Switch|柠唯科技/i);
  const overflow = await scope.locator('body').evaluate(body=>{
    const doc = body.ownerDocument;
    return [body,doc.documentElement,...doc.querySelectorAll('#price-table,#pricing-table,#proto-filters,#price-filters,#estimate-models,.v-table,.v-options,.v-option,.v-trigger')]
      .filter(el=>el.clientWidth && el.scrollWidth>el.clientWidth+1)
      .map(el=>[el.id||el.className,el.scrollWidth,el.clientWidth]);
  });
  assert.deepEqual(overflow,[]);
}
async function filter(scope,selector,rows) {
  const buttons = scope.locator(selector+' button');
  assert.deepEqual(await buttons.allTextContents(),names.map((n,i)=>n+' ('+counts[i]+')'));
  const tops = await buttons.evaluateAll(list=>list.map(el=>Math.round(el.offsetTop)));
  assert.equal(new Set(tops).size,1,selector+' '+tops);
  assert.ok(await buttons.evaluateAll(nodes=>nodes.every(b=>b.scrollWidth<=b.clientWidth+1 &&
    b.querySelector('span').getBoundingClientRect().height<=b.clientHeight)));
  for (const i of [1,2,3,4,0]) {
    await buttons.nth(i).click();
    const actual = await rows.allTextContents();
    assert.equal(actual.length,counts[i]);
    if (i) assert.ok(actual.every(row=>row.includes(names[i])));
  }
  await layout(scope);
}
const {pricing,home,user,app,consoleFrame,errors,clients} = await openCatalogPages(browser,origin,1440,1024,2,reader?nativeCatalog:undefined);
const siteRows = pricing.locator('#pricing-tbody tr');
const webRows = consoleFrame.locator('#console-pricing-body tr');
const desktopRows = app.locator('.v-table tbody tr');
const models = home.locator('#estimate-models [data-model]');
const showPrices = ()=>app.locator('.v-nav[aria-label="模型与价目"]').click();
const setVersion = async data=>{
  const r = await pricing.request.post(origin+'/api/admin/models/workbuddy',{data});
  assert.equal(r.status(),200,await r.text());
};
async function waitForCount(items,count) {
  await items.nth(count-1).waitFor();
  await items.nth(count).waitFor({state:'detached'});
  assert.equal(await items.count(),count);
}
async function verifyCount(n) {
  await Promise.all([siteRows,webRows,desktopRows].map(rows=>waitForCount(rows,n)));
  await waitForCount(models,n-4);
  assert.deepEqual(errors,[]);
}
try {
  await showPrices();
  await home.locator('#estimate-tools [data-tool=workbuddy]:enabled').click();
  await verifyCount(6);
  await setVersion({action:'publish',expected_version:1,gemini_group_id:5,deepseek_group_id:6});
  await verifyCount(10);
  const {data:{items}} = await (await pricing.request.get(origin+'/api/v1/public/models')).json();
  const choices = items.filter(m=>m.tools.includes('workbuddy'));
  assert.equal(choices.length,6);
  assert.deepEqual(await models.allTextContents(),choices.map(m=>m.display_name));
  for (const rows of [siteRows,webRows,desktopRows]) {
    const text = await rows.allTextContents();
    for (const m of items) {
      const row = text.find(r=>r.includes(m.display_name));
      assert.ok(row,m.display_name);
      for (const price of [m.input_price_cny,m.cache_read_price_cny,m.output_price_cny])
        assert.ok(row.includes('¥'+price),row+' missing '+price);
    }
  }
  await filter(pricing,'#proto-filters',siteRows);
  await filter(consoleFrame,'#price-filters',webRows);
  await pricing.evaluate(()=>scrollTo({top:0,behavior:'instant'}));
  await shot(pricing,'01-pricing',true);
  await shot(user,'02-web-console');
  for (const [width,height] of [[1280,800],[1152,800],[1024,768],[900,900],[768,1024],[390,844],[375,812],[360,800],[320,700]]) {
    for (const page of [pricing,user,home]) await page.setViewportSize({width,height});
    await filter(pricing,'#proto-filters',siteRows);
    await filter(consoleFrame,'#price-filters',webRows);
    await layout(home);
    if (width===375) {
      await pricing.evaluate(()=>scrollTo({top:0,behavior:'instant'}));
      await shot(pricing,'03-pricing-mobile');
      await shot(user,'04-web-console-mobile');
      await pricing.locator('[data-filter="DeepSeek"]').click();
      await shot(pricing,'09-pricing-mobile-filtered');
      await pricing.locator('[data-filter="all"]').click();
    }
  }
  await home.setViewportSize({width:1440,height:1000});
  await home.locator('#monthly-cost').evaluate(el=>el.scrollIntoView({block:'center',behavior:'instant'}));
  for (const [i,m] of choices.entries()) {
    await models.nth(i).click();
    const total = 3*m.input_price_cny + 9*m.cache_read_price_cny + 1.2*m.output_price_cny;
    assert.ok((await home.locator('#res-detail').innerText()).includes('¥'+total.toFixed(2)));
    if (m.model_id==='gemini-4-neon') await shot(home,'05-workbuddy-gemini');
    if (m.model_id==='deepseek-v4.1-flash') await shot(home,'06-workbuddy-deepseek');
  }
  await layout(app);
  await shot(app,'07-desktop-prices');
  await app.setViewportSize({width:1280,height:800});
  await app.locator('.v-nav[aria-label="我的工具"]').click();
  await app.locator('.v-tool[aria-label="WorkBuddy"] .v-trigger').click();
  const options = app.locator('.v-options .v-option');
  await waitForCount(options,6);
  assert.deepEqual(await options.allTextContents(),choices.map(m=>m.display_name));
  await layout(app);
  await shot(app,'08-desktop-workbuddy');
  assert.ok(await options.evaluateAll(nodes=>nodes.every(n=>{
    const {left,right,top,bottom}=n.getBoundingClientRect();
    return left>=0 && top>=0 && right<=innerWidth && bottom<=innerHeight;
  })));
  await app.keyboard.press('Escape');
  await showPrices();
  await setVersion({action:'withdraw',expected_version:2});
  await verifyCount(6);
  assert.equal(await home.locator('#estimate-models [aria-pressed=true]').getAttribute('data-model'),choices[0].model_id);
  console.log('Catalog 6 -> 10 -> 6, six estimates, family filters and desktop WorkBuddy selection OK');
} catch (error) {
  console.error(errors,clients.map(({name,reads,hits,events})=>({name,reads,hits,events})));
  throw error;
} finally {
  stop.abort();
  await browser.close();
}
