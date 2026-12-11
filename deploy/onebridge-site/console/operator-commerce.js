function operatorCommerce(root, tab, rpc, lang) {
  const t = (zh, en) => lang === 'en' ? en : zh;
  const style = {
    input: 'w-full px-3 py-2 rounded-xl border border-cream-300 bg-white text-sm focus:border-tealcta-600',
    minor: 'btn-outline px-3 py-2 rounded-xl text-xs font-semibold',
    major: 'btn-primary px-4 py-2 rounded-xl text-sm font-semibold'
  };

  function node(tag, cls, caption) {
    const n = document.createElement(tag);
    n.className = cls;
    if (caption !== undefined) n.textContent = caption;
    return n;
  }

  function button(label, fn, primary = false) {
    const b = node('button', primary ? style.major : style.minor, label);
    b.type = 'button';
    b.onclick = fn;
    return b;
  }

  function field(form, label, control) {
    const wrapper = node('label', 'block space-y-1 text-sm font-semibold');
    control.setAttribute('aria-label', label);
    wrapper.append(node('span', 'block', label), control);
    form.append(wrapper);
    return control;
  }

  function input(name, type) {
    const i = node('input', style.input);
    i.name = name;
    i.type = type || 'text';
    return i;
  }

  function select(name, values) {
    const i = node('select', style.input);
    i.name = name;
    for (const [value, caption] of values) {
      const o = node('option', '', caption);
      o.value = value;
      i.append(o);
    }
    return i;
  }
  const date = v => new Date(v).toLocaleString(lang === 'en' ? 'en' : 'zh-CN');
  const local = v => {
    if (!v) return '';
    const d = new Date(v);
    return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
  };
  const card = node('article', 'claude-card rounded-3xl p-6 sm:p-8 space-y-5');
  card.append(node('h2', 'text-xl font-heading font-bold', tab === 'notices' ? t('公告管理', 'Announcements') : t('兑换码与优惠码', 'Redemptions and coupons')));
  const notice = node('p', 'text-sm text-tealcta-700');
  notice.setAttribute('role', 'status');
  const err = () => {
    notice.textContent = t('操作未完成，请核对输入后重试。', 'Could not complete the operation. Check the details and try again.');
  };
  const list = node('div', 'space-y-2'),
    pager = node('div', 'flex items-center justify-between gap-3');
  const form = node('form', 'space-y-4 rounded-2xl bg-cream-50 border border-cream-300 p-5');
  const fields = node('div', 'grid grid-cols-1 sm:grid-cols-2 gap-4');
  form.append(fields);
  const listBox = node('div', 'space-y-3');
  listBox.append(list, pager);
  root.replaceChildren(card);
  let request = 0;

  function pages(offset, count, size, selectPage) {
    pager.replaceChildren();
    if (!count) return;
    const prev = button(t('上一页', 'Previous'), () => selectPage(offset - size)),
      next = button(t('下一页', 'Next'), () => selectPage(offset + size));
    prev.disabled = offset === 0;
    next.disabled = offset + size >= count;
    pager.append(prev, node('span', 'text-xs text-charcoal-500', `${offset+1}–${Math.min(count,offset+size)} / ${count}`), next);
  }
  if (tab === 'notices') {
    const names = {
      models: t('模型上新', 'New models'),
      service: t('服务通知', 'Service update'),
      desktop: t('客户端更新', 'Desktop update')
    };
    const states = {
      draft: t('草稿', 'Draft'),
      active: t('已发布', 'Published'),
      archived: t('已下线', 'Offline')
    };
    const title = field(fields, t('标题', 'Title'), input('title'));
    title.required = true;
    title.maxLength = 100;
    const category = field(fields, t('分类', 'Category'), select('category', Object.entries(names)));
    category.value = 'service';
    const starts = field(fields, t('生效时间', 'Starts at'), input('starts', 'datetime-local'));
    const ends = field(fields, t('结束时间', 'Ends at'), input('ends', 'datetime-local'));
    const body = field(form, t('正文', 'Body'), node('textarea', style.input));
    body.required = true;
    body.rows = 3;
    body.name = 'content';
    const bar = node('div', 'flex flex-wrap items-center gap-2'),
      submit = node('button', style.major, t('发布公告', 'Publish announcement'));
    submit.type = 'submit';
    submit.value = 'active';
    const draft = node('button', style.minor, t('存为草稿', 'Save draft'));
    draft.type = 'submit';
    draft.value = 'draft';
    let editing = null,
      offset = 0;

    function clear() {
      editing = null;
      form.reset();
      category.value = 'service';
    }
    bar.append(submit, draft, button(t('清空', 'Clear'), clear));
    form.append(bar);
    card.append(form, notice, listBox);
    async function load(offsetTo = 0) {
      const mark = ++request;
      try {
        const result = await rpc('announcements', {
          page: 1 + Math.floor(offsetTo / 30)
        });
        if (!root.isConnected || mark !== request) return;
        offset = offsetTo;
        list.replaceChildren();
        for (const a of result.items) {
          const row = node('div', 'flex flex-wrap items-center justify-between gap-3 border-b border-cream-200 py-3'),
            details = node('div', 'space-y-1'),
            buttons = node('div', 'flex gap-2');
          details.append(node('h3', 'text-sm font-bold', a.title), node('p', 'text-xs text-charcoal-500', [names[a.category] || names.service, states[a.status], date(a.published_at || a.created_at)].join(' · ')));
          buttons.append(button(t('编辑', 'Edit'), () => {
            editing = a.id;
            title.value = a.title;
            body.value = a.content;
            category.value = a.category || 'service';
            starts.value = local(a.starts_at);
            ends.value = local(a.ends_at);
            title.focus();
          }));
          const toggle = button(a.status === 'active' ? t('下线', 'Take offline') : t('发布', 'Publish'), async () => {
            toggle.disabled = true;
            try {
              await rpc('saveNotice', {
                id: a.id,
                body: {
                  status: a.status === 'active' ? 'archived' : 'active',
                  notify_mode: 'silent'
                }
              });
              await load(offset);
            } catch {
              err();
            } finally {
              toggle.disabled = false;
            }
          });
          buttons.append(toggle);
          row.append(details, buttons);
          list.append(row);
        }
        if (!result.items.length) list.append(node('p', 'text-sm text-charcoal-500', t('暂无公告', 'No announcements yet')));
        pages(offset, result.total, 30, load);
      } catch {
        err();
      }
    }
    form.onsubmit = async event => {
      event.preventDefault();
      if (submit.disabled) return;
      const dateValue = value => value ? Math.floor(new Date(value).getTime() / 1000) : 0;
      const start = dateValue(starts.value),
        end = dateValue(ends.value);
      if (start && end && end <= start) {
        notice.textContent = t('结束时间须晚于生效时间。', 'The end must follow the start.');
        return;
      }
      submit.disabled = draft.disabled = true;
      try {
        await rpc('saveNotice', {
          id: editing,
          body: {
            title: title.value.trim(),
            category: category.value,
            content: body.value.trim(),
            starts_at: start,
            ends_at: end,
            status: event.submitter?.value || 'active',
            notify_mode: 'silent'
          }
        });
        clear();
        await load(0);
        notice.textContent = t('公告已保存。', 'Announcement saved.');
      } catch {
        err();
      } finally {
        submit.disabled = draft.disabled = false;
      }
    };
    void load();
    return;
  }
  const tabs = node('div', 'flex items-center gap-2');
  card.append(tabs, form, notice);
  const out = node('div', 'space-y-2');
  card.append(out);
  const filters = node('div', 'flex items-center gap-2');
  card.append(filters, listBox);
  const states = {
    unused: t('未使用', 'Unused'),
    used: t('已使用', 'Used'),
    expired: t('已过期', 'Expired'),
    reserved: t('订单预留', 'Reserved for an order'),
    void: t('已作废', 'Voided')
  };
  const filter = select('state', [
    ['', t('全部状态', 'All statuses')], ...Object.entries(states)
  ]);
  filter.className = 'btn-outline rounded-xl px-3 py-2 text-xs';
  filters.append(filter);
  let kind = 'redemption',
    offset = 0,
    batch;
  const buttons = {},
    count = input('count', 'number'),
    value = input('value', 'number'),
    note = input('note'),
    expires = input('expires', 'datetime-local');
  count.required = true;
  count.min = '1';
  count.max = '100';
  count.value = '1';
  value.required = true;
  value.step = '0.01';
  value.min = '0.01';
  note.maxLength = 200;
  const valueWrap = node('label', 'block space-y-1 text-sm font-semibold'),
    valueCaption = node('span', 'block');
  valueWrap.append(valueCaption, value);
  fields.append(valueWrap);
  field(fields, t('生成数量', 'Quantity'), count);
  field(fields, t('备注 / 活动标签', 'Note / campaign'), note);
  field(fields, t('有效期至', 'Expires at'), expires);
  const generate = node('button', style.major, t('批量生成', 'Generate codes'));
  generate.type = 'submit';
  form.append(generate);

  function switchTab(key) {
    kind = key;
    offset = 0;
    filter.value = '';
    value.value = '';
    batch = undefined;
    out.replaceChildren();
    notice.textContent = '';
    for (const [k, b] of Object.entries(buttons)) {
      b.setAttribute('aria-pressed', String(k === kind));
      b.className = k === kind ? style.major : style.minor;
    }
    valueCaption.textContent = kind === 'redemption' ? t('人民币面额（元）', 'Face value (CNY)') : t('减免比例（%）', 'Discount (%)');
    value.max = kind === 'redemption' ? '1000000' : '99.99';
    void load();
  }
  for (const [key, label] of [
      ['redemption', t('兑换码', 'Redemption codes')],
      ['coupon', t('优惠码', 'Coupons')]
    ]) {
    buttons[key] = button(label, () => switchTab(key));
    tabs.append(buttons[key]);
  }
  async function load(offsetTo = 0) {
    const mark = ++request;
    const current = kind;
    try {
      const result = await rpc('codes', {
        kind,
        state: filter.value,
        offset: offsetTo
      });
      if (!root.isConnected || mark !== request) return;
      offset = offsetTo;
      list.replaceChildren();
      for (const c of result.items) {
        const row = node('div', 'flex flex-wrap items-center justify-between gap-2 border-b border-cream-200 py-3');
        const info = node('div', 'space-y-1');
        const amount = current === 'redemption' ? '¥' + (c.face_fen / 100).toFixed(2) : t('减免 ', 'Discount ') + (c.discount_bps / 100) + '%';
        info.append(node('strong', 'font-mono text-sm', '•••• ' + c.suffix + ' · ' + amount), node('p', 'text-xs text-charcoal-500', [states[c.state], c.note, c.expires_at ? date(c.expires_at) : ''].filter(Boolean).join(' · ')));
        row.append(info);
        if (c.state === 'unused') {
          const cancel = button(t('作废', 'Void'), async () => {
            cancel.disabled = true;
            try {
              await rpc('voidCode', {
                kind: current,
                id: c.id
              });
              await load(offset);
            } catch {
              err();
            } finally {
              cancel.disabled = false;
            }
          });
          row.append(cancel);
        }
        list.append(row);
      }
      if (!result.items.length) list.append(node('p', 'text-sm text-charcoal-500', t('暂无符合条件的记录', 'No matching records')));
      pages(offset, result.total, 50, load);
    } catch {
      err();
    }
  }
  filter.onchange = () => void load(0);
  form.onsubmit = async ev => {
    ev.preventDefault();
    if (generate.disabled) return;
    const body = {
      kind,
      count: Number(count.value),
      note: note.value.trim(),
      expires_at: expires.value ? new Date(expires.value).toISOString() : null
    };
    body[kind === 'redemption' ? 'face_fen' : 'discount_bps'] = Math.round(Number(value.value) * 100);
    const fingerprint = JSON.stringify(body);
    if (batch?.fingerprint !== fingerprint) batch = {
      fingerprint,
      operation: crypto.randomUUID()
    };
    generate.disabled = true;
    const current = kind;
    try {
      const {
        codes
      } = await rpc('issueCodes', {
        body,
        operation: batch.operation
      });
      if (kind !== current || !root.isConnected) return;
      batch = undefined;
      const lines = node('textarea', style.input + ' font-mono');
      lines.readOnly = true;
      lines.rows = Math.min(5, codes.length);
      lines.value = codes.join('\n');
      lines.setAttribute('aria-label', t('本次生成的码', 'New codes'));
      const copy = button(t('复制全部', 'Copy all'), null);
      copy.onclick = async () => {
        try {
          await navigator.clipboard.writeText(lines.value);
          notice.textContent = t('已复制。', 'Copied.');
        } catch {
          lines.focus();
          lines.select();
          notice.textContent = t('已选中全部，请复制。', 'All codes selected. Copy to continue.');
        }
      };
      out.replaceChildren(lines, copy);
      notice.textContent = t('已生成 ', 'Generated ') + codes.length + t(' 个码。', ' codes.');
      await load(0);
    } catch {
      err();
    } finally {
      generate.disabled = false;
    }
  };
  switchTab('redemption');
}
