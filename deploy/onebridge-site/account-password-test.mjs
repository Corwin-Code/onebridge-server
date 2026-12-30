import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright-core';

// Called by TestAccountPasswordBrowser with a loopback-only server that runs
// the gateway's own sign-in, password and reset handlers behind its own
// session check. The mailbox, the clock, the public settings and the account
// data around the password row are fixtures.
const origin = new URL(process.argv[2]).origin;
assert.match(origin,/^http:\/\/127\.0\.0\.1:\d+$/);
const output = process.env.ONEBRIDGE_E2E_EVIDENCE;
if (output) await mkdir(output,{recursive:true});
const email = 'owner@example.test', chosen = 'correct horse battery', fromLink = 'reset to this one';
const shell = new Map(Object.entries({
  '/api/v1/settings/public':{site_name:'OneBridge',registration_enabled:true,email_verify_enabled:true,password_reset_enabled:true,subscription_enabled:false,custom_menu_items:[]},
  '/api/v1/client/account/profile':{nickname:'',bindings:[]},
  '/api/v1/client/account/balance-alert':{enabled:false,threshold_fen:0},
  '/api/v1/client/profile':{topup_products:[]},
  '/api/v1/client/billing/summary':{available_units:'0',recent_usage:[]},
  '/api/v1/client/billing/activity':{daily:[]},
  '/api/v1/client/api-keys':{items:[]},
  '/api/v1/client/referrals/invite':{aff_code:'EXAMPLE123',aff_count:0},
  '/api/v1/client/billing/orders':[],
  '/api/v1/client/billing/denominations':[],
  '/api/v1/client/referrals/balance':{available_units:'0'},
  '/api/v1/client/codes/history':[],
  '/api/v1/client/notifications':{items:[]},
  '/api/v1/public/models':{items:[]},
  '/api/v1/subscriptions/active':[]
}));
const browser = await chromium.launch({
  headless:true,
  executablePath:process.env.ONEBRIDGE_E2E_BROWSER || undefined,
  args:['--disable-background-networking','--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']
});
const context = await browser.newContext({viewport:{width:1440,height:900},locale:'zh-CN',serviceWorkers:'block',colorScheme:'light'});
const page = await context.newPage();
page.setDefaultTimeout(15000);
const errors=[], refused=[], external=[];
page.on('pageerror',err=>errors.push(err.message));
page.on('dialog',async d=>{errors.push('native dialog');await d.dismiss();});
page.on('response',res=>{if (res.status()>=400) refused.push(res.status()+' '+res.request().method()+' '+new URL(res.url()).pathname);});
await context.addInitScript(()=>localStorage.setItem('onebridge.console.lang','zh'));
await context.route('**/*',async route=>{
  const url=new URL(route.request().url());
  if (url.origin!==origin) {
    if (url.pathname==='/session-status.html')
      return route.fulfill({contentType:'text/html',body:'<script>onmessage=e=>e.source.postMessage({type:"onebridge-session",authenticated:false},e.origin)</script>'});
    external.push(url.href);
    return route.abort();
  }
  if (url.pathname==='/setup/status') return route.fulfill({json:{code:0,data:{needs_setup:false}}});
  // The price list of the console keeps a stream open. Nothing here changes a price.
  if (url.pathname==='/api/v1/public/models/events') return route.fulfill({contentType:'text/event-stream',body:': quiet\n\n'});
  if (shell.has(url.pathname)) return route.fulfill({json:{code:0,data:shell.get(url.pathname)}});
  return route.continue();
});

const mailbox = async () => (await page.request.get(origin+'/fixture/mail?to='+encodeURIComponent(email))).json();
const minute = () => page.request.post(origin+'/fixture/minute');
const me = token => page.request.get(origin+'/api/v1/auth/me',{headers:{Authorization:'Bearer '+token}});
const token = () => page.evaluate(()=>localStorage.getItem('auth_token'));
const f = page.frameLocator('iframe[title=OneBridge]').first();
const tab = name => page.getByRole('tab',{name,exact:true});
// The console draws once the host has answered who is signed in.
const signedIn = async () => {
  await page.waitForURL(origin+'/dashboard');
  await f.locator('[data-user-tab=account]').click();
  await f.locator('[data-action=password]').waitFor();
};
async function signOut() {
  await page.evaluate(()=>{localStorage.clear();localStorage.setItem('onebridge.console.lang','zh');});
  await page.goto(origin+'/login');
  await tab('密码').waitFor();
}
async function withCode() {
  await tab('邮箱验证码').click();
  await page.locator('input[type=email]').fill(email);
  await page.getByRole('button',{name:'发送验证码'}).click();
  const digits = page.getByRole('group',{name:'邮箱验证码'}).locator('input');
  await digits.first().waitFor();
  await digits.first().click();
  await page.keyboard.type((await mailbox()).sign_in);
}
async function withPassword(password) {
  await tab('密码').click();
  await page.locator('#email').fill(email);
  await page.locator('#password').fill(password);
  await page.locator('form button[type=submit]').click();
}
const shot = name => output ? page.screenshot({path:join(output,name+'.png'),animations:'disabled'}) : undefined;
try {
  // An account opens by a mailed code. Nobody knows its password yet.
  await page.goto(origin+'/login');
  await tab('密码').waitFor();
  assert.deepEqual(await page.getByRole('tab').allInnerTexts(),['邮箱验证码','密码']);
  assert.equal(await tab('邮箱验证码').getAttribute('aria-selected'),'true');
  assert.equal(await page.locator('#password').count(),0);
  await shot('sign-in-code');
  await withCode();
  await signedIn();

  // Its owner sets one in the console: a second code, sent without waiting
  // for the minute of the sign-in code, and no old password.
  const opened = await token();
  await f.locator('[data-action=password]').click();
  await f.locator('#password-modal').waitFor();
  assert.ok((await f.locator('#password-intro').innerText()).includes(email));
  await f.locator('#password-send').click();
  await f.getByText('验证码已发送，5 分钟内有效。',{exact:true}).waitFor();
  const code = (await mailbox()).password;
  assert.match(code,/^[0-9]{6}$/);
  const fill = async tried => {
    await f.locator('#password-code-input').fill(tried);
    await f.locator('#password-new-input').fill(chosen);
    await f.locator('#password-again-input').fill(chosen);
    await f.locator('#password-save').click();
  };
  await fill(code==='000000' ? '111111' : '000000');
  await f.getByText('验证码不对或已过期。输错 5 次后需要重新发送。',{exact:true}).waitFor();
  await shot('password-wrong-code');
  // The page is still signed in after the refusal.
  assert.equal(await token(),opened);
  await fill(code);
  await f.locator('#password-modal').waitFor({state:'hidden'});
  assert.equal(await f.locator('#toast').innerText(),'密码已保存，其他设备上的登录已退出。');
  await shot('password-saved');
  // Every earlier sign-in of the account ended; this page got a new one.
  const kept = await token();
  assert.notEqual(kept,opened);
  assert.equal((await me(opened)).status(),401);
  assert.equal((await me(kept)).status(),200);
  await page.reload();
  await signedIn();
  assert.equal(await token(),kept);

  // The sign-in page takes the password, and says so when it is wrong.
  await signOut();
  await withPassword('not the password');
  await page.getByText('邮箱或密码不对。还没设置过密码的话，请改用邮箱验证码登录。',{exact:true}).first().waitFor();
  assert.equal(new URL(page.url()).pathname,'/login');
  await shot('sign-in-password');
  await withPassword(chosen);
  await signedIn();

  // Ten wrong passwords pause the mailbox for passwords, not for codes.
  await signOut();
  for (let i=0;i<10;i++)
    assert.equal((await page.request.post(origin+'/api/v1/auth/login',{data:{email,password:'guess number '+i}})).status(),401);
  await withPassword(chosen);
  await page.getByText('密码输错次数过多，这个账号的密码登录已暂停 15 分钟。可以改用邮箱验证码登录。',{exact:true}).first().waitFor();
  await shot('sign-in-paused');
  await minute();
  await withCode();
  await signedIn();

  // "Forgot it, or never set one?" leads to the reset page of the mailed link,
  // which refuses seven characters and lifts the pause.
  await signOut();
  await tab('密码').click();
  await page.getByRole('link',{name:'忘记密码，或还没设置？'}).click();
  await page.waitForURL(origin+'/forgot-password');
  await page.locator('#email').fill(email);
  await page.locator('form button[type=submit]').click();
  await page.getByRole('heading',{name:'重置链接已发送'}).waitFor();
  await page.goto(origin+(await mailbox()).reset);
  const choose = async password => {
    await page.locator('#password').fill(password);
    await page.locator('#confirmPassword').fill(password);
    await page.locator('form button[type=submit]').click();
  };
  await choose('seven77');
  await page.getByText('密码至少需要 8 个字符',{exact:true}).first().waitFor();
  await choose(fromLink);
  await page.getByRole('heading',{name:'密码重置成功'}).waitFor();
  await shot('reset-done');
  await page.goto(origin+'/login');
  await withPassword(fromLink);
  await signedIn();

  // Nothing but the three refusals this walk asked for.
  assert.deepEqual([...new Set(refused)].sort(),[
    '401 POST /api/v1/auth/login',
    '422 PUT /api/v1/client/account/password',
    '429 POST /api/v1/auth/login']);
  assert.deepEqual(errors,[]);
  assert.deepEqual(external,[]);
  console.log(JSON.stringify({signIns:5,errors:errors.length,external:external.length}));
} catch (err) {
  if (output) await page.screenshot({path:join(output,'password-failure.png')}).catch(()=>{});
  console.error({errors,external,refused,url:page.url()});
  throw err;
} finally {
  await browser.close();
}
