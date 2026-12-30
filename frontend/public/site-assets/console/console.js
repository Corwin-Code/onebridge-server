'use strict';
const $ = id => document.getElementById(id);
const all = query => Array.from(document.querySelectorAll(query));
const set = (id, value) => {
  $(id).textContent = value ?? '—';
};
const state = {
  role: 'user',
  lang: localStorage.getItem('onebridge.console.lang') === 'en' ? 'en' : 'zh',
  userTab: 'overview',
  adminTab: 'chats',
  products: [],
  managementView: ''
};
const esc = value => String(value ?? '—').replace(/[&<>"']/g, c => ({
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;'
} [c]));
const label = (zh, en) => state.lang === 'zh' ? zh : en;
const tools = {
  claude_code: 'Claude Code',
  codex_cli: 'Codex (CLI / Desktop)',
  workbuddy: 'WorkBuddy',
  universal: 'API'
};

// Monetary values travel as integer 10^-8 CNY strings. Round once, before
// converting to text, even when a wallet exceeds Number.MAX_SAFE_INTEGER.
function units(v, display = 'micro') {
  if (!/^-?\d+$/.test(v ?? '')) return '—';
  const n = BigInt(v), absolute = n < 0n ? -n : n;
  const digits = display === 'precision' ? 6 : display === 'micro' && absolute < 1000000n ? 4 : 2;
  const divisor = 10n ** BigInt(8 - digits);
  const rounded = (absolute + divisor / 2n) / divisor;
  if (display === 'micro' && absolute > 0n && !rounded) return '< ¥0.0001';
  const str = rounded.toString().padStart(digits + 1, '0');
  const fraction = str.slice(-digits);
  return (n < 0n ? '−¥' : '¥') + str.slice(0, -digits) + '.' +
    (display === 'precision' ? fraction : fraction.replace(/0+$/, '').padEnd(2, '0'));
}
const fen = value => units(BigInt(value) * 1000000n);

function date(value, time = false) {
  if (!value) return '—';
  const d = new Date(value);
  if (!Number.isFinite(+d)) return '—';
  return new Intl.DateTimeFormat('sv-SE', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    ...(time ? {
      hour: '2-digit',
      minute: '2-digit'
    } : {})
  }).format(d);
}
const emptyRow = (count, copy) =>
  `<tr><td colspan="${count}" class="py-6 text-center text-xs text-[#8A8882]">${esc(copy)}</td></tr>`;
let port, chart, toastTimer, pendingRecharge = false;

function act(name, fields = {}) {
  port?.postMessage({
    name,
    fields
  });
}

function showToast(msg) {
  clearTimeout(toastTimer);
  set('toast', msg);
  $('toast').classList.remove('hidden');
  toastTimer = setTimeout(() => $('toast').classList.add('hidden'), 3000);
}

function renderIdentity() {
  const person = state.person || {},
    name = person.username?.trim() || person.email?.split('@')[0] || '';
  const role = state.isAdmin ? label('系统管理员', 'Administrator') : label('普通用户', 'Member');
  for (const id of ['profile-nickname', 'header-nickname', 'dropdown-nickname']) set(id, name);
  for (const id of ['profile-role', 'dropdown-role']) set(id, role);
  for (const id of ['profile-email', 'dropdown-email']) set(id, person.email);
  $('dropdown-email').title = person.email || '';
  for (const id of ['header-avatar', 'profile-avatar']) {
    set(id, Array.from(name)[0]?.toUpperCase() || '');
    if (/^data:image\/(?:png|jpeg|webp);base64,/.test(person.avatar)) {
      const image = new Image();
      image.alt = '';
      image.className = 'rounded-full object-cover w-full h-full';
      image.src = person.avatar;
      $(id).replaceChildren(image);
    }
  }
  $('avatar-reset').hidden = !person.avatar;
  set('avatar-upload', person.avatar ? label('更换头像', 'Change photo') : label('上传头像', 'Upload photo'));
  set('profile-status', person.status === 'active' ? label('正常', 'Active') : label('受限', 'Restricted'));
  set('profile-date', label('注册于 ', 'Joined ') + (person.created ? new Date(person.created).toLocaleDateString(state.lang ===
    'zh' ? 'zh-CN' : 'en', {
      year: 'numeric',
      month: 'long',
      day: 'numeric'
    }) : '—'));
  for (const provider of ['google', 'github']) {
    const binding = person.bindings?.[provider],
      linked = binding?.bound === true;
    const pill = $(provider + '-status-pill'),
      button = $(provider + '-bind-btn');
    pill.className = 'px-2 py-0.5 rounded-full text-[11px] font-medium ' + (linked ? 'bg-[#ECFDF5] text-[#047857]' :
      'bg-[#F4F3EE] text-[#6E6D68]');
    pill.textContent = linked ? label('已绑定', 'Linked') : label('未绑定', 'Not linked');
    button.textContent = linked ? label('解除绑定', 'Unlink') : label('绑定账号', 'Link account');
    button.disabled = linked && !binding.can_unbind;
    const brand = provider === 'google' ? 'Google' : 'GitHub';
    set(provider + '-note', linked ? (binding.email || label('已启用快捷登录', 'Quick sign-in enabled')) : label('绑定后支持使用 ' + brand +
      ' 一键登录官网与桌面端', 'Link ' + brand + ' to sign in on the web and desktop.'));
  }
  const settings = person.alerts;
  $('threshold-input').value = ((settings?.threshold_fen ?? 5000) / 100).toFixed(2);
  alertMode(settings?.enabled === true);
}

function alertMode(enabled) {
  $('low-balance-switch').setAttribute('aria-checked', String(enabled));
  $('threshold-input').disabled = !enabled;
  $('threshold-input').parentElement.classList.toggle('opacity-50', !enabled);
}

function invoice(order) {
  const action = (kind, title) =>
    `<button type="button" class="text-xs font-medium text-[#0F766E] hover:underline" data-invoice="${kind}" data-order="${esc(order.order_id)}">${title}</button>`;
  if (order.invoice_state === 'issued') return action('view', label('查看发票', 'View invoice')) + ' ' + action('download', label(
    '下载', 'Download'));
  if (order.invoice_state === 'requested') return label('已申请，等待开票', 'Requested');
  if (order.invoice_state === 'review') return label('退款变动，待复核', 'Refund under review');
  if (order.invoice_eligible) return action('apply', label('开具电子发票', 'Request invoice'));
  return '';
}
const fundMethod = method => method === 'wechat_native' ? label('微信支付', 'WeChat Pay') : label('支付宝', 'Alipay');
const paidOrder = o => ['credited', 'partially_refunded', 'refunded'].includes(o.state);

function overview() {
  const {
    summary = {}, activity = {}, commission = {}, referral = {}, orders = [], ledger = [], keys = [], redemptions = []
  } = state;
  trend('overview');
  set('month-spent', units(activity.spent_units));
  set('monthly-calls', label('共 ' + (activity.request_count ?? '—') + ' 次模型调用', (activity.request_count ?? '—') +
  ' model calls'));
  set('saved', label('缓存命中已节省 ', 'Cache savings ') + units(activity.savings_units));
  set('overview-referral', units(commission.available_units));
  set('invite-count', label('已邀请 ' + (referral.aff_count ?? '—') + ' 位开发者', (referral.aff_count ?? '—') + ' developers invited'));
  $('u-trial').hidden = !state.profile?.capabilities?.includes('trial');
  $('tools-list').innerHTML = ['claude_code', 'codex_cli', 'workbuddy'].map(id => {
    const assigned = keys.find(k => k.tool === id && k.status === 'active');
    const used = ledger.find(x => x.tool === id);
    const active = !!(assigned || used && keys.some(k => k.tool === 'universal' && k.status === 'active'));
    const summary = used ? label('最近调用：', 'Last call: ') + date(used.occurred_at, true) + ' · ' + used.model :
      assigned ? assigned.label || label('已绑定设备', 'Device linked') : label('查看接入指引，配置工具并开始使用。',
        'Follow the guide to connect this tool.');
    return `<div class="flex items-center justify-between gap-3 rounded-xl border border-[#ECEAE3] bg-[#FAF9F5] p-4">
     <div class="min-w-0"><div class="flex flex-wrap items-center gap-2"><span class="text-sm font-semibold text-[#141413]">${tools[id]}</span>
     <span class="px-2 py-0.5 rounded-full text-[11px] font-medium ${active?'bg-[#ECFDF5] text-[#047857]':'bg-[#F0EFE9] text-[#6E6D68]'}">${active?label('已接入','Connected'):label('待接入','Not connected')}</span></div>
     <p class="text-xs text-[#6E6D68] mt-1 truncate">${esc(summary)}</p></div>
     <button type="button" data-action="${active?'keys':'guide'}" class="shrink-0 text-xs font-medium text-[#0F766E] hover:underline">${active?label('管理密钥','Manage keys'):label('查看指引 →','View guide →')}</button></div>`;
  }).join('');
  const recent = [
    ...ledger.map(x => [x.occurred_at, x.model + ' · ' + (tools[x.tool] || 'API'), (Number(x.charged_units) > 0 ? '−' : '') + units(x.charged_units)]),
    ...orders.filter(paidOrder).map(x => [x.updated_at, fundMethod(x.method) + label('充值', ' top-up'), '+' + fen(x.net_fen ?? x
      .amount_fen), invoice(x)]),
    ...redemptions.map(x => [x.occurred_at, label('兑换码入账', 'Code redeemed'), '+' + units(x.credited_units)])
  ].sort((a, b) => Date.parse(b[0]) - Date.parse(a[0])).slice(0, 4);
  $('activity-list').innerHTML = recent.map(([time, name, value, action]) =>
    `<div class="flex items-center justify-between gap-3 py-3">
   <div class="min-w-0"><p class="truncate text-sm font-medium text-[#141413]">${esc(name)}</p><p class="text-xs text-[#8A8882] mt-1">${date(time,true)} ${action||''}</p></div>
   <span class="font-mono-num text-sm font-medium ${value.startsWith('+')?'text-[#0F766E]':'text-[#141413]'}">${value}</span></div>`).join('') || label('暂无账户动态', 'No activity yet');
}

function billing() {
  const refunds = {
    refunded: label('已退款', 'Refunded'),
    partially_refunded: label('部分退款', 'Partially refunded'),
    credited: label('已入账', 'Credited'),
    expired: label('已过期', 'Expired'),
    paid_pending_credit: label('等待入账', 'Processing')
  };
  $('order-list').innerHTML = state.orders.map(x => {
    const ref = ['credited', 'partially_refunded'].includes(x.state) ?
      `<button data-refund="${esc(x.order_id)}" class="text-xs hover:underline">${label('申请退款','Request refund')}</button>` :
      '';
    return `<div class="flex flex-wrap items-center justify-between gap-3 py-3 text-xs text-[#6E6D68]"><div class="min-w-0"><p class="text-sm font-medium text-[#141413]">${fundMethod(x.method)} · ${fen(x.amount_fen)}</p>
   <p class="mt-1">${date(x.updated_at,true)} · ${refunds[x.state]||label('待付款','Awaiting payment')}</p><p class="break-all">${esc(x.order_id)}</p></div>
   <div class="flex gap-2 items-center">${invoice(x)} ${ref}</div></div>`;
  }).join('') || label('暂无充值订单', 'No top-up orders yet');
  consoleCommerce.redemptions($('redeem-history-list'), state.redemptions);
  const selector = $('billing-model-filter'),
    current = selector.value;
  const models = [...new Set(state.ledger.map(x => x.model))];
  selector.replaceChildren(new Option(label('全部模型', 'All models'), 'all'), ...models.map(m => new Option(m, m)));
  if (models.includes(current)) selector.value = current;
  renderUsage();
  trend('billing');
}

function trend(tab) {
  chart?.destroy();
  $('view-' + tab).append($('trend-panel'));
  const daily = state.activity?.daily || [];
  chart = new Chart($('billingTrendChart'), {
    type: 'bar',
    data: {
      labels: daily.map(d => String(d.day).slice(5, 10).replace('-', '/')),
      datasets: ['spent_units', 'savings_units'].map((key, i) => ({
        label: i ? label('缓存节省 (¥)', 'Savings (¥)') : label('实付消耗 (¥)', 'Spend (¥)'),
        data: daily.map(d => d[key] == null ? null : Number(d[key]) / 1e8),
        backgroundColor: i ? '#0F766E' : '#141413',
        borderRadius: 6,
        maxBarThickness: 24
      }))
    },
    options: {
      responsive: true,
      maintainAspectRatio: false,
      plugins: {
        tooltip: {
          callbacks: {
            label: ({dataset, datasetIndex, dataIndex}) =>
              dataset.label + '  ' + units(daily[dataIndex][datasetIndex ? 'savings_units' : 'spent_units'])
          }
        },
        legend: {
          display: false
        }
      },
      scales: {
        x: {
          grid: {
            display: false
          },
          ticks: {
            color: '#6E6D68',
            font: {
              size: 11
            }
          }
        },
        y: {
          beginAtZero: true,
          grid: {
            color: '#F0EFE9'
          },
          ticks: {
            color: '#6E6D68',
            font: {
              size: 11
            },
            callback: v => '¥' + v
          }
        }
      }
    }
  });
}

function labelRows(id) {
  const body = $(id);
  const headings = body.closest('table').querySelectorAll('th');
  for (const row of body.rows) {
    for (const cell of row.cells) cell.dataset.label = headings[cell.cellIndex]?.textContent.trim() || '';
  }
}

function renderUsage() {
  const filter = $('billing-model-filter').value;
  $('usage-table-body').innerHTML = state.ledger.filter(x => filter === 'all' || x.model === filter).map(x =>
    `
   <tr class="hover:bg-[#FAF9F5]/80">
   <td class="py-3 pr-4 text-xs text-[#6E6D68] whitespace-nowrap" title="${esc(x.request_id)}">${date(x.occurred_at,true)}</td>
   <td class="py-3 px-4"><span class="font-medium text-[#141413]">${esc(x.model)}</span><span class="ml-2 text-xs text-[#8A8882]">${tools[x.tool]||'API'}</span></td>
   <td class="py-3 px-4 text-right font-mono-num text-xs text-[#5A5954]">${[x.input_tokens,x.cache_read_tokens,x.cache_creation_tokens,x.output_tokens].map(n=>n==null?'—':Number(n).toLocaleString('en-US')).join(' / ')}</td>
   <td class="py-3 px-4 text-right font-mono-num font-medium text-[#141413]">${units(x.charged_units)}</td>
   <td class="py-3 pl-4 text-right"><span class="text-xs text-[#0F766E]">${x.charged_units!=null?label('已结算','Settled'):label('处理中','Processing')}</span></td></tr>`).join('') || emptyRow(5, label('暂无消费记录', 'No usage yet'));
  labelRows('usage-table-body');
}

function renderKeys() {
  $('keys-table-body').innerHTML = state.keys.map(k => {
    const actions = k.status === 'active' ?
      `<button data-rot-k="${esc(k.binding_id)}" class="text-xs font-medium text-[#0F766E] hover:underline">${label('轮换','Rotate')}</button>
     <button data-rev-k="${esc(k.binding_id)}" class="text-xs font-medium text-[#B91C1C] hover:underline">${label('吊销','Revoke')}</button>` :
      k.status === 'revoked' ? label('已吊销', 'Revoked') : label('已过期', 'Expired');
    return `<tr class="hover:bg-[#FAF9F5]/80"><td class="py-3.5 pr-4 font-medium break-all">${esc(k.label||tools[k.tool])}</td>
     <td class="py-3.5 px-4 font-mono-num text-xs">${k.key_prefix?esc(k.key_prefix)+'••••':label('历史密钥','Legacy key')}</td>
     <td class="py-3.5 px-4 text-xs text-[#6E6D68]">${date(k.created_at)}</td><td class="py-3.5 px-4 text-xs text-[#6E6D68]">${k.last_used_at?date(k.last_used_at,true):label('尚未使用','Not yet used')}</td>
     <td class="py-3.5 pl-4 text-right space-x-2 whitespace-nowrap text-xs">${actions}</td></tr>`;
  }).join('') || emptyRow(5, label('尚未创建密钥', 'No keys yet'));
  labelRows('keys-table-body');
}

let family = 'all';

window.addEventListener('onebridge-pricing',({detail})=>{
  state.catalog=detail;
  if(state.userTab==='pricing')pricing();
});

function pricing() {
  const catalog = state.catalog;
  const rows = catalog?.items || [];
  const empty = $('price-empty');
  empty.hidden = rows.length > 0;
  $('price-filters').hidden = $('price-table').hidden = !rows.length;
  if (!rows.length) {
    family = 'all';
    $('price-filters').replaceChildren();
    $('console-pricing-body').replaceChildren();
    empty.textContent = catalog === null ? label('价目暂时无法加载，请刷新重试。', 'Prices could not be loaded. Refresh to retry.') :
      catalog ? label('精选模型接入中', 'Selected models coming soon') : label('正在获取价目…', 'Loading prices…');
    if(catalog!==undefined){
      const title=document.createElement('span'),link=document.createElement('button');
      title.textContent=empty.textContent;
      link.type='button';link.dataset.catalogChat='';
      link.className='text-[#0F766E] font-semibold';
      link.textContent=label('在线咨询','Live chat');
      empty.replaceChildren(title,link);
    }
    return;
  }
  family = window.onebridgeFamilyFilters($('price-filters'), rows, family, 'priceFilter', label('全部', 'All'));
  const visible = rows.filter(m => family === 'all' || m.family === family);

  function notes(model) {
    const lines = window.onebridgePriceNotes(model, state.lang === 'en');
    return lines.length ? `<tr class="price-note"><td colspan="7">${lines.map(line => `<p>${esc(line)}</p>`).join('')}</td></tr>` : '';
  }
  function price(value, accent = false) {
    return `<td class="py-3.5 px-3 text-right font-mono-num whitespace-nowrap ${accent?'text-[#0F766E]':'text-[#141413]'}">${value==null?'—':'¥'+esc(value)}</td>`;
  }
  $('console-pricing-body').innerHTML = visible.map(m => `
  <tr class="hover:bg-[#FAF9F5]/80">
    <td class="py-3.5 pr-3 font-medium text-[#141413] break-words">${esc(m.display_name||m.model_id)}</td>
    <td class="py-3.5 px-3 text-xs text-[#6E6D68]">${esc(m.family)}</td>
    ${price(m.input_price_cny)}${price(m.cache_read_price_cny,true)}${price(m.cache_write_price_cny)}${price(m.output_price_cny)}
    <td class="py-3.5 pl-3 text-right text-xs text-[#6E6D68]">${(m.tools||[]).map(k=>tools[k]||esc(k)).join(' · ')}</td>
  </tr>${notes(m)}`).join('');
  const headings=all('#price-table th');
  for(const td of all('#console-pricing-body tr:not(.price-note) td')) td.dataset.label=headings[td.cellIndex].textContent;

}

function referrals() {
  const b = state.commission || {},
    ref = state.referral || {};
  set('referral-count', ref.aff_count);
  if (state.lang === 'zh' && ref.aff_count != null) {
    const unit = document.createElement('span');
    unit.className = 'text-xs font-normal text-[#6E6D68]';
    unit.textContent = ' 人';
    $('referral-count').append(unit);
  }
  set('referral-earned', units(b.total_units));
  set('referral-available', units(b.available_units));
  state.inviteURL = ref.aff_code ? 'https://onebridge.site/?ref=' + encodeURIComponent(ref.aff_code) : '';
  set('referral-url-text', state.inviteURL || label('暂未获取邀请链接', 'Link unavailable'));
  document.querySelector('[data-action=copy]').disabled = !state.inviteURL;
  $('transfer-commission').disabled = BigInt(b.available_units || 0) < 1000000000n;
  const notes = [];
  if (b.currency_review_required) notes.push(label('历史返佣正在核对。', 'Previous rewards are under review.'));
  if (BigInt(b.pending_offset_units || 0) > 0n) notes.push(label('后续返佣将抵扣退款差额 ', 'Refunds deducted from future rewards: ') +
    units(b.pending_offset_units));
  $('commission-info').hidden = !notes.length;
  set('commission-info', notes.join(' '));
  $('invites').innerHTML = (b.items || []).map(r =>
    `<tr class="text-xs"><td class="py-3 pr-2">${esc(r.invitee)}</td><td class="py-3 text-[#6E6D68]">${date(r.joined_at)}</td><td class="py-3 text-[#0F766E]">${BigInt(r.earned_units)>0?label('已充值','Funded'):label('已注册','Registered')}</td><td class="py-3 text-right font-mono-num">${units(r.earned_units)}</td></tr>`
    ).join('') || emptyRow(4, label('暂无邀请记录', 'No invitations yet'));
}

function openModal(id) {
  closeModal();
  const modal = $(id);
  modal.classList.remove('hidden');
  modal.querySelector('input')?.focus();
}

function closeModal() {
  consoleCommerce.resetCheckout();
  for (const el of all('[role=dialog]')) if (!el.closest('#managed-content')) el.classList.add('hidden');
  $('password-form').reset();
  $('redeem-code-input').value = '';
  $('coupon-area').replaceChildren();
  $('modal-box').replaceChildren();
}
const tiers = all('#tier-list button');

function recharge(method, selected) {
  const products = state.products.filter(p => tiers.some(t => t.dataset.fen === String(p.amount_cny_fen)));
  const methods = ['wechat_native', 'alipay_qr'].filter(m => products.some(p => p.methods.includes(m)));
  if (!methods.includes(method)) method = methods[0];
  const offers = products.filter(p => p.methods.includes(method));
  const byAmount = new Map(offers.map(p => [String(p.amount_cny_fen), p.product_id]));
  // A product's credit beyond what is paid for it is its top-up bonus.
  const gifts = new Map(offers.map(p => [String(p.amount_cny_fen),
    /^\d+$/.test(p.grant_units ?? '') ? BigInt(p.grant_units) - BigInt(p.amount_cny_fen) * 1000000n : 0n]));
  if (!byAmount.has(selected)) selected = byAmount.has('10000') ? '10000' : tiers.find(t => byAmount.has(t.dataset.fen))?.dataset.fen;
  const product = byAmount.get(selected);
  const box = $('payment-methods');
  box.hidden = !methods.length;
  box.innerHTML = methods.map(m =>
    `<button data-method="${esc(m)}" type="button" class="rounded-xl border px-3 py-2 ${method===m?'border-[#0F766E] text-[#0F766E]':'border-[#E5E3DC]'}">${fundMethod(m)}</button>`
    ).join('');
  box.onclick = e => {
    if (e.target.dataset.method) recharge(e.target.dataset.method, selected);
  };
  for (const el of tiers) {
    const f = el.dataset.fen;
    el.disabled = !byAmount.has(f);
    el.setAttribute('aria-pressed', String(f === selected));
    if (el.disabled) delete el.dataset.product;
    else el.dataset.product = byAmount.get(f);
    el.querySelector('span')?.remove();
    if (gifts.get(f) > 0n) {
      const gift = document.createElement('span');
      gift.textContent = label('送 ', '+ ') + units(String(gifts.get(f)));
      el.append(gift);
    }
    el.onclick = () => recharge(method, f);
  }
  const pay = $('m-pay'),
    area = $('coupon-area');
  area.hidden = !product;
  area.replaceChildren();
  pay.disabled = !product;
  pay.onclick = null;
  pay.textContent = product ? label('立即生成收款码', 'Generate QR code') : label('暂无可用充值通道', 'Top-up currently unavailable');
  if (product) consoleCommerce.checkout(area, pay, product, method);
}

function toggleMenu(id) {
  const open = $(id).classList.contains('hidden');
  hideMenus();
  if (open) $(id).classList.remove('hidden');
}

function hideMenus() {
  $('lang-popover').classList.add('hidden');
  $('account-popover').classList.add('hidden');
}

function navigate(tab) {
  if (!$('view-' + tab)) return;
  state.userTab = tab;
  if (state.role === 'admin') {
    act(tab === 'billing' || tab === 'account' ? tab : 'user');
    return;
  }
  renderTab();
}

function renderTab() {
  const admin = state.role === 'admin' && state.isAdmin;
  const main = $('main-content');
  const page = admin ? 'admin-' + state.adminTab : state.userTab;
  if (main.dataset.page !== page) {
    main.dataset.page = page;
    main.scrollTop = 0;
  }
  for (const section of all('.user-view')) section.classList.toggle('hidden', admin || section.id !== 'view-' + state.userTab);
  $('sidebar-user').classList.toggle('hidden', admin);
  $('sidebar-admin').classList.toggle('hidden', !admin);
  const root = $('managed-content');
  operatorUI.unmount();
  root.hidden = !admin;
  $('btn-topup-header').hidden = admin;
  $('header-balance').hidden = admin;
  for (const id of ['header-balance', 'overview-balance']) {
    set(id, units(state.summary?.available_units, 'balance'));
    const exact = units(state.summary?.available_units, 'precision');
    $(id).dataset.precise = exact;
    $(id).setAttribute('aria-label', label('可用余额 ', 'Available balance ') + exact);
  }
  // A charge may exceed the balance. The balance then reads zero, so say what is owed.
  const owed = /^[1-9]\d*$/.test(state.summary?.arrears_units ?? '') ? state.summary.arrears_units : '';
  $('overview-arrears').hidden = !owed;
  $('overview-arrears').textContent = owed ? label('欠费 ' + units(owed, 'balance') + '。结清前不能发起新请求，充值会先抵扣欠费。',
    'You owe ' + units(owed, 'balance') + '. New requests wait until it is cleared, and a top-up covers it first.') : '';
  $('menu-go-user').hidden = !admin;
  $('menu-go-account').hidden = $('menu-go-ledger').hidden = admin;
  $('dropdown-role').className = 'shrink-0 px-1.5 py-0.5 rounded-md text-[10px] font-medium ' +
    (admin ? 'bg-[#FDF6F3] text-[#B8593A]' : 'bg-[#F4F3EE] text-[#6E6D68]');
  if (!admin) $('admin-unread-badge').hidden = true;
  const inactive = ['text-[#5A5954]', 'hover:bg-[#FAF9F5]', 'hover:text-[#141413]'];
  for (const btn of all('[data-user-tab],[data-a-tab]')) {
    const active = admin ? btn.dataset.aTab === state.adminTab : btn.dataset.userTab === state.userTab;
    const selected = ['bg-[#F4F3EE]', btn.dataset.aTab ? 'text-[#141413]' : 'text-[#0F766E]'];
    btn.classList.remove(...(active ? inactive : selected));
    btn.classList.add(...(active ? selected : inactive));
    btn.setAttribute('aria-current', active ? 'page' : 'false');
  }
  if (admin) {
    root.replaceChildren();
    operatorUI.mount(root, state, act);
  } else {
    root.replaceChildren();
    ({
      overview,
      billing,
      keys: renderKeys,
      pricing,
      referral: referrals,
      account: renderIdentity
    })[state.userTab]();
  }
}
const roleClasses = [$('role-user').className, $('role-admin').className];

function render() {
  translateUI();
  $('role-switch').hidden = !state.isAdmin;
  for (const role of ['user', 'admin']) {
    $('role-' + role).className = roleClasses[role === state.role ? 0 : 1];
    if (role === 'admin' && state.role === role) {
      $('role-admin').className = 'px-3.5 py-1.5 rounded-lg text-xs font-medium flex items-center gap-1.5 bg-[#D97757] text-white shadow-sm';
    }
    $('role-' + role).setAttribute('aria-selected', String(role === state.role));
  }
  if (pendingRecharge && state.role === 'user') {
    pendingRecharge = false;
    openModal('recharge-modal');
    recharge();
  }
  renderIdentity();
  document.dispatchEvent(new CustomEvent('onebridge-console-mode', {
    detail: state.role
  }));
  consoleCommerce.mode(state.role);
  renderTab();
}

function ingest(data) {
  document.documentElement.dataset.liveCatalog=String(data.liveCatalog===true && data.role==='user');
  const aliases = {
    ledger: 'billing',
    tariffs: 'pricing',
    account: 'account',
    referral: 'referral',
    keys: 'keys'
  };
  if (aliases[data.tab] && data.tab !== state.routeTab) state.userTab = aliases[data.tab];
  state.routeTab = data.tab;
  Object.assign(state, {
    isAdmin: data.isAdmin === true,
    role: data.role === 'admin' && data.isAdmin === true ? 'admin' : 'user',
    person: data.person || {},
    profile: data.profile || {},
    summary: data.summary || {},
    activity: data.activity || {},
    ops: data.ops || {},
    catalog: data.liveCatalog ? state.catalog : data.catalog,
    referral: data.referral,
    commission: data.commission,
    redemptions: data.redemptions || [],
    orders: data.orders || [],
    keys: data.devices?.items || [],
    ledger: data.summary?.recent_usage || [],
    products: data.profile?.topup_products || [],
    denominations: data.denominations || [],
    managementView: data.isAdmin ? data.managementView : ''
  });
  render();
}


const english = {
  "网页控制台": "Web console",
  "用户端": "User",
  "管理员端": "Admin",
  "简体中文": "简体中文",
  "扫码充值": "QR top-up",
  "账号与安全": "Account & security",
  "透明账单": "Billing",
  "退出登录": "Sign out",
  "账户总览": "Overview",
  "设备与密钥": "Devices & keys",
  "公开价目": "Pricing",
  "刷新价目": "Refresh prices",
  "邀请返佣": "Referrals",
  "服务运行正常": "Service operational",
  "在线": "Online",
  "下载桌面客户端": "Download desktop app",
  "在线咨询": "Live chat",
  "返回官网 onebridge.site ↗": "Back to onebridge.site ↗",
  "切换至用户端": "Switch to user view",
  "客户咨询会话": "Conversations",
  "模型与价目管理": "Models & pricing",
  "公告管理": "Announcements",
  "兑换码与优惠码": "Codes & coupons",
  "营收与毛利": "Revenue & margin",
  "高级运维后台": "Advanced operations",
  "可用余额（人民币）": "Available balance (CNY)",
  "余额永久有效": "No expiry",
  "领取体验金": "Claim trial credit",
  "微信 / 支付宝扫码充值": "WeChat / Alipay QR top-up",
  "兑换充值码": "Redeem a top-up code",
  "本月实付消费": "Monthly spend",
  "可转入的返佣": "Available commission",
  "去转入 →": "Transfer →",
  "开发工具接入状态": "Developer tools",
  "一个 API 密钥即可通用于以下三款开发工具，随时可新建或吊销": "Use one key for all three tools. Create or revoke keys at any time.",
  "+ 新建密钥": "+ New key",
  "最近账户动态": "Recent activity",
  "全部账单 →": "All bills →",
  "单笔实付满 ¥200，可在网页控制台申请电子发票。": "Request an e-invoice in the web console for a single net payment of ¥200 or more.",
  "用 OneBridge 桌面端快速接入": "Get started with OneBridge Desktop",
  "免手动改环境变量，写入前自动备份快照，在菜单栏即可切换模型。": "Skip manual environment changes. Snapshots are automatic. Switch models in the menu bar.",
  "下载 OneBridge 桌面端": "Download OneBridge Desktop",
  "恢复默认": "Restore default",
  "开票管理": "Invoices",
  "充值订单与电子发票": "Top-ups & e-invoices",
  "去充值": "Top up",
  "兑换码入账": "Redemption credits",
  "体验码、企业充卡与补偿码实时到账": "Redeem a trial, company or compensation code instantly.",
  "逐笔消费明细": "Usage details",
  "按实际 Token 用量透明结算，完整展示输入、缓存读写与输出消耗": "Each charge includes input, cache reads, cache writes and output.",
  "全部模型": "All models",
  "导出 CSV": "Export CSV",
  "调用时间": "Request time",
  "工具与模型": "Tool and model",
  "输入 / 缓存读取 / 缓存写入 / 输出": "Input / Cache reads / Cache writes / Output",
  "实付费用": "Amount paid",
  "结算状态": "Settlement",
  "近 7 日消耗与缓存节省趋势": "Spend and savings over 7 days",
  "源自实时账单汇总 · 单位：人民币（元）": "Live billing totals · CNY",
  "实付消耗": "Spend",
  "缓存节省": "Savings",
  "设备与 API 密钥管理": "Devices and API keys",
  "支持为每台设备独立创建通用密钥（兼容 Claude Code、Codex 与 WorkBuddy），随时轮换或吊销，互不影响。": "Create a separate key for each device. Each works with Claude Code, Codex and WorkBuddy and can be rotated or revoked separately.",
  "新建 API 密钥": "New API key",
  "设备 / 用途名称": "Device or purpose",
  "密钥前缀": "Key prefix",
  "创建时间": "Created",
  "最近活跃": "Last used",
  "操作": "Actions",
  "官方公开价目表": "Public prices",
  "按实际 Token 用量透明计费，人民币标价，无月费门槛、余额永久有效。": "Pay for tokens used in CNY. No monthly minimum. Your balance never expires.",
  "单位：元 / 百万 Token": "CNY per million tokens",
  "模型名称": "Model",
  "所属系列": "Family",
  "输入 (¥/1M)": "Input (¥/1M)",
  "缓存读取 (¥/1M)": "Cache read (¥/1M)",
  "缓存写入 (¥/1M)": "Cache write (¥/1M)",
  "输出 (¥/1M)": "Output (¥/1M)",
  "适用工具": "Tools",
  "邀请好友共同使用 OneBridge": "Invite friends to OneBridge",
  "好友通过专属链接注册并充值后，你可获得每笔实付金额 10% 的算力返佣。": "Earn 10% of each eligible payment when friends sign up using your link.",
  "已邀请开发者": "Developers invited",
  "累计返佣": "Total commission",
  "转入我的可用余额": "Transfer to my balance",
  "复制邀请链接": "Copy invite link",
  "返佣规则说明": "How referrals work",
  "好友点击你的专属主站链接注册，即自动绑定邀请关系，双方均可正常领取新用户福利。": "Your link connects your friend’s new account to yours. Both accounts remain eligible for welcome offers.",
  "好友每次完成微信或支付宝充值，系统按实付金额的": "WeChat and Alipay payments earn you ",
  "自动结算返佣至你的账户。": " of the amount paid.",
  "返佣满 ¥10 即可一键转入个人「可用余额」，直接用于模型调用，实时到账。": "Once you earn ¥10, transfer the commission to your balance and use it for model calls.",
  "邀请明细": "Invitation history",
  "好友账号": "Account",
  "注册日期": "Joined",
  "当前状态": "Status",
  "已产生返佣": "Commission",
  "编辑资料": "Edit profile",
  "登录方式与会话安全": "Sign-in methods and session security",
  "管理关联的第三方快捷登录与当前浏览器会话状态": "Manage linked accounts and your current browser session.",
  "Google 账号": "Google account",
  "GitHub 账号": "GitHub account",
  "登录密码": "Password",
  "用邮箱和密码登录网页与桌面端；设置或修改时，向登录邮箱发送验证码确认": "Sign in to the site and the desktop app with your email and a password. We email a code to confirm a new one.",
  "设置 / 修改密码": "Set or change password",
  "邮箱验证码": "Email code",
  "发送验证码": "Send code",
  "新密码": "New password",
  "再输一次新密码": "Repeat the new password",
  "保存密码": "Save password",
  "当前网页登录会话": "Current web session",
  "30 天滑动续期；连续 30 天未访问或主动退出后需重新登录": "Your session renews automatically. Sign in again after 30 days of inactivity or after signing out.",
  "低余额邮件提醒": "Low balance email alert",
  "当可用余额低于设定阈值时，自动向你的登录邮箱发送提醒邮件，避免编程中断": "We’ll email you when your balance falls below the amount you set.",
  "预警阈值": "Alert threshold",
  "低于此金额触发提醒": "Send an email below this amount",
  "保存提醒设置": "Save alert settings",
  "输入活动体验码、企业充卡或补偿兑换码，核销后对应人民币额度将立即计入你的可用余额。": "Enter a trial, company or compensation code to credit your balance.",
  "兑换码": "Redemption code",
  "取消": "Cancel",
  "确认兑换": "Redeem",
  "轻量体验": "Light use",
  "个人常用": "Personal use",
  "可开票": "Invoice eligible",
  "支持在线电子发票": "Online e-invoice",
  "团队 / 重度研发": "Teams / heavier use",
  "手头有活动兑换码或企业充卡？": "Have a promotion or company code?",
  "使用兑换码 →": "Use a code →",
  "立即生成收款码": "Generate QR code",
  "编辑个人资料": "Edit profile",
  "显示昵称": "Display name",
  "保存资料": "Save profile",
  "OneBridge 在线咨询": "OneBridge live chat",
  "官方技术支持 · 通常几分钟内回复": "Official Support · Typically replies in minutes",
  "你好！关于工具接入、充值开票或模型计费有任何问题，都可以直接在这里咨询。": "How can we help with setup, top-ups, invoices or pricing?",
  "发送": "Send"
};
// Only translate the original UI text nodes. Names, chats and transaction data
// are supplied separately and must never be interpreted as labels or HTML.
const translationPairs = [];
const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
while (walker.nextNode()) {
  const node = walker.currentNode,
    copy = node.data.trim();
  if (copy && Object.hasOwn(english, copy)) translationPairs.push([node, node.data, node.data.replace(copy, english[copy])]);
}

function translateUI() {
  document.documentElement.lang = state.lang === 'zh' ? 'zh-CN' : 'en';
  for (const [node, zh, en] of translationPairs) node.data = label(zh, en);
  for (const b of all('[data-web-lang]')) {
    b.className = 'w-full text-left px-3 py-2 rounded-lg text-xs font-medium ' + (b.dataset.webLang === state.lang ?
      'text-[#141413] bg-[#F4F3EE]' : 'text-[#6E6D68] hover:bg-[#FAF9F5]');
  }
  set('current-lang-label', label('简体中文', 'English'));
  $('edit-nickname-input').placeholder = label('请输入昵称', 'Enter your display name');
  $('password-code-input').placeholder = label('6 位数字', '6 digits');
  $('password-new-input').placeholder = label('至少 8 位', 'At least 8 characters');
  $('redeem-code-input').placeholder = label('例如：OB-2026-8888', 'Example: OB-2026-8888');
}

function bindProvider(provider) {
  const linked = state.person.bindings?.[provider]?.bound;
  if (!linked || confirm(label('解除绑定后需要重新登录，是否继续？', 'Unlink and sign in again?'))) act(linked ? 'unlinkProvider' :
  'linkProvider', {
    provider
  });
}
const commands = {
  overview: () => {
    if (state.role !== 'admin') return navigate('overview');
    state.adminTab = 'chats';
    renderTab();
  },
  user: () => navigate('overview'),
  admin: () => {
    if (state.isAdmin) act('admin');
  },
  keys: () => navigate('keys'),
  billing: () => navigate('billing'),
  account: () => navigate('account'),
  referral: () => navigate('referral'),
  logout: () => act('logout'),
  close: closeModal,
  trial: () => act('trial'),
  download: () => act('download'),
  review: () => act('review'),
  guide: () => window.open('https://onebridge.site/guide', '_blank', 'noopener,noreferrer'),
  home: () => act('site'),
  language: () => toggleMenu('lang-popover'),
  'account-menu': () => toggleMenu('account-popover'),
  'new-key': () => act('createAPIKey'),
  export: () => act('export'),
  copy: async () => {
    try {
      await navigator.clipboard.writeText(state.inviteURL);
      showToast(label('已复制专属邀请链接', 'Invite link copied'));
    } catch {
      showToast(label('请手动复制链接', 'Copy the link manually'));
    }
  },
  transfer: () => {
    if (!$('transfer-commission').disabled) {
      $('transfer-commission').disabled = true;
      act('referralTransfer');
    }
  },
  toggle: () => alertMode($('low-balance-switch').getAttribute('aria-checked') !== 'true'),
  alert: () => {
    const input = $('threshold-input');
    if (!input.reportValidity() || !input.value) return;
    act('saveAlert', {
      enabled: !input.disabled,
      threshold_fen: Math.round(Number(input.value) * 100)
    });
  },
  edit: () => {
    $('edit-nickname-input').value = state.person.username || state.person.email.split('@')[0];
    openModal('edit-profile-modal');
  },
  password: () => {
    $('password-form').reset();
    passwordStatus('');
    set('password-intro', label(
      '验证码会发到你的登录邮箱 ' + state.person.email + '。保存后，这个账号在其他浏览器和桌面端的登录都会退出，需要重新登录；已接入工具的设备密钥不受影响。',
      'We’ll email a code to ' + state.person.email + '. Saving signs this account out of other browsers and the desktop app. Device keys of connected tools keep working.'));
    if (!$('password-send').disabled) passwordResend(0);
    openModal('password-modal');
  },
  google: () => bindProvider('google'),
  github: () => bindProvider('github'),
  redeem: () => consoleCommerce.redeem(),
  recharge: () => {
    if (state.role === 'admin') {
      pendingRecharge = true;
      navigate('overview');
      return;
    }
    openModal('recharge-modal');
    recharge();
  },
};
$('profile-form').onsubmit = e => {
  e.preventDefault();
  const nickname = $('edit-nickname-input').value.trim();
  if (!/^[\p{L}\p{N}][\p{L}\p{N}\p{M} ._·-]*$/u.test(nickname) || nickname.length > 32) {
    showToast(label('请以字母、汉字或数字开头，最多 32 个字符。','Start with a letter or digit. Use up to 32 characters.'));
    return;
  }
  act('saveProfile', {nickname});
};
$('avatar-reset').onclick = () => act('saveProfile', {avatar: null});
// An account opened by a code holds a password nobody knows, so there is one
// way to set or change it: a code sent to its mailbox, and no old password.
const passwordCalls = new Map();
let passwordChallenge = '', passwordTimer;

function askPassword(action, args = {}) {
  const call = crypto.randomUUID();
  return new Promise(resolve => {
    const timer = setTimeout(() => {
      passwordCalls.delete(call);
      resolve({ok: false});
    }, 20000);
    passwordCalls.set(call, reply => {
      clearTimeout(timer);
      resolve(reply);
    });
    act('password', {action, call, ...args});
  });
}

function passwordReplied(reply) {
  const done = passwordCalls.get(reply.passwordReply);
  if (done) {
    passwordCalls.delete(reply.passwordReply);
    done(reply);
  }
}

function passwordStatus(text, failed) {
  set('password-status', text);
  $('password-status').className = 'text-xs min-h-[1rem] ' + (failed ? 'text-[#B91C1C]' : 'text-[#6E6D68]');
}
const passwordWait = seconds => seconds < 120 ? label(seconds + ' 秒', seconds + ' seconds') :
  label(Math.ceil(seconds / 60) + ' 分钟', Math.ceil(seconds / 60) + ' minutes');

function passwordResend(seconds) {
  clearInterval(passwordTimer);
  const button = $('password-send'),
    until = Date.now() + seconds * 1000;
  const tick = () => {
    const left = Math.ceil((until - Date.now()) / 1000);
    button.disabled = left > 0;
    button.textContent = left > 0 ? label('重新发送（', 'Resend (') + passwordWait(left) + label('）', ')') : label('发送验证码', 'Send code');
    if (left <= 0) clearInterval(passwordTimer);
  };
  tick();
  if (seconds > 0) passwordTimer = setInterval(tick, 1000);
}
$('password-send').onclick = async () => {
  $('password-send').disabled = true;
  const reply = await askPassword('code');
  if (reply.ok) {
    passwordChallenge = reply.value.challenge_id;
    passwordStatus(label('验证码已发送，5 分钟内有效。', 'Code sent. It is valid for 5 minutes.'));
    passwordResend(Number(reply.value.resend_after_seconds) || 60);
    $('password-code-input').focus();
  } else if (reply.reason === 'rate_limited') {
    const wait = Number(reply.wait) || 60;
    passwordStatus(label('发送太频繁，请 ' + passwordWait(wait) + '后再试。', 'Too many codes. Try again in ' + passwordWait(wait) + '.'), true);
    passwordResend(wait);
  } else {
    passwordStatus(label('验证码暂时发不出去，请稍后再试。', 'We couldn’t send a code. Try again shortly.'), true);
    passwordResend(0);
  }
};
$('password-form').onsubmit = async e => {
  e.preventDefault();
  const code = $('password-code-input').value.trim(),
    password = $('password-new-input').value;
  if (!passwordChallenge) return passwordStatus(label('请先点“发送验证码”。', 'Send a code first.'), true);
  if (!/^[0-9]{6}$/.test(code)) return passwordStatus(label('请输入邮件里的 6 位验证码。', 'Enter the 6-digit code from the email.'), true);
  if ([...password].length < 8) return passwordStatus(label('密码至少需要 8 位。', 'Use at least 8 characters.'), true);
  if (new TextEncoder().encode(password).length > 72)
    return passwordStatus(label('密码太长了，请缩短到 72 个英文字符（约 24 个汉字）以内。', 'That password is too long. Keep it within 72 bytes.'), true);
  if (password !== $('password-again-input').value) return passwordStatus(label('两次输入的密码不一致。', 'The two passwords do not match.'), true);
  $('password-save').disabled = true;
  const reply = await askPassword('set', {challenge: passwordChallenge, code, password});
  $('password-save').disabled = false;
  if (reply.ok) {
    passwordChallenge = '';
    closeModal();
    showToast(label('密码已保存，其他设备上的登录已退出。', 'Password saved. Other devices were signed out.'));
    return;
  }
  passwordStatus(reply.reason === 'invalid_or_expired_code' ?
    label('验证码不对或已过期。输错 5 次后需要重新发送。', 'That code is wrong or expired. After 5 wrong tries, send a new one.') :
    reply.reason === 'invalid_password' ? label('这个密码不能用，请换一个 8 位以上的。', 'That password can’t be used. Choose one with at least 8 characters.') :
    label('暂时保存不了，请稍后再试。', 'We couldn’t save it. Try again shortly.'), true);
};
$('avatar-upload').onclick = () => $('avatar-file').click();
$('profile-avatar').onclick = () => $('avatar-file').click();
$('profile-avatar').onkeydown = e => {
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault();
    $('avatar-file').click();
  }
};
$('avatar-file').onchange = async e => {
  const file = e.target.files[0];
  e.target.value = '';
  if (!file) return;
  try {
    if (file.size > 8 * 1024 * 1024 || !['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) throw Error();
    const bitmap = await createImageBitmap(file),
      canvas = document.createElement('canvas');
    canvas.width = canvas.height = 256;
    const crop = Math.min(bitmap.width, bitmap.height);
    canvas.getContext('2d').drawImage(bitmap, (bitmap.width-crop)/2, (bitmap.height-crop)/2, crop, crop, 0, 0, 256, 256);
    bitmap.close();
    let avatar = canvas.toDataURL('image/webp', .85);
    if (avatar.length > 136550) avatar = canvas.toDataURL('image/jpeg', .82);
    if (avatar.length > 136550) throw Error();
    act('saveProfile', {avatar});
  } catch {
    showToast(label('请上传不超过 8 MB 的 JPG、PNG 或 WebP 图片。', 'Choose a JPG, PNG or WebP image up to 8 MB.'));
  }
};
$('billing-model-filter').onchange = renderUsage;
document.addEventListener('keydown', e => {
  if (e.key === 'Escape') {
    hideMenus();
    closeModal();
    if (!$('chat-drawer').classList.contains('hidden')) $('chat-close').click();
  }
});
document.addEventListener('click', event => {
  const target = event.target.closest('button');
  const d = target?.dataset || {},
    action = d.action;
  if (event.target.matches('[role=dialog]')) closeModal();
  if (!['language', 'account-menu'].includes(action)) hideMenus();
  if (!target || target.closest('#managed-content')) return;
  if (action === 'zh' || action === 'en') {
    state.lang = action;
    localStorage.setItem('onebridge.console.lang', action);
    render();
    return;
  }
  if (action && Object.hasOwn(commands, action)) return commands[action]();
  if (d.userTab) return navigate(d.userTab);
  if (d.aTab && state.isAdmin) {
    if (d.aTab === state.adminTab && state.role === 'admin') return;
    state.adminTab = d.aTab;
    renderTab();
  }
  if (d.priceFilter) {
    family = d.priceFilter;
    pricing();
  }
  if (d.rotK) {
    const item = state.keys.find(k => k.binding_id === d.rotK);
    if (item) act('rotateAPIKey', {
      id: item.binding_id,
      label: item.label || tools[item.tool]
    });
  }
  if (d.revK && confirm(label('吊销此设备的密钥？', 'Revoke this device key?'))) act('revoke', {
    id: d.revK
  });
  if (d.invoice) act(d.invoice === 'apply' ? 'invoice' : 'invoiceFile', {
    id: d.order,
    download: d.invoice === 'download'
  });
  if (d.refund) consoleCommerce.refund(d.refund);
});

function showDocument(content) {
  openModal('modal-overlay');
  const close = document.createElement('button');
  close.className = 'block ml-auto p-3 text-xl';
  close.textContent = '×';
  close.setAttribute('aria-label', label('关闭', 'Close'));
  close.onclick = closeModal;
  $('modal-box').replaceChildren(close, ...content);
}
consoleCommerce.init();
translateUI();
window.addEventListener('message', event => {
  if (event.source !== parent || event.origin !== location.origin || event.data !== 'onebridge-console' || !event.ports[0])
    return;
  const tab = new URLSearchParams(parent.location.search).get('tab');
  if (['account', 'keys', 'referral'].includes(tab)) state.userTab = tab;
  if (tab === 'ledger' || tab === 'tariffs') state.userTab = tab === 'ledger' ? 'billing' : 'pricing';
  port?.close();
  port = event.ports[0];
  port.onmessage = ({
    data
  }) => {
    if (data.rpc) operatorUI.resolve(data);
    if (data.commerceReply) consoleCommerce.resolve(data);
    if (data.passwordReply) passwordReplied(data);
    if (data.announcements) consoleCommerce.updateNotices(data.announcements);
    if (data.snapshot) ingest(data.snapshot);
    if (data.identity && state.person) {
      Object.assign(state.person, data.identity);
      renderIdentity();
    }
    if (data.catalog) {
      state.catalog = data.catalog;
      if (state.userTab === 'pricing') pricing();
    }
    if (data.notice) {
      pendingRecharge = false;
      closeModal();
      showToast(data.notice);
      if (state.userTab === 'referral') referrals();
    }
    if (typeof data.invoicePdf === 'string' && data.invoicePdf.startsWith('blob:' + location.origin + '/')) {
      const viewer = document.createElement('iframe');
      viewer.title = label('电子发票', 'Electronic invoice');
      viewer.src = data.invoicePdf;
      viewer.className = 'w-full h-[65vh]';
      showDocument([viewer]);
    }
    if (data.qr && /^data:image\/png;base64,/.test(data.qr)) {
      const image = new Image();
      image.alt = label('支付二维码', 'Payment QR code');
      image.src = data.qr;
      image.className = 'm-auto p-4';
      const status = document.createElement('p');
      status.className = 'p-4 text-center text-sm';
      status.textContent = data.status;
      showDocument([image, status]);
    }
  };
  port.start();
  act('ready');
});
