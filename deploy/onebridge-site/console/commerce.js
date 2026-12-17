const consoleCommerce = (function consoleCommerce() {
  const text = (zh, en) => document.documentElement.lang === 'en' ? en : zh;
  const inputClass = 'w-full rounded-xl border border-cream-300 bg-white px-3 py-2 text-sm focus:border-tealcta-600';
  const secondary = 'btn-outline rounded-xl px-3 py-2 text-xs font-semibold';
  const primary = 'btn-primary rounded-xl px-4 py-2 text-sm font-semibold';
  const categories = {
    service: ['服务通知', 'Service update'],
    models: ['模型上新', 'New models'],
    desktop: ['客户端更新', 'Desktop update'],
    announcement: ['系统公告', 'Announcement'],
    model: ['新模型', 'New model'],
    balance: ['余额提醒', 'Balance alert'],
    update: ['客户端更新', 'Desktop update']
  };
  const category = value => text(...(categories[value] || categories.service));

  function el(tag, cls, caption) {
    const item = document.createElement(tag);
    if (cls) item.className = cls;
    if (caption !== undefined) item.textContent = caption;
    return item;
  }

  function button(caption, cls, click) {
    const b = el('button', cls, caption);
    b.type = 'button';
    b.onclick = click;
    return b;
  }

  function field(form, caption, control) {
    const row = el('label', 'block space-y-1 text-xs font-semibold text-charcoal-700');
    control.setAttribute('aria-label', caption);
    row.append(el('span', 'block', caption), control);
    form.append(row);
    return control;
  }

  function input(name, type = 'text') {
    const i = el('input', inputClass);
    i.name = name;
    i.type = type;
    return i;
  }

  function select(name, options) {
    const s = el('select', inputClass);
    s.name = name;
    for (const [value, label] of options) {
      const o = el('option', '', label);
      o.value = value;
      s.append(o);
    }
    return s;
  }
  const time = value => new Date(value).toLocaleString(document.documentElement.lang, {
    dateStyle: 'medium',
    timeStyle: 'short'
  });
  const money = fen => new Intl.NumberFormat('zh-CN', {
    style: 'currency',
    currency: 'CNY',
    currencyDisplay: 'narrowSymbol'
  }).format(Number(fen) / 100).replace('￥', '¥');
  const requestMap = new Map();

  function ask(action, args = {}) {
    const call = crypto.randomUUID();
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        requestMap.delete(call);
        reject(Error('timeout'));
      }, 15000);
      requestMap.set(call, result => {
        clearTimeout(timer);
        result.ok ? resolve(result.value) : reject(Error('request'));
      });
      act('commerce', {
        action,
        call,
        ...args
      });
    });
  }

  function resolve(reply) {
    const fn = requestMap.get(reply.commerceReply);
    if (fn) {
      requestMap.delete(reply.commerceReply);
      fn(reply);
    }
  }
  let notices = [],
    expanded, noticeFingerprint = '',
    userMode = false,
    bellLanguage = '';
  const bell = () => document.getElementById('notice-bell');
  const panel = () => document.getElementById('notice-panel');

  function setOpen(open) {
    panel().hidden = !open;
    bell().setAttribute('aria-expanded', String(open));
    if (open) drawNotices();
  }

  function drawNotices() {
    const area = panel();
    const unread = notices.filter(n => !n.read);
    const dot = document.getElementById('notice-dot');
    dot.hidden = !unread.length;
    bell().setAttribute('aria-label', text('通知中心', 'Notifications') + (unread.length ? ' (' + unread.length + ')' : ''));
    if (area.hidden) return;
    const head = el('div', 'flex items-center justify-between gap-3 border-b border-cream-200 px-4 py-3');
    head.append(el('strong', 'text-sm', text('通知中心', 'Notifications')));
    const read = button(text('全部已读', 'Mark all read'), 'text-xs text-tealcta-700', async () => {
      read.disabled = true;
      try {
        const page = await ask('readAll');
        updateNotices(page.items, true);
      } catch {
        showToast(text('保存失败，请重试。', 'Could not save. Please try again.'));
      } finally {
        read.disabled = false;
      }
    });
    read.disabled = !unread.length;
    const clear = button(text('清空', 'Clear'), 'text-xs text-charcoal-500', async () => {
      clear.disabled = true;
      try {
        const page = await ask('clearNotices');
        expanded = undefined;
        updateNotices(page.items, true);
      } catch {
        showToast(text('保存失败，请重试。', 'Could not save. Please try again.'));
      } finally {
        clear.disabled = false;
      }
    });
    clear.disabled = !notices.length;
    const controls = el('div', 'flex items-center gap-3');
    controls.append(read, clear);
    head.append(controls);
    const list = el('div', 'max-h-96 overflow-y-auto divide-y divide-cream-200');
    if (!notices.length) list.append(el('p', 'p-4 text-sm text-charcoal-500', text('暂无通知', 'No notifications yet')));
    for (const n of notices) {
      const block = el('article', 'px-4 py-3');
      const title = button(n.category === 'balance' ? text('余额偏低','Low balance') : n.category === 'model' ? text('新模型上线','New model available') : n.title, 'w-full text-left text-sm font-semibold text-charcoal-950', async () => {
        expanded = expanded === n.id ? undefined : n.id;
        drawNotices();
        if (expanded === n.id && !n.read) {
          try {
            const page = await ask('readNotice', {
              id: n.id
            });
            updateNotices(page.items, true);
          } catch {
            showToast(text('已读状态保存失败，请重试。', 'Could not save the read status. Please try again.'));
          }
        }
      });
      title.setAttribute('aria-expanded', String(expanded === n.id));
      const meta = el('div', 'flex flex-wrap items-center gap-2 mt-1 text-xs text-charcoal-500');
      meta.append(el('span', 'rounded-full bg-cream-100 px-2 py-0.5', category(n.category)), el('time', '', time(n.published_at)));
      block.append(title, meta);
      if (expanded === n.id) block.append(el('p', 'mt-3 whitespace-pre-wrap break-words text-sm leading-relaxed', n.category === 'balance' ? text(n.content, 'Your available balance is below ¥10.') : n.content));
      list.append(block);
    }
    area.replaceChildren(head, list);
  }

  function updateNotices(items, force = false) {
    const key = JSON.stringify(items);
    if (!force && key === noticeFingerprint) return;
    notices = items;
    noticeFingerprint = key;
    if (userMode) drawNotices();
  }

  function mode(role) {
    userMode = role === 'user';
    const wrap = document.getElementById('notice-wrap');
    wrap.hidden = !userMode;
    if (!userMode) {
      setOpen(false);
      notices = [];
      expanded = undefined;
      noticeFingerprint = '';
    } else if (bellLanguage !== document.documentElement.lang || panel().hidden) {
      bellLanguage = document.documentElement.lang;
      drawNotices();
    }
  }

  function init() {
    bell().onclick = () => setOpen(panel().hidden);
    document.addEventListener('click', e => {
      if (!e.composedPath().includes(document.getElementById('notice-wrap'))) setOpen(false);
    });
    document.addEventListener('keydown', e => {
      if (e.key === 'Escape' && !panel().hidden) {
        setOpen(false);
        bell().focus();
      }
    });
  }

  function statusNode() {
    const out = el('p', 'min-h-4 text-xs text-charcoal-600');
    out.setAttribute('role', 'status');
    return out;
  }

  function redeem() {
    openModal('redeem-modal');
    const form=document.getElementById('redemption-form');
    const code=document.getElementById('redeem-code-input');
    const submit=form.querySelector('[type=submit]');
    const info=document.getElementById('redeem-note');
    info.textContent='';
    form.onsubmit = async ev => {
      ev.preventDefault();
      if (submit.disabled) return;
      submit.disabled = true;
      try {
        const result = await ask('redeem', {
          code: code.value.trim()
        });
        code.value = '';
        closeModal();
        const caption = result.already_credited ? text('此码此前已入账 ', 'Already credited ') : text('已入账 ', 'Credited ');
        showToast(caption + units(result.credited_units));
      } catch {
        info.textContent = text('兑换码不可用，请核对后重试。', 'This code is unavailable. Check it and try again.');
      } finally {
        submit.disabled = false;
      }
    };

  }
  let couponDraft = '',
    quoteSerial = 0;

  function resetCheckout() {
    couponDraft = '';
    quoteSerial++;
  }

  function checkout(box, pay, product, method) {
    const area = el('div', 'space-y-3 border-t border-cream-200 pt-4');
    const toggle = button(text('使用兑换码 / 优惠码', 'Use a redemption code or coupon'), 'text-sm font-semibold text-tealcta-700', () => {
      more.hidden = !more.hidden;
      toggle.setAttribute('aria-expanded', String(!more.hidden));
    });
    const more = el('div', 'space-y-3');
    more.hidden = !couponDraft;
    toggle.setAttribute('aria-expanded', String(!more.hidden));
    area.append(toggle, more);
    more.append(button(text('兑换充值码', 'Redeem a top-up code'), secondary, redeem));
    const coupon = field(more, text('本次充值优惠码', 'Coupon for this top-up'), input('coupon'));
    coupon.value = couponDraft;
    coupon.maxLength = 32;
    coupon.autocomplete = 'off';
    coupon.spellcheck = false;
    const info = statusNode();
    more.append(info);
    box.append(area);
    let quoted, delay;

    function refresh() {
      couponDraft = coupon.value.trim().toUpperCase();
      const mark = ++quoteSerial;
      quoted = undefined;
      clearTimeout(delay);
      pay.disabled = !product || Boolean(couponDraft);
      info.textContent = '';
      if (!couponDraft) return;
      if (!product) {
        info.textContent = text('扫码充值开放后可使用优惠码。', 'Coupons can be applied when QR top-ups are available.');
        return;
      }
      delay = setTimeout(async () => {
        try {
          const result = await ask('quote', {
            code: couponDraft,
            product
          });
          if (mark !== quoteSerial || !pay.isConnected) return;
          quoted = result;
          info.textContent = text('优惠后实付 ', 'Amount payable ') + money(result.payable_fen);
          pay.disabled = false;
        } catch {
          if (mark === quoteSerial) info.textContent = text('优惠码不可用，请检查。', 'This coupon is unavailable.');
        }
      }, 250);
    }
    coupon.oninput = refresh;
    refresh();
    pay.onclick = () => {
      if (pay.disabled) return;
      pay.disabled = true;
      act('checkout', {
        product,
        method,
        coupon: couponDraft || undefined,
        expectedFen: quoted?.payable_fen
      });
    };
  }

  function redemptions(section, rows) {
    section.replaceChildren();
    const list = el('ul', 'divide-y divide-cream-200');
    section.append(list);

    function append(page) {
      for (const item of page) {
        const li = el('li', 'flex items-center justify-between gap-4 py-3 text-sm');
        li.append(el('span', '', text('兑换码入账', 'Redemption credit') + ' · ' + time(item.occurred_at)), el('strong', 'tabular-nums text-tealcta-700', '+' + units(item.credited_units)));
        list.append(li);
      }
    }
    append(rows);
    if (!rows.length) list.append(el('li', 'py-2 text-sm text-charcoal-500', text('暂无兑换记录', 'No redemptions yet')));
    let last = rows.at(-1)?.id;
    const more = button(text('更多记录', 'Load more'), secondary, async () => {
      more.disabled = true;
      try {
        const page = await ask('history', {
          before: last
        });
        append(page);
        last = page.at(-1)?.id;
        more.hidden = page.length < 50;
      } catch {
        showToast(text('加载失败，请重试。', 'Could not load records.'));
      } finally {
        more.disabled = false;
      }
    });
    more.hidden = rows.length < 50;
    section.append(more);
  }

  function refund(orderID) {
    closeModal();
    const box = document.getElementById('modal-box'),
      form = el('form', 'p-6 space-y-4'),
      head = el('div', 'flex justify-between items-center');
    head.append(el('h2', 'font-bold', text('订单与退款', 'Orders and refunds')), button('×', 'text-xl p-2', closeModal));
    form.append(head);
    const order = field(form, text('订单号', 'Order ID'), input('order'));
    order.required = true;
    order.readOnly = true;
    order.value = orderID;
    const amount = field(form, text('退款金额（元）', 'Refund amount (CNY)'), input('amount', 'number'));
    amount.step = '0.01';
    amount.min = '0.01';
    amount.required = true;
    const save = el('button', primary, text('申请退款', 'Request refund')),
      info = statusNode();
    save.type = 'submit';
    form.append(save, info);
    let last;
    form.onsubmit = async e => {
      e.preventDefault();
      const fen = Math.round(Number(amount.value) * 100);
      const intent = order.value + ':' + fen;
      if (!last || last.intent !== intent) last = {
        intent,
        key: crypto.randomUUID()
      };
      save.disabled = true;
      try {
        await ask('refund', {
          order: order.value.trim(),
          fen,
          operation: last.key
        });
        closeModal();
        showToast(text('退款申请已登记。', 'Refund request received.'));
      } catch {
        info.textContent = text('请核对订单号与退款金额。', 'Check the order and refund amount.');
      } finally {
        save.disabled = false;
      }
    };
    box.replaceChildren(form);
    document.getElementById('modal-overlay').classList.remove('hidden');
  }
  return {
    init,
    mode,
    updateNotices,
    resolve,
    redeem,
    checkout,
    resetCheckout,
    redemptions,
    refund
  };
})();
