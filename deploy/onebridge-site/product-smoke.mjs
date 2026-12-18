import assert from "node:assert/strict";
import http from "node:http";
import {randomUUID} from "node:crypto";
import {readFile, mkdir, writeFile} from "node:fs/promises";
import {extname, join, resolve, sep} from "node:path";
import {parseArgs} from "node:util";
import {chromium} from "playwright-core";

const {values:o}=parseArgs({options:Object.fromEntries(["site","vue","desktop","out","browser"].map(key=>[key,{type:"string"}]))});
if(Object.values(o).length!==5)throw Error("Provide --site, --vue, --desktop, --out and --browser");
const media={".html":"text/html",".js":"text/javascript",".css":"text/css",".svg":"image/svg+xml",".woff2":"font/woff2",".ico":"image/x-icon",".png":"image/png",".json":"application/json"};
const server=http.createServer(async(req,res)=>{
  try{
    const url=new URL(req.url,"http://localhost"),name=decodeURIComponent(url.pathname);
    const native=name.startsWith("/native/");
    const site=name==="/"||name.startsWith("/site-assets/")||["/brand.svg","/og-cover.png"].includes(name);
    const root=resolve(native?o.desktop:site?o.site:o.vue);
    let filename=native?name.slice(8):name.slice(1);
    if(!filename||(!extname(filename)&&!native))filename="index.html";
    const file=resolve(root,filename);
    if(!file.startsWith(root+sep))throw Error("invalid path");
    const bytes=await readFile(file);
    res.writeHead(200,{"Content-Type":media[extname(file)]||"application/octet-stream"});res.end(bytes);
  }catch{res.writeHead(404);res.end();}
});
await new Promise(r=>server.listen(0,"127.0.0.1",r));
const base="http://127.0.0.1:"+server.address().port;
const browser=await chromium.launch({headless:true,executablePath:o.browser});
const report={checks:[],errors:[]};await mkdir(o.out,{recursive:true});
function applicationReply(path, role) {
  const profile={id:4,email:"person@example.invalid",username:"Fixture",role:role==="guest"?"user":role,onebridge_managed:true,status:"active"};
  if(path.endsWith("/client/auth/email/send"))return {challenge_id:"browser-fixture",resend_after_seconds:60};
  if(path.endsWith("/client/auth/email/verify"))return {access_token:"local-browser-fixture",user:profile};
  if(path.endsWith("/auth/me"))return profile;
  if(path.endsWith("/client/wallet-status"))return {managed:true};
  if(path.endsWith("/settings/public"))return {site_name:"OneBridge",registration_enabled:true,backend_mode_enabled:false};
  if(path.endsWith("/setup/status"))return {needs_setup:false};
  if(path.endsWith("/client/auth/methods"))return {email_code:true,invitation_required_for_registration:false,oauth_providers:[]};
  if(path.endsWith("/client/session/capabilities"))return {manage_console:role==="admin"};
  if(path.endsWith("/client/profile"))return {routes:[],topup_products:[],capabilities:[]};
  if(path.endsWith("/billing/summary"))return {available_units:"123456789",held_units:"10000000",recent_usage:[]};
  if(path.endsWith("/billing/activity"))return {daily:[],spent_units:"1000000",savings_units:null};
  if(path.endsWith("/billing/orders"))return [];
  if(path.endsWith("/billing/denominations"))return ["50000","100000"];
  if(path.endsWith("/referrals/balance"))return {available_units:"0",currency_review_required:false};
  if(path.endsWith("/client/api-keys"))return {items:[]};
  if(path.endsWith("/user/aff"))return {aff_code:"fixture",aff_count:0};
  if(path.endsWith("/admin/onebridge/operations"))return {revenue_units:"200000000",active_users:1,daily:[],wallets:[],channels:[],default_grant_units:"500000000"};
  if(path.includes("compliance"))return {required:false};
  if(path.includes("subscription")||path.includes("announcement")||path.endsWith("refund-requests"))return [];
  return {};
}
try {
  for(const [width,height] of [[1440,900],[390,844]]){
    for(const role of ["guest","user","admin","native"]){
      const ctx=await browser.newContext({viewport:{width,height},colorScheme:"light",locale:"zh-CN",reducedMotion:"reduce",deviceScaleFactor:1});
      const requested=[];
      const bindings=[];
      await ctx.route("**/*",async r=>{
        const u=new URL(r.request().url());
        if(u.origin!==base){await r.abort();return;}
        if(u.pathname.startsWith("/api/")||u.pathname==="/setup/status"){
          requested.push(u.pathname);
          if(u.pathname.endsWith("/client/api-keys") && r.request().method()==="POST"){
            const {label}=r.request().postDataJSON(); const tool="universal",installation_id=randomUUID();
            assert.equal(tool,"universal");
            assert.equal(label,"Development");
            const binding_id=randomUUID();
            bindings.push({binding_id,installation_id,tool,label,status:"active"});
            return r.fulfill({status:201,json:{code:0,data:{binding_id,tool,device_api_key:randomUUID()}}});
          }
          if(u.pathname.endsWith("/client/api-keys"))return r.fulfill({json:{code:0,data:{items:bindings}}});
          return r.fulfill({json:{code:0,message:"ok",data:applicationReply(u.pathname,role)}});
        }
        if(u.pathname==="/favicon.ico")return r.fulfill({status:204});
        return r.continue();
      });
      await ctx.addInitScript(({role})=>{
        if(role==="native"){
          const callbacks=new Map();
          let index=1;
          window.__TAURI_INTERNALS__={
            metadata:{currentWindow:{label:"main"},currentWebview:{label:"main"}},
            transformCallback:fn=>{const id=index++;callbacks.set(id,fn);return id;},
            unregisterCallback:id=>callbacks.delete(id),
            invoke:async(cmd,args)=>{
              if(cmd==="onebridge_action"&&args?.request?.action==="local")return {signed_in:false,origin:"https://api.onebridge.site"};
              if(cmd==="get_init_error"||cmd.includes("update"))return null;
              if(cmd.includes("listen"))return index++;
              if(cmd.includes("version"))return "1.0.0";
              if(cmd.includes("settings"))return {language:"zh",theme:"light"};
              return {};
            }
          };
          window.__TAURI_EVENT_PLUGIN_INTERNALS__={unregisterListener(){}};
        } else if(role!=="guest"){
          Object.defineProperty(navigator,"clipboard",{configurable:true,value:{writeText:async()=>{}}});
          localStorage.setItem("auth_token","local-browser-fixture");
          localStorage.setItem("auth_user",JSON.stringify({id:4,email:"person@example.invalid",role,onebridge_managed:true}));
        }
      },{role});
      const p=await ctx.newPage(),path=role==="native"?"/native/index.html":role==="admin"?"/admin/dashboard":"/dashboard";
      p.setDefaultTimeout(15000);
      p.on("pageerror",e=>report.errors.push({width,role,error:e.message}));
      const keysPath = '/dashboard?tab=keys';
      await p.goto(base+(['guest','user'].includes(role) ? keysPath : path));
      report.current={width,role,path:new URL(p.url()).pathname,requests:requested};
      if(role!=="guest") {
        p.on("framenavigated", f=>{report.current.path=new URL(p.url()).pathname;report.current.framePath=new URL(f.url()||base,base).pathname;});
      }
      if(role==="guest"){
        await p.waitForURL(u=>u.pathname==="/login");
        assert.equal(new URL(p.url()).searchParams.get('redirect'), keysPath);
        report.checks.push([width,"guest login preserves the devices and keys destination"]);
        await p.goto(base+"/register");
        await p.locator('input[type="email"]').first().waitFor();
        assert.equal(await p.locator('input[type="password"]:visible').count(),0);
        report.checks.push([width,"registration opens on email verification without a password"]);
        await p.goto(base+keysPath);
        await p.locator('input[type="email"]').fill("person@example.invalid");
        await p.locator('form button[type="submit"]:visible').click();
        await p.locator('input[autocomplete="one-time-code"]').fill(String(width).padStart(6,"0"));
        await p.locator('form button[type="submit"]:visible').click();
        await p.waitForURL(base+keysPath);
        await p.frameLocator('iframe[title="OneBridge"]').locator('#u-btn-newkey-2').waitFor();
        assert.equal(bindings.length,0);
        report.checks.push([width,"email sign-in returns to the original devices and keys page"]);
      }else{
        const frame=p.frameLocator(role==="native"?'iframe[title="OneBridge Desktop"]':'iframe[title="OneBridge"]');
        const tabs=role==="native"?["tools","billing","devices"]:role==="admin"?["profit","chats","prices","notices","codes"]:["overview","ledger","keys","tariffs","referral","account"];
        const attr=role==="native"?"data-tab":role==="admin"?"data-a-tab":"data-u-tab";
        if(role!=="native"){
          if(role==="admin" && width>=640)await frame.locator('#role-switch').waitFor({state:'visible'});
          else assert.equal(await frame.locator('#role-switch').isVisible(),false);
        }
        if (role === 'user') {
          await frame.locator('#u-btn-newkey-2').waitFor();
          assert.equal(bindings.length,0);
          report.checks.push([width,"member opens devices and keys directly"]);
          if (width === 390) {
            await frame.locator('#btn-lang-toggle').click();
            await frame.locator('[data-web-lang="en"]').click();
          }
          await frame.locator('#u-btn-newkey-2').click();
          const dialog = p.getByRole('dialog');
          assert.equal(bindings.length,0);
          await dialog.locator('input').fill('Development');
          await dialog.getByRole('button',{name:width===390?'Create key':'创建密钥',exact:true}).click();
          await dialog.getByRole('button',{name:width===390?'Copy key':'复制密钥',exact:true}).click();
          await dialog.getByRole('status').waitFor();
          assert.equal(await dialog.locator('input').count(),0);
          await dialog.getByRole('button',{name:width===390?'Close':'关闭',exact:true}).click();
          await frame.getByText('Development',{exact:true}).waitFor();
          assert.equal(bindings.length,1);
          assert.equal(await frame.locator('input[readonly]').count(),0);
          report.checks.push([width,"named general key issuance, one-time copy and metadata-only list"]);
        }
        for(const tab of tabs){
          await frame.locator('['+attr+'="'+tab+'"]').click();
          const f=p.frames().find(f=>/\/(window|console)\/index\.html/.test(f.url()));
          await f.evaluate(async()=>{await document.fonts.ready;await Promise.all(document.getAnimations().filter(a=>Number.isFinite(a.effect?.getTiming().iterations)).map(a=>a.finished.catch(()=>{})));});
          if(role==="native"&&tab==="tools"){
            const grid=frame.locator("#d-cfg-wb").locator("xpath=ancestor::article/..");
            assert.equal(await grid.evaluate(e=>getComputedStyle(e).gridTemplateColumns.split(" ").length),2);
            for(const id of ["#d-cfg-claude","#d-cfg-codex","#d-cfg-wb"])await frame.locator(id).waitFor();
          }
          if(role==="user"&&tab==="overview")await frame.getByText("¥1.23456789",{exact:true}).waitFor();
          if(role==="admin"&&tab==="profit")await frame.getByText(/¥2\.00/).waitFor();
          await p.screenshot({path:join(o.out,[role,width,tab].join("-")+".png"),animations:"disabled"});
        }
        if(role==="native"){
          await frame.locator("#d-mode-pro").click();await frame.locator('[data-tab="providers"]').click();
          await p.screenshot({path:join(o.out,"native-"+width+"-professional.png"),animations:"disabled"});
        }else{
          assert.ok(requested.includes(role==="admin"?"/api/v1/admin/onebridge/operations":"/api/v1/client/billing/summary"));
          if(role==="user")assert.ok(!requested.some(s=>s.includes("/admin/onebridge/operations")));
        }
        report.checks.push([width,role,tabs]);
      }
      await ctx.close();
    }
  }
  assert.deepEqual(report.errors,[]);
}finally{
  await writeFile(join(o.out,"entrypoints.json"),JSON.stringify(report,null,2)+"\n");
  await browser.close();await new Promise(r=>server.close(r));
}
