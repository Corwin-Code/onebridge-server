import assert from "node:assert/strict";
import { parseArgs } from "node:util";
import { chromium } from "playwright-core";

const { values: args } = parseArgs({ options: { target: { type: "string" }, browser: { type: "string" } } });
if (!args.target || !args.browser) throw new Error("Supply --target URL --browser CHROME_PATH");
const root = new URL(args.target).origin, api = "https://api.onebridge.site";
const browser = await chromium.launch({ executablePath: args.browser, headless: true });
const errors = [], checked = [];
try {
  const ctx = await browser.newContext({ viewport:{width:1440,height:900}, locale:"zh-CN", colorScheme:"light" });
  const page = await ctx.newPage();
  page.setDefaultTimeout(15000);
  page.on("pageerror", e => errors.push(e.message));
  page.on("console", msg => { if (msg.type() === "error") errors.push(msg.text()); });
  let authenticated = false;
  await page.route(api+'/session-status.html',r=>r.fulfill({contentType:'text/html',
    body:`<script>onmessage=e=>{
      if(e.data==='onebridge-session-check')e.source.postMessage({type:'onebridge-session',authenticated:${authenticated}},e.origin);
      else e.ports[0]?.postMessage({ok:true,data:{username:'Test',email:'member@example.invalid'}});
    }</script>`}));
  const open = async path => {
    const response = await page.goto(root + path, {waitUntil:"load",timeout:60000});
    assert.equal(response.status(),200);
    await page.waitForSelector("#page-preloader.is-done", {state:"attached"});
  };
  const press = sel => page.locator(sel).click();
  const eqText = async (sel,str) => assert.equal(await page.locator(sel).innerText(),str);
  const folded = () => page.locator("#chat-drawer").isHidden();
  const sessionUrl = api + "/session-status.html";
  const slowFrame = route => route.fulfill({contentType:"text/html",body:"<title>Waiting for session</title>"});
  await page.route(sessionUrl, slowFrame);
  await open("/");
  await eqText("#btn-hero-trial","进入控制台");
  // A slow identity check used to switch the page to guest after 4.5 seconds.
  await page.waitForFunction(() => performance.now() > 5000);
  assert.ok(await page.locator("#btn-header-signup").isHidden());
  assert.ok(await page.locator("#btn-header-login").isHidden());
  await eqText("#btn-hero-trial","进入控制台");
  const dashboard = api + "/dashboard", register = api + "/register";
  const destination = r => r.fulfill({contentType:"text/html",body:"<title>Destination</title>"});
  await page.route(dashboard,destination);
  await page.route(register,destination);
  const clickHero = async expected => {
    await Promise.all([page.waitForURL(url=>[dashboard,register].includes(url.href)),press("#btn-hero-trial")]);
    assert.equal(page.url(),expected);
  };
  await clickHero(dashboard);
  await page.unroute(sessionUrl,slowFrame);
  authenticated = true;
  await open("/");
  await page.locator("#btn-header-console").waitFor({state:"visible"});
  await eqText("#btn-hero-trial","进入控制台");
  await clickHero(dashboard);
  authenticated = false;
  await open("/");
  await page.locator("#btn-header-login").waitFor({state:"visible"});
  await eqText("#btn-hero-trial","注册领取体验金");
  await clickHero(register);
  await page.unroute(dashboard,destination);
  await page.unroute(register,destination);
  checked.push("hero opens the console for pending and signed-in sessions, and signup for confirmed guests");
  await open("/");
  await page.locator("#btn-header-login").waitFor({state:"visible"});
  const controls=["#btn-lang-toggle","#btn-header-login","#btn-header-signup"];
  assert.ok(await page.locator("#btn-header-console").isHidden());
  const boxes=await Promise.all(controls.map(s=>page.locator(s).boundingBox()));
  assert.ok(boxes.every((b,i)=>b && (!i || b.x >= boxes[i-1].x+boxes[i-1].width-1)));
  assert.ok(Math.max(...boxes.map(b=>b.y+b.height/2))-Math.min(...boxes.map(b=>b.y+b.height/2))<2);
  assert.equal(await page.locator("#site-header").evaluate(n=>n.classList.contains("is-scrolled")),false);
  await page.evaluate(()=>window.scrollTo({top:30,behavior:"instant"}));
  await page.waitForFunction(()=>getComputedStyle(document.querySelector("#site-header")).backdropFilter.includes("blur"));
  await page.evaluate(()=>window.scrollTo({top:0,behavior:"instant"}));
  await page.locator("#btn-header-signup").hover();
  await page.waitForFunction(()=>new DOMMatrix(getComputedStyle(document.querySelector("#btn-header-signup")).transform).a>1.02);
  await page.locator(".skill-tag").first().hover();
  await page.waitForFunction(()=>new DOMMatrix(getComputedStyle(document.querySelector(".skill-tag")).transform).b>0.045 && getComputedStyle(document.querySelector(".skill-tag")).backgroundColor==="rgb(217, 119, 87)");
  await page.locator(".claude-dark-card.lift-card").first().hover();
  await page.waitForFunction(()=>new DOMMatrix(getComputedStyle(document.querySelector(".claude-dark-card.lift-card")).transform).f < -7.8);
  await page.locator("#footer-copy-mail").hover();
  await page.waitForFunction(()=>getComputedStyle(document.querySelector("#footer-copy-mail .contact-icon")).animationName!=="none");
  await page.locator("#faq").scrollIntoViewIfNeeded();
  await page.waitForFunction(()=>document.querySelector("#faq .reveal-on-scroll.is-visible"));
  checked.push("header order, preloader, scroll glass, button, badge, card, reveal, footer motion");

  await press("#btn-lang-toggle"); await press('[data-land-lang="en"]');
  assert.equal(await page.locator("html").getAttribute("lang"),"en");
  await page.reload({waitUntil:"load"});await eqText("#lang-toggle-label","English");
  const preview=page.locator('#desktop-mockup');
  const windowView=preview.frameLocator('iframe');
  const showPreview=()=>page.locator('#desktop').evaluate(el=>el.scrollIntoView({block:'start',behavior:'instant'}));
  await showPreview();
  await windowView.locator('[data-tab=billing]').click();
  const published=await page.evaluate(async()=>{const r=await fetch('/api/v1/public/models',{cache:'no-cache'});return (await r.json()).data.items;});
  if(published.length){
    const p=published[0];
    const fee=(800*Number(p.input_price_cny)+2400*Number(p.cache_read_price_cny)+350*Number(p.output_price_cny))/1e6;
    const charge=windowView.locator('[data-request] strong');
    await charge.waitFor();
    assert.equal(await charge.innerText(),'¥'+fee.toFixed(4));
  }else await windowView.getByText('Selected models coming soon',{exact:true}).waitFor();
  await windowView.locator('[data-tab=tools]').click();
  await windowView.getByRole('heading',{name:'WorkBuddy'}).waitFor();
  const estimates=published.map(p=>[p.model_id,Number(p.input_price_cny),Number(p.cache_read_price_cny)]);
  if(!estimates.length)await eqText('#res-ours','—');
  assert.deepEqual(await page.locator('[data-model]').evaluateAll(nodes=>nodes.map(n=>n.dataset.model)),estimates.map(row=>row[0]));
  for (const [id,rate,read] of estimates) {
    await press('[data-model="'+id+'"]');
    for(const key of ["Home","End"]){
      await page.locator("#calc-m-slider").focus();await page.keyboard.press(key);
      await page.locator("#calc-c-slider").focus();await page.keyboard.press(key);
      const [v,ratio] = await page.evaluate(()=>["calc-m-slider","calc-c-slider"].map(s=>Number(document.getElementById(s).value)));
      const base=v*rate, cost=v*((1-ratio/100)*rate+ratio/100*read);
      await eqText("#res-official","¥"+base.toFixed(1));await eqText("#res-ours","¥"+cost.toFixed(1));
      await eqText("#res-saved","¥"+Math.max(0,base-cost).toFixed(1));
    }
  }
  await press('[data-faq-idx="1"]');
  assert.ok(await page.locator('[data-faq-idx="1"] + div').isVisible());
  await press('[data-faq-idx="1"]');assert.equal(await page.locator('[data-faq-idx="1"] + div').count(),0);
  checked.push("language persistence, both desktop modes, all published model estimates at both slider limits, FAQ");

  for (const id of ["btn-cta-support"]) {
    await press("#"+id);assert.ok(!await folded());await page.keyboard.press("Escape");assert.ok(await folded());
  }
  for(const [id,destination] of [['btn-header-login',api+'/login'],['btn-header-signup',api+'/register'],['btn-hero-dl',root+'/downloads']]){
    await open('/');
    await page.route(destination,r=>r.fulfill({contentType:'text/html',body:'<title>Destination</title>'}));
    await Promise.all([page.waitForURL(destination),press('#'+id)]);
    await page.unroute(destination);
  }
  checked.push("direct login, signup, console and download navigation");
  for (const path of ["/privacy","/terms"]){
    await open("/");
    await Promise.all([page.waitForURL(root+path),press(path==="/privacy"?"#btn-open-privacy":"#btn-open-terms")]);
    assert.match(await page.locator("main h1").innerText(), /^(隐私政策|服务条款|Privacy Policy|Terms of Service)$/);
    if(path==="/terms")assert.doesNotMatch(await page.locator("main").innerText(),/¥[35]\.00/);
    for (const lang of ["en","zh"]){
      await open(path+"?lang="+lang);assert.equal(await page.locator("html").getAttribute("lang"),lang==="en"?"en":"zh-CN");
      const english = lang === "en";
      const main = await page.locator("main").innerText();
      assert.ok(main.includes("OneBridge") && main.includes("superagi.ai@gmail.com"));
      assert.ok(main.includes(english ? "California, United States" : "美国加利福尼亚州"));
      assert.doesNotMatch(main, /运营方|operator:|pricing version|selected route|digest|challenge/i);
      if (english) assert.doesNotMatch(await page.locator("body").innerText(), /\p{Script=Han}/u);
      await eqText("main header time", english ? "Updated December 13, 2026" : "更新于 2026 年 12 月 13 日");
      assert.equal(await page.locator("main > section").evaluate(el => getComputedStyle(el).paddingTop), "32px");
      await press("#btn-lang-toggle");await press('[data-land-lang="'+(lang==="en"?"zh":"en")+'"]');
      assert.equal(await page.locator("html").getAttribute("lang"),lang==="en"?"zh-CN":"en");
    }
  }
  await page.setViewportSize({width:390,height:844});
  await open("/?lang=zh");
  assert.equal(await page.locator("footer span[data-portal-copy=status]").count(),1);assert.ok(await page.locator("#btn-header-console").isHidden());
  assert.ok(await page.locator("#btn-header-signup").isVisible());
  await press("#btn-lang-toggle");await press('[data-land-lang="en"]');await eqText("#lang-toggle-label","English");
  await showPreview();
  await windowView.locator('[data-tab=billing]').click();
  if(estimates.length)await windowView.locator('[data-request]').waitFor();
  else await windowView.getByText('Selected models coming soon',{exact:true}).waitFor();
  if(estimates.length)await page.locator('[data-model]').first().click();await press('[data-faq-idx="1"]');
  checked.push("independent bilingual policy routes, original mobile breakpoints and interactions");
  assert.deepEqual(errors,[]);
  console.log(JSON.stringify({target:args.target,passed:checked,consoleErrors:errors.length}));
} finally { await browser.close(); }
