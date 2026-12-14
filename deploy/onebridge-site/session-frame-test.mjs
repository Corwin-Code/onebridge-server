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
  for (const state of ['guest', 'member', 'expired']) {
    const context = await browser.newContext({ serviceWorkers: 'block' });
    try {
      const errors = [], unexpected = [], authRequests = [];
      await context.addInitScript(({ state, api }) => {
        if (location.origin !== api || state === 'guest') return;
        localStorage.setItem('auth_token', state);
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
          const expired = request.headers().authorization === 'Bearer expired';
          assert.ok(expired || request.headers().authorization === 'Bearer member');
          return route.fulfill({ status: expired ? 401 : 200, json: expired ? {} : { code: 0, data: { id: 1, email: 'lin@example.com', username: ' Lin ' } } });
        }
        if (state === 'expired' && url.href === api + '/api/v1/auth/refresh' && request.method() === 'POST') {
          authRequests.push('refresh');
          assert.deepEqual(request.postDataJSON(), { refresh_token: 'fixture-refresh' });
          return route.fulfill({ json: { code: 0, data: { access_token: 'member', refresh_token: 'fixture-renewed', expires_in: 900 } } });
        }
        unexpected.push(url.origin + url.pathname);
        return route.abort();
      });
      const page = await context.newPage();
      page.on('console', message => {
        if (message.type() !== 'error') return;
        if (state === 'expired' && message.location().url === api + '/api/v1/auth/me' && message.text().includes('401')) return;
        errors.push(message.text());
      });
      page.on('pageerror', error => errors.push(error.message));
      await page.goto(www, { waitUntil: 'networkidle' });
      await page.waitForFunction(() => window.answer !== undefined);
      assert.deepEqual(await page.evaluate(() => window.answer), { type: 'onebridge-session', authenticated: state !== 'guest' });
      const identity = await page.evaluate(origin => {
        const channel = new MessageChannel();
        const result = new Promise(resolve => { channel.port1.onmessage = event => resolve(event.data); });
        document.querySelector('iframe').contentWindow.postMessage(
          { type: 'onebridge-action', method: 'identity' }, origin, [channel.port2]);
        return result;
      }, api);
      assert.deepEqual(identity, { ok: true, data: state === 'guest'
        ? { email: '', username: '' } : { email: 'lin@example.com', username: 'Lin' } });
      assert.deepEqual(authRequests, state === 'guest' ? [] : state === 'member' ? ['me'] : ['me', 'refresh', 'me']);
      assert.deepEqual(unexpected, []);
      assert.deepEqual(errors, []);
    } finally { await context.close(); }
  }
  console.log('PASS | production session iframe CSP, guest, member, token rotation, no third-party requests');
} finally { await browser.close(); }
