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
  const open = async path => {
    const response = await page.goto(root + path, {waitUntil:"load",timeout:60000});
    assert.equal(response.status(),200);
    await page.waitForSelector("#page-preloader.is-done", {state:"attached"});
  };
  const press = sel => page.locator(sel).click();
  const eqText = async (sel,str) => assert.equal(await page.locator(sel).innerText(),str);
  const folded = () => page.locator("#modal-overlay").isHidden();
  await open("/");
  const controls=["#btn-status","#btn-lang-toggle","#btn-header-console","#btn-header-login","#btn-header-signup"];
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
  await page.locator("#btn-footer-mail").hover();
  await page.waitForFunction(()=>getComputedStyle(document.querySelector("#btn-footer-mail .contact-icon")).animationName!=="none");
  await page.locator("#faq").scrollIntoViewIfNeeded();
  await page.waitForFunction(()=>document.querySelector("#faq .reveal-on-scroll.is-visible"));
  checked.push("header order, preloader, scroll glass, button, badge, card, reveal, footer motion");

  await press("#btn-lang-toggle"); await press('[data-land-lang="en"]');
  assert.equal(await page.locator("html").getAttribute("lang"),"en");
  await page.reload({waitUntil:"load"});await eqText("#lang-toggle-label","English");
  const preview = page.frameLocator("#desktop-mockup iframe");
  await press("#mock-btn-pro"); await preview.locator('[data-tab="providers"]').waitFor();
  assert.ok(await page.locator("#mock-btn-pro").evaluate(b=>b.classList.contains("bg-charcoal-950")));
  await preview.locator("#d-mode-simple").click();
  await page.waitForFunction(()=>document.querySelector("#mock-btn-simple").getAttribute("aria-pressed")==="true");
  assert.ok(await page.locator("#mock-btn-simple").evaluate(b=>b.classList.contains("bg-charcoal-950")));
  await press("#mock-btn-simple"); await preview.locator("#d-cfg-wb").click();
  assert.match(await preview.locator("pre").innerText(), /chat\/completions/);
  for (const [id,rate] of [["sonnet",21.6],["opus",108],["codex",18]]) {
    await press("#model-"+id);
    for(const key of ["Home","End"]){
      await page.locator("#calc-m-slider").focus();await page.keyboard.press(key);
      await page.locator("#calc-c-slider").focus();await page.keyboard.press(key);
      const [v,ratio] = await page.evaluate(()=>["calc-m-slider","calc-c-slider"].map(s=>Number(document.getElementById(s).value)));
      const base=v*rate, cost=base*(1-ratio/100+ratio/100*0.1);
      await eqText("#res-official","¥"+base.toFixed(1));await eqText("#res-ours","¥"+cost.toFixed(1));
      await eqText("#res-saved","¥"+(base-cost).toFixed(1));
    }
  }
  await press('[data-faq-idx="1"]');
  assert.ok(await page.locator('[data-faq-idx="1"] + div').isVisible());
  await press('[data-faq-idx="1"]');assert.equal(await page.locator('[data-faq-idx="1"] + div').count(),0);
  checked.push("language persistence, both desktop modes, three model estimates at both slider limits, FAQ");

  for (const id of ["btn-status","btn-hero-dl","btn-cta-support","btn-open-privacy","btn-open-terms","btn-header-login","btn-header-signup"]) {
    await press("#"+id);assert.ok(!await folded());await page.keyboard.press("Escape");assert.ok(await folded());
  }
  // Capture the actual browser navigation from the modal. No real mail, account, or OAuth session is created.
  for(const [entry,button,path] of [["login","#m-login-form button[type=submit]","/login"],["signup","#m-login-form button[type=submit]","/register"],["login","#m-oauth-gh","/api/v1/auth/oauth/github/start"],["login","#m-oauth-gg","/api/v1/auth/oauth/google/start"]]){
    await open("/");await press("#btn-header-"+entry);
    if(button.includes("submit")) await page.locator("#m-login-form input").fill("visual-test@example.invalid");
    let seen;
    await page.route(api+path,route=>{
      seen=route.request();return route.fulfill({status:200,contentType:"text/html",body:"<!doctype html><title>Navigation captured</title>"});
    });
    await Promise.all([page.waitForURL(api+path),press(button)]);
    await page.unroute(api+path);
    assert.equal(seen.method(),"GET");assert.equal(seen.postData(),null);assert.equal(seen.url(),api+path);
  }
  await open("/");
  await page.route(api+"/dashboard",route=>route.fulfill({status:200,contentType:"text/html",body:"<title>Dashboard</title>"}));
  await Promise.all([page.waitForURL(api+"/dashboard"),press("#btn-header-console")]);
  checked.push("five real gateway destinations captured; no credentials or email sent");

  for (const path of ["/privacy","/terms"]){
    await open("/");
    await press(path==="/privacy"?"#btn-open-privacy":"#btn-open-terms");
    await Promise.all([page.waitForURL(root+path),press("[data-policy-link]")]);
    assert.ok((await page.locator("main").innerText()).includes("柠唯科技"));
    if(path==="/terms")assert.doesNotMatch(await page.locator("main").innerText(),/¥[35]\.00/);
    for (const lang of ["en","zh"]){
      await open(path+"?lang="+lang);assert.equal(await page.locator("html").getAttribute("lang"),lang==="en"?"en":"zh-CN");
      await press("#btn-lang-toggle");await press('[data-land-lang="'+(lang==="en"?"zh":"en")+'"]');
      assert.equal(await page.locator("html").getAttribute("lang"),lang==="en"?"zh-CN":"en");
    }
  }
  await page.setViewportSize({width:390,height:844});
  await open("/?lang=zh");
  assert.ok(await page.locator("#btn-status").isHidden());assert.ok(await page.locator("#btn-header-console").isHidden());
  assert.ok(await page.locator("#btn-header-signup").isVisible());
  await press("#btn-lang-toggle");await press('[data-land-lang="en"]');await eqText("#lang-toggle-label","English");
  await press("#mock-btn-pro");await press('#model-codex');await press('[data-faq-idx="1"]');
  checked.push("independent bilingual policy routes, original mobile breakpoints and interactions");
  assert.deepEqual(errors,[]);
  console.log(JSON.stringify({target:args.target,passed:checked,consoleErrors:errors.length}));
} finally { await browser.close(); }
