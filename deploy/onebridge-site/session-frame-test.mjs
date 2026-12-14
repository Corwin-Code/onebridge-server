import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { parseArgs } from 'node:util';
import { chromium } from 'playwright-core';

const { values } = parseArgs({ options: { dir: { type: 'string' }, browser: { type: 'string' } } });
if (!values.dir) throw new Error('Supply --dir with the production Vue build');
const root = resolve(values.dir);
const www = 'https://onebridge.site';
const api = 'https://api.onebridge.site';
const caddy = await readFile(new URL('./Caddyfile', import.meta.url), 'utf8');
const policy = caddy.match(/header @session_status \{[^}]*Content-Security-Policy "([^"]+)"/)[1];
const browser = await chromium.launch({ executablePath: values.browser, headless: true });
try {
  for (const state of ['guest', 'member', 'expired', 'revoked', 'no-refresh', 'storage-denied', 'temporary']) {
    const context = await browser.newContext({ serviceWorkers: 'block' });
    try {
      const errors = [], unexpected = [], authRequests = [], supportRequests = [];
      const isMember = state === 'member' || state === 'expired';
      let visitor;
      await context.addInitScript(({ state, api }) => {
        if (location.origin !== api || state === 'guest') return;
        if (state === 'storage-denied') {
          Object.defineProperty(window, 'localStorage', { get() { throw new DOMException('Disabled', 'SecurityError'); } });
          return;
        }
        localStorage.setItem('auth_token', state);
        if (state === 'no-refresh') return;
        localStorage.setItem('refresh_token', 'fixture-refresh');
      }, { state, api });
      await context.route('**/*', async route => {
        const request = route.request(), url = new URL(request.url());
        if (url.href === www + '/') return route.fulfill({ contentType: 'text/html', body:
          `<iframe src="${api}/session-status.html"></iframe><script>const frame=document.querySelector('iframe');onmessage=e=>{if(e.origin==='${api}'&&e.source===frame.contentWindow)window.answer=e.data};frame.onload=()=>frame.contentWindow.postMessage('onebridge-session-check','${api}')</script>` });
        if (url.href === api + '/session-status.html') return route.fulfill({
          headers: { 'Content-Type': 'text/html', 'Content-Security-Policy': policy }, body: await readFile(resolve(root, 'session-status.html')) });
        if (url.origin === api && /^\/assets\/[\w.-]+\.js$/.test(url.pathname)) {
          return route.fulfill({ contentType: 'text/javascript', body: await readFile(resolve(root, '.' + url.pathname)) });
        }
        if (url.href === api + '/api/v1/auth/me' && request.method() === 'GET') {
          authRequests.push('me');
          const expired = state !== 'member' && request.headers().authorization === 'Bearer ' + state;
          assert.ok(expired || request.headers().authorization === 'Bearer member');
          return route.fulfill({ status: expired ? 401 : 200, json: expired ? {} : { code: 0, data: { id: 1, email: 'lin@example.com', username: ' Lin ' } } });
        }
        if (url.href === api + '/api/v1/auth/refresh' && request.method() === 'POST') {
          authRequests.push('refresh');
          assert.deepEqual(request.postDataJSON(), { refresh_token: 'fixture-refresh' });
          if (state === 'revoked' || state === 'temporary') return route.fulfill({ status: state === 'temporary' ? 503 : 401, json: {} });
          return route.fulfill({ json: { code: 0, data: { access_token: 'member', refresh_token: 'fixture-renewed', expires_in: 900 } } });
        }
        if (url.origin === api && url.pathname === '/api/support/messages') {
          const headers = request.headers();
          supportRequests.push(request.method());
          if (isMember) {
            assert.ok(headers.authorization === 'Bearer member' && !headers['onebridge-visitor']);
          } else {
            const key = headers['onebridge-visitor'];
            assert.ok(!headers.authorization && /^[a-f0-9]{64}$/.test(key) && (!visitor || key === visitor));
            visitor = key;
          }
          return route.fulfill({ json: {code: 0, data: {messages: [], has_more: false}} });
        }
        unexpected.push(url.origin + url.pathname);
        return route.abort();
      });
      const page = await context.newPage();
      page.on('console', message => {
        if (message.type() !== 'error') return;
        if (message.location().url.startsWith(api + '/api/v1/auth/') && /401|503/.test(message.text())) return;
        errors.push(message.text());
      });
      page.on('pageerror', error => errors.push(error.message));
      await page.goto(www, { waitUntil: 'networkidle' });
      await page.waitForFunction(() => window.answer !== undefined);
      assert.deepEqual(await page.evaluate(() => window.answer), { type: 'onebridge-session', authenticated: isMember });
      const identity = await page.evaluate(origin => {
        const channel = new MessageChannel();
        const result = new Promise(resolve => { channel.port1.onmessage = event => resolve(event.data); });
        document.querySelector('iframe').contentWindow.postMessage(
          { type: 'onebridge-action', method: 'identity' }, origin, [channel.port2]);
        return result;
      }, api);
      assert.deepEqual(identity, { ok: true, data: !isMember
        ? { email: '', username: '' } : { email: 'lin@example.com', username: 'Lin' } });
      const frame = page.frames().find(f => f.url() === api + '/session-status.html');
      if (state === 'temporary') {
        assert.ok(await frame.evaluate(() => !!localStorage.auth_token && !!localStorage.refresh_token));
      } else {
        await page.evaluate(async origin => {
          for (const method of ['messages','send','messages']) {
            const channel = new MessageChannel();
            const answer = new Promise(resolve => { channel.port1.onmessage = e => resolve(e.data.ok); });
            document.querySelector('iframe').contentWindow.postMessage(
              { type:'onebridge-action', method, operation_id:crypto.randomUUID(), content:'Test' }, origin, [channel.port2]);
            if (!await answer) throw Error('Unexpected support error');
          }
        }, api);
        assert.deepEqual(supportRequests,['GET','POST','GET']);
        if (!isMember && state !== 'storage-denied') {
          assert.ok(await frame.evaluate(() => !localStorage.auth_token && !localStorage.refresh_token &&
            Boolean(localStorage.getItem('onebridge.support.visitor'))));
        }
      }
      const expected = {guest:[], 'storage-denied':[], member:['me'], expired:['me','refresh','me'],
        revoked:['me','refresh'], 'no-refresh':['me'], temporary:['me','refresh']};
      assert.deepEqual(authRequests, expected[state]);
      assert.deepEqual(unexpected, []);
      assert.deepEqual(errors, []);
    } finally { await context.close(); }
  }
  console.log('PASS | production session iframe CSP, guest support, member, refresh, revocation, storage and outage isolation');
} finally { await browser.close(); }
