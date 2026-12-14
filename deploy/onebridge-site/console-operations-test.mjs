import assert from 'node:assert/strict';
import {
  mkdir,
  writeFile
} from 'node:fs/promises';
import {
  join
} from 'node:path';
import {
  chromium
} from 'playwright-core';

async function run() {
  const origin = new URL(process.env.ONEBRIDGE_E2E_ORIGIN || 'http://127.0.0.1:54891');
  assert.ok(['127.0.0.1', 'localhost', '[::1]'].includes(origin.hostname), 'Use a disposable loopback installation');
  const password = process.env.ONEBRIDGE_E2E_PASSWORD;
  assert.ok(password, 'A fixture password is required');
  const output = process.env.ONEBRIDGE_E2E_EVIDENCE;
  const report = {
    view: '1440×900',
    checks: []
  };
  if (output) await mkdir(output, {
    recursive: true
  });
  const browser = await chromium.launch({
    headless: true,
    ...(process.env.CHROME_BIN ? {
      executablePath: process.env.CHROME_BIN
    } : {})
  });
  async function rest(path, session, method = 'GET', body) {
    const response = await fetch(new URL(path, origin), {
      method,
      redirect: 'manual',
      headers: {
        'Content-Type': 'application/json',
        ...(session ? {
          Authorization: 'Bearer ' + session.access_token
        } : {})
      },
      ...(body ? {
        body: JSON.stringify(body)
      } : {})
    });
    const data = response.headers.get('content-type')?.includes('application/json') ? await response.json() : null;
    return {
      status: response.status,
      value: data?.data,
      location: response.headers.get('location')
    };
  }
  async function actor(email) {
    const login = await rest('/api/v1/auth/login', null, 'POST', {
      email,
      password
    });
    assert.equal(login.status, 200, 'Fixture sign-in');
    const session = login.value;
    assert.ok(session?.access_token);
    const context = await browser.newContext({
      viewport: {
        width: 1440,
        height: 900
      },
      locale: 'zh-CN',
      permissions: ['clipboard-read', 'clipboard-write']
    });
    const errors = [];
    context.on('page', p => p.on('pageerror', e => errors.push(e.name)));
    await context.addInitScript(({
      origin,
      session
    }) => {
      if (location.origin !== origin || self !== top || sessionStorage.getItem('fixture-session')) return;
      localStorage.setItem('auth_token', session.access_token);
      localStorage.setItem('refresh_token', session.refresh_token);
      localStorage.setItem('auth_user', JSON.stringify(session.user));
      localStorage.setItem('token_expires_at', String(Date.now() + session.expires_in * 1000));
      localStorage.setItem('onebridge.console.lang', 'zh');
      sessionStorage.setItem('fixture-session', '1');
    }, {
      origin: origin.origin,
      session
    });
    const page = await context.newPage();
    await page.goto(new URL('/dashboard', origin).href);
    const frame = page.frameLocator('iframe[title="OneBridge"]');
    await frame.getByRole('button', {
      name: '账户总览',
      exact: true
    }).waitFor();
    return {
      context,
      page,
      frame,
      session,
      errors
    };
  }
  const screenshot = async (page, name, mask = []) => {
    if (output) await page.screenshot({
      path: join(output, name + '.png'),
      mask,
      maskColor: '#E8E6DF',
      animations: 'disabled'
    });
  };
  const check = (name, details = {}) => {
    report.checks.push({
      name,
      ...details
    });
    console.log('PASS', name);
  };
  const wait = async fn => {
    const until = Date.now() + 16000;
    do {
      const value = await fn();
      if (value) return value;
      await new Promise(r => setTimeout(r, 150));
    } while (Date.now() < until);
    throw Error('Observable state did not arrive in time');
  };
  const balance = async who => BigInt((await rest('/api/v1/client/billing/summary', who)).value.available_units);
  try {
    const admin = await actor(process.env.ONEBRIDGE_E2E_OPERATOR || 'operator@example.test');
    const member = await actor(process.env.ONEBRIDGE_E2E_MEMBER || 'member@example.test');
    const f = member.frame,
      a = admin.frame;
    assert.equal((await rest('/api/v1/client/announcements/read-all', member.session, 'POST', {})).status, 200);
    for (const path of ['/admin/accounts', '/subscriptions', '/monitor', '/keys', '/admin/proxies']) {
      const raw = await rest(path, member.session);
      assert.equal(raw.status, 302);
      assert.match(raw.location, /^\/dashboard/);
      await member.page.goto(new URL(path, origin).href);
      await member.page.waitForURL(u => u.pathname === '/dashboard' && !u.searchParams.has('operations'));
      await f.getByRole('button', {
        name: '账户总览',
        exact: true
      }).waitFor();
      assert.equal(await f.getByRole('tab', {
        name: '管理员端'
      }).count(), 0);
      assert.equal(await f.getByRole('link', {
        name: '高级运维后台 ↗'
      }).count(), 0);
      assert.doesNotMatch(await f.locator('body').innerText(), /\$|v0\.2\.27|渠道状态|我的订阅/);
    }
    for (const path of ['/api/admin/commerce/codes?kind=redemption', '/api/v1/admin/announcements', '/api/v1/announcements', '/api/v1/subscriptions', '/api/v1/keys', '/api/v1/payment/config', '/api/v1/model-plaza', '/api/v1/pages/fixture']) {
      assert.equal((await rest(path, member.session)).status, 403, 'Member API boundary ' + path);
    }
    assert.equal((await rest('/api/admin/commerce/codes?kind=coupon', null)).status, 401);
    await screenshot(member.page, 'member-dashboard');
    check('member: five native URLs redirect to the commercial dashboard; protected APIs reject unauthorised roles');
    const extra = await actor(process.env.ONEBRIDGE_E2E_UNLISTED_ADMIN || 'other@example.test');
    assert.equal((await rest('/api/admin/commerce/codes?kind=redemption', extra.session)).status, 403);
    assert.equal(await extra.frame.getByRole('tab', {
      name: '管理员端'
    }).count(), 0);
    await extra.context.close();
    await a.getByRole('tab', {
      name: '管理员端'
    }).click();
    await a.getByRole('button', {
      name: '公告管理',
      exact: true
    }).waitFor();
    assert.equal(await a.locator('aside:visible nav button').count(), 5);
    const advanced = a.getByRole('link', {
      name: '高级运维后台 ↗'
    });
    assert.equal(await advanced.getAttribute('target'), '_blank');
    assert.equal(await advanced.getAttribute('rel'), 'noopener noreferrer');
    const newPage = admin.context.waitForEvent('page');
    await advanced.click();
    const native = await newPage;
    await native.waitForURL(u => u.pathname === '/admin/accounts');
    await native.locator('main').waitFor();
    await wait(async () => /账号|账户|Accounts/i.test(await native.locator('main').innerText()) && !await native.locator('iframe[title="OneBridge"]').count());
    await native.getByRole('link', {name: '人民币钱包'}).waitFor();
    assert.doesNotMatch(await native.locator('header').innerText(), /\$0\.00/);
    await screenshot(native, 'operator-native-accounts');
    await native.close();
    check('operator: five commercial destinations and a separately authenticated native accounts tab');
    await a.getByRole('button', {
      name: '公告管理',
      exact: true
    }).click();
    const title = '开发工具更新 ' + Date.now(),
      body = '桌面客户端已更新，可以继续使用现有配置。';
    const nativeNotices = '/api/v1/admin/announcements';
    const createNotice = async (label, fields = {}) => {
      const result = await rest(nativeNotices, admin.session, 'POST', {
        title: label,
        content: body,
        category: 'service',
        notify_mode: 'silent',
        status: 'active',
        ...fields
      });
      assert.equal(result.status, 200, 'Fixture notice creation');
      return result.value.id;
    };
    const now = Math.floor(Date.now() / 1000);
    const hidden = await Promise.all([
      createNotice(title + ' 草稿', {
        status: 'draft'
      }),
      createNotice(title + ' 定时', {
        starts_at: now + 3600
      }),
      createNotice(title + ' 已过期', {
        starts_at: now - 7200,
        ends_at: now - 3600
      }),
    ]);
    const visible = await rest('/api/v1/client/announcements', member.session);
    assert.equal(visible.value.items.some(n => hidden.includes(n.id)), false);
    for (const id of hidden) assert.equal((await rest('/api/v1/client/announcements/' + id + '/read', member.session, 'POST', {})).status, 404);
    await a.locator('#view-announcements [data-create]').click();
    await a.locator('#ann-title-input').fill(title);
    await a.locator('#ann-cat-input').click();
    await a.locator('#ann-categories').getByText('功能升级').click();
    await a.locator('#ann-body-input').fill(body);
    await a.locator('[data-draft]').click();
    const announceRow=a.locator('#admin-ann-tbody').getByText(title,{exact:true}).locator('../..');
    await announceRow.getByText('草稿',{exact:true}).waitFor();
    await announceRow.getByRole('button',{name:'发布'}).click();
    await announceRow.getByText('已发布').waitFor();
    await f.locator('#notice-dot').waitFor({
      state: 'visible'
    });
    await f.locator('#notice-bell').click();
    await f.getByRole('button', {
      name: title
    }).waitFor();
    await screenshot(member.page, 'member-unread');
    await screenshot(admin.page, 'operator-announcements');
    await f.getByRole('button', {name:title, exact:true}).click();
    await f.getByText(body, {
      exact: true
    }).waitFor();
    await f.locator('#notice-dot').waitFor({
      state: 'hidden'
    });
    await screenshot(member.page, 'member-announcement');
    await member.page.reload();
    await f.locator('#notice-bell').click();
    await f.getByRole('button', {
      name: title
    }).waitFor();
    assert.equal(await f.locator('#notice-dot').isVisible(), false);
    const notices = (await rest('/api/v1/client/announcements', member.session)).value.items,
      record = notices.find(n => n.title === title);
    assert.equal(record.category, 'desktop');
    assert.equal(record.read, true);
    assert.deepEqual(Object.keys(record).sort(), ['id', 'category', 'title', 'content', 'read', 'published_at'].sort());
    await announceRow.getByRole('button', {
      name: '下线'
    }).click();
    await f.getByRole('button', {
      name: title
    }).waitFor({
      state: 'hidden'
    });
    await f.locator('#notice-bell').click();
    const bulk = [await createNotice(title + ' 服务一'), await createNotice(title + ' 服务二')];
    await f.locator('#notice-dot').waitFor({
      state: 'visible'
    });
    await f.locator('#notice-bell').click();
    await f.getByRole('button', {
      name: '全部已读'
    }).click();
    await f.locator('#notice-dot').waitFor({
      state: 'hidden'
    });
    await member.page.reload();
    await f.getByRole('button', {
      name: '账户总览',
      exact: true
    }).waitFor();
    const afterRead = (await rest('/api/v1/client/announcements', member.session)).value.items;
    assert.deepEqual(afterRead.filter(n => bulk.includes(n.id)).map(n => [n.id, n.read]), [
      [bulk[1], true],
      [bulk[0], true]
    ]);
    const otherRead = (await rest('/api/v1/client/announcements', admin.session)).value.items;
    assert.ok(otherRead.filter(n => bulk.includes(n.id)).every(n => !n.read), 'Read receipts belong to the reader');
    for (const id of bulk) assert.equal((await rest(nativeNotices + '/' + id, admin.session, 'PUT', {
      status: 'archived'
    })).status, 200);
    check('announcement: effective dates, draft exclusion, publication order, individual and bulk reads persist by user, withdrawal');
    await a.getByRole('button', {
      name: '兑换码与优惠码',
      exact: true
    }).click();
    const issue = async (count,value) => {
      await a.locator('#view-codes [data-create]').click();
      await a.locator('#code-amt-input').fill(value);
      await a.locator('#code-qty-input').fill(String(count));
      await a.locator('#code-note-input').fill('本机验收');
      await a.locator('#code-modal button[type=submit]').click();
      await a.locator('#code-modal').waitFor({state:'hidden'});
      await a.locator('#admin-codes-tbody [data-op=copy]').first().waitFor();
      await a.locator('#copy-usable').click();
      await a.getByText('已复制。',{exact:true}).waitFor();
      return (await admin.page.evaluate(()=>navigator.clipboard.readText())).split('\n');
    };
    const codes=await issue(2,'20');
    assert.equal(codes.length,2);
    assert.equal(new Set(codes).size,2);
    assert.ok(!((await a.locator('#admin-codes-tbody').innerText()).includes(codes[0])));
    await screenshot(admin.page, 'operator-codes', [a.locator('#admin-codes-tbody')]);
    const before = await balance(member.session);
    await f.getByRole('button', {
      name: '透明账单',
      exact: true
    }).click();
    await f.getByRole('button', {
      name: '兑换充值码',
      exact: true
    }).click();
    await f.getByLabel('兑换码', {
      exact: true
    }).fill(codes[0]);
    await f.getByRole('button', {
      name: '确认兑换',
      exact: true
    }).click();
    await wait(async () => await balance(member.session) === before + 2000000000n);
    await f.locator('#redeem-history-list').getByText('+¥20.00', {
      exact: true
    }).first().waitFor();
    assert.doesNotMatch(await f.locator('body').innerText(), /\$|v0\.2\.27|渠道状态|我的订阅/);
    const history = (await rest('/api/v1/client/codes/history', member.session)).value;
    assert.equal(history[0].kind, 'redemption');
    assert.equal(history[0].credited_units, '2000000000');
    await screenshot(member.page, 'member-ledger');
    await f.locator('#btn-topup-header').click();
    await f.getByRole('button', {
      name: '使用兑换码 / 优惠码'
    }).click();
    await f.locator('#coupon-area').getByRole('button', {
      name: '兑换充值码',
      exact: true
    }).click();
    await f.getByLabel('兑换码', {
      exact: true
    }).fill(codes[0]);
    await f.getByRole('button', {
      name: '确认兑换',
      exact: true
    }).click();
    await f.locator('#redeem-modal').waitFor({
      state: 'hidden'
    });
    await f.getByText('此码此前已入账 ¥20.00', {exact:true}).waitFor();
    const after = await balance(member.session);
    assert.equal(after, before + 2000000000n);
    const replayHistory = (await rest('/api/v1/client/codes/history', member.session)).value;
    assert.deepEqual(replayHistory, history);
    check('redemption: ¥20 added once, visible in both wallet and ledger; both user entry points work', {
      before_units: before.toString(), after_units: after.toString(), credited_units: (after - before).toString(),
      ledger_rows_after_retry: replayHistory.length
    });
    const list = async (kind, state) => (await rest('/api/admin/commerce/codes?kind=' + kind + '&state=' + state, admin.session)).value.items;
    const unused = (await list('redemption', 'unused')).find(c => c.suffix === codes[1].slice(-6));
    assert.ok(unused);
    await a.locator('[data-cfilter=unused]').click();
    const row=a.locator('#admin-codes-tbody tr').filter({hasText:codes[1].slice(-6)});
    await row.getByRole('button',{name:'作废'}).click();
    await row.getByRole('button',{name:'确认作废'}).click();
    await wait(async () => (await list('redemption', 'void')).some(c => c.id === unused.id));
    await a.getByRole('button', {
      name: '优惠码',
      exact: true
    }).click();
    const [coupon]=await issue(1,'25');
    await f.locator('#btn-topup-header').click();
    await f.locator('[data-product="cny-20"]').click();
    await f.getByRole('button', {
      name: '使用兑换码 / 优惠码'
    }).click();
    await f.getByLabel('本次充值优惠码').fill(coupon);
    await f.getByText('优惠后实付 ¥15.00', {
      exact: true
    }).waitFor();
    await screenshot(member.page, 'member-coupon-quote', [f.getByLabel('本次充值优惠码')]);
    check('coupon: 25% off ¥20 quotes ¥15.00; unused redemption can be voided');
    assert.deepEqual([...admin.errors, ...member.errors], []);
    check('no uncaught browser errors');
    if (output) await writeFile(join(output, 'browser.json'), JSON.stringify(report, null, 2) + '\n');
  } finally {
    await browser.close();
  }
}
await run();
