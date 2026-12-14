// An operator snapshot and markup are provided only after the server checks both
// the role and the operator seat. Dispose callbacks before a role or tab change.
const operatorUI = (() => {
  const pending = new Map();
  let active;

  function rpc(send, action, fields = {}) {
    const call = crypto.randomUUID();
    return new Promise((done, fail) => {
      const timeout = setTimeout(() => {
        pending.delete(call);
        fail(Error('Request timed out'));
      }, 15000);
      pending.set(call, response => {
        clearTimeout(timeout);
        response.ok ? done(response.value) : fail(Error('Operation failed'));
      });
      send('manage', {action, call, ...fields});
    });
  }

  function resolve(response) {
    const fn = pending.get(response.rpc);
    if (fn) {
      pending.delete(response.rpc);
      fn(response);
    }
  }

  function unmount() {
    active?.abort();
    active = null;
    for (const fn of pending.values()) fn({ok:false});
    pending.clear();
  }

  function mount(root, state, send) {
    if (!root || !state.isAdmin || state.role !== 'admin' || !state.managementView) return;
    const controller = new AbortController();
    active = controller;
    const signal = controller.signal;
    const templates = document.createElement('template');
    templates.innerHTML = state.managementView;
    const tab = state.adminTab;
    const template = templates.content.querySelector('#operator-' + (tab === 'chats' ? 'chat' : tab));
    if (!template) return;
    root.replaceChildren(template.content.cloneNode(true));
    const q = selector => root.querySelector(selector);
    const t = (zh,en) => state.lang === 'en' ? en : zh;
    const api = (action, data) => rpc(send, action, data);
    const alive = () => !signal.aborted && root.isConnected && !root.hidden;
    const notify = text => { if (alive()) showToast(text); };
    const failure = () => notify(t('操作未完成，请重试。','Operation failed. Please try again.'));
    if (state.lang === 'en') {
      // Translate static controls before inserting customer text.
      for (const el of root.querySelectorAll('[data-en]')) {
        const node = [...el.childNodes].find(n => n.nodeType === 3 && n.textContent.trim());
        if (node) node.data = node.data.replace(node.data.trim(), el.dataset.en);
      }
      for (const el of root.querySelectorAll('[data-placeholder]')) el.placeholder = el.dataset.placeholder;
      for (const el of root.querySelectorAll('[aria-label="关闭"]')) el.setAttribute('aria-label','Close');
    }
    function pills(attr, select) {
      const buttons = Array.from(root.querySelectorAll('[' + attr + ']'));
      const [on,off] = buttons.map(b => b.className);
      function choose(value) {
        for (const b of buttons) {
          const pressed = value === b.getAttribute(attr);
          b.className = pressed ? on : off;
          b.setAttribute('aria-pressed', String(pressed));
        }
      }
      choose('all');
      for (const b of buttons) b.onclick = () => {
        const value = b.getAttribute(attr);
        choose(value);
        select(value);
      };
    }
    const ctx = {root, signal, q, t, api, notify, failure, alive, pills};
    if (tab === 'chats') conversations(ctx);
    else if (tab === 'prices') prices(ctx);
    else if (tab === 'profit') revenue(ctx,state.ops);
    else operatorCommerce(ctx,tab);
  }

  function conversations({q, api, signal, alive, failure, t, pills}) {
    const list = q('#chat-list'), thread = q('#operator-messages'), form = q('#chat-reply-form');
    const reply = q('#chat-reply-input'), banner = q('#chat-closed-banner');
    const toggle = q('#chat-toggle-status-btn'), badge = $('admin-unread-badge');
    const openStyle = 'bg-[#ECFDF5] text-[#047857]', closedStyle = 'bg-[#F4F3EE] text-[#6E6D68]';
    const caption = s => s.email || t('访客 ','Visitor ') + s.visitor_label;
    const status = s => s.status === 'open' ? t('进行中','Open') : t('已关闭','Closed');
    let records = [], filter = 'all', selected = '', cursor = 0, selection = 0;
    let timer, running = false, queued = false, busy = false, operation, failed = false;
    signal.addEventListener('abort', () => clearTimeout(timer));

    function show(s) {
      const next = s?.session_id || '';
      if (selected !== next) {
        selection++;
        selected = next;
        cursor = 0;
        operation = undefined;
        reply.value = '';
        thread.replaceChildren();
      }
      const closed = s?.status === 'closed';
      toggle.hidden = !s;
      toggle.disabled = busy;
      toggle.textContent = closed ? t('重新打开','Reopen') : t('关闭会话','Close conversation');
      banner.hidden = !closed;
      banner.querySelector('button').disabled = busy;
      form.hidden = closed || !s;
      reply.disabled = form.querySelector('button').disabled = busy || form.hidden;
      q('#chat-header-name').textContent = s ? caption(s) : t('暂无咨询会话','No conversations');
      const tag = q('#chat-header-status');
      tag.hidden = !s;
      tag.textContent = s ? status(s) : '';
      tag.className = 'px-2 py-0.5 rounded-full text-[11px] font-medium ' + (closed ? closedStyle : openStyle);
      const meta = [];
      if (s) {
        meta.push(s.email ? t('已注册用户','Registered user') : t('匿名访客','Anonymous visitor'));
        if (s.email && s.available_units != null) meta.push(t('可用余额 ','Available ') + units(s.available_units));
        if (s.source_path) {
          const from = s.source_path === 'console' ? t('控制台','Console') : t('官网 ','Website ') + s.source_path;
          meta.push(t('来源：','From ') + from);
        }
      }
      q('#chat-header-meta').textContent = meta.join(' · ');
    }
    function draw() {
      const unread = records.filter(s => s.unread_admin_count > 0).length;
      badge.hidden = !unread;
      badge.textContent = String(unread);
      const rows = records.filter(s => filter === 'all' || s.status === filter);
      q('#chat-count-label').textContent = t('共 ' + rows.length + ' 条', rows.length + ' total');
      show(rows.find(s => s.session_id === selected) || rows[0]);
      list.innerHTML = rows.map((s,i) => `
        <button type="button" data-row="${i}" class="w-full text-left p-3 rounded-xl border transition-colors ${s.session_id === selected ? 'bg-[#FAF9F5] border-[#DFDDD4]' : 'bg-white border-transparent hover:bg-[#FAF9F5]'}">
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs font-semibold text-[#141413] truncate">${esc(caption(s))}</span>
            <span class="flex items-center gap-1.5 shrink-0">
              ${s.unread_admin_count ? '<span class="w-2 h-2 rounded-full bg-[#D97757]"></span>' : ''}
              <span class="text-[10px] px-1.5 py-0.5 rounded-full ${s.status === 'open' ? openStyle : closedStyle}">${status(s)}</span>
            </span>
          </div>
          <p class="text-xs text-[#6E6D68] truncate mt-1">${esc(s.preview || '')}</p>
        </button>`).join('');
      list.onclick = e => {
        const item = e.target.closest('[data-row]');
        if (!item) return;
        show(rows[item.dataset.row]);
        draw();
        void sync();
      };
    }
    pills('data-chat-filter', value => { filter = value; draw(); void sync(); });

    async function sync() {
      if (!alive()) return;
      if (running) { queued = true; return; }
      clearTimeout(timer);
      running = true;
      try {
        if (document.hidden) return;
        const inbox = new Map();
        for (let offset = 0; ; offset += 100) {
          const page = await api('inbox',{offset});
          if (!alive()) return;
          for (const s of page.items) inbox.set(s.session_id,s);
          if (page.items.length < 100) break;
        }
        records = [...inbox.values()];
        draw();
        failed = false;
        if (!selected) return;
        const bound = selection;
        let more;
        do {
          const page = await api('messages',{session:selected,after:cursor});
          if (!alive() || selection !== bound) return;
          if (page.session && records.find(r => r.session_id === selected).status !== page.session.status) {
            queued = true;
            show(page.session);
          }
          for (const m of page.messages) {
            const admin = m.sender_role === 'admin';
            const time = new Date(m.created_at).toLocaleTimeString('en-GB',{hour:'2-digit',minute:'2-digit'});
            thread.insertAdjacentHTML('beforeend',`
              <div class="flex ${admin?'justify-end':'justify-start'}">
                <div class="max-w-[76%] rounded-2xl px-4 py-2.5 text-xs leading-relaxed ${admin?'bg-[#141413] text-white rounded-tr-sm':'bg-white border border-[#ECEAE3] text-[#141413] rounded-tl-sm'}">
                  <p class="whitespace-pre-wrap break-words">${esc(m.content)}</p>
                  <p class="text-[10px] mt-1 ${admin?'text-white/55 text-right':'text-[#8A8882]'}">${time}</p>
                </div>
              </div>`);
            cursor = m.id;
          }
          if (page.messages.length) thread.scrollTop = thread.scrollHeight;
          more = page.has_more;
        } while (more);
        if (cursor && inbox.get(selected)?.unread_admin_count) await api('read',{session:selected,through:cursor});
      } catch {
        if (!failed) failure();
        failed = true;
      } finally {
        running = false;
        if (alive()) timer = setTimeout(sync, queued ? 0 : 1800);
        queued = false;
      }
    }

    async function submit(action, args) {
      if (busy || !selected) return;
      const session = selected;
      busy = true;
      draw();
      try {
        await api(action,{session,...args});
        if (!alive()) return;
        const s = records.find(x => x.session_id === session);
        if (action === 'reply') {
          if (session === selected) { reply.value = ''; operation = undefined; }
        } else if (s) {
          s.status = action === 'close' ? 'closed' : 'open';
          if (selected === session && filter !== 'all') {
            q('[data-chat-filter="all"]').click();
          }
        }
      } catch { failure(); }
      finally {
        busy = false;
        if (alive()) { draw(); void sync(); }
      }
    }
    toggle.onclick = () => submit(banner.hidden ? 'close' : 'reopen');
    banner.querySelector('button').onclick = () => submit('reopen');
    form.onsubmit = e => {
      e.preventDefault();
      const content = reply.value.trim();
      if (!content || form.hidden || reply.disabled) return;
      if (!operation || operation.content !== content) operation = {content,operation:crypto.randomUUID()};
      void submit('reply',operation);
    };
    void sync();
  }

  function prices({root,q,t,api,notify,alive,failure,pills}) {
    const table = q('#admin-pricing-tbody'), search = q('#price-search-input');
    const recalc = q('#a-recalc-2x'), publish = q('#a-publish-price');
    const fields = ['input_price_cny','cache_read_price_cny','output_price_cny'];
    const labels = [t('输入','Input'),t('缓存读取','Cache read'),t('输出','Output')];
    const changes = new Map();
    let draft, filter = 'all', busy = false;
    function edit(row) {
      if (!changes.has(row.model_id)) changes.set(row.model_id, {
        model_id: row.model_id, is_public:row.is_public, ...Object.fromEntries(fields.map(k => [k,row[k] ?? '']))
      });
      publish.disabled = busy;
      return changes.get(row.model_id);
    }
    function draw() {
      if (!draft || !alive()) return;
      const keyword = search.value.trim().toLowerCase();
      const open = draft.items.filter(row => (changes.get(row.model_id) || row).is_public).length;
      const counts = {all:draft.items.length,open,hidden:draft.items.length-open};
      for (const b of root.querySelectorAll('[data-pfilter]')) {
        const k = b.dataset.pfilter;
        b.textContent = ({all:t('全部','All'),open:t('已开放','Public'),hidden:t('未开放','Hidden')})[k] + ' (' + counts[k] + ')';
      }
      const rows = draft.items.filter(row => {
        const value = changes.get(row.model_id) || row;
        return (filter === 'all' || (filter === 'open') === value.is_public) &&
          [row.model_id,modelFamily(row.model_id)].some(x => x.toLowerCase().includes(keyword));
      });
      table.innerHTML = rows.map((row,i) => {
        const v = changes.get(row.model_id) || row;
        const missing = t(q('#view-admin-pricing').dataset.missing,'Not configured');
        return `<tr data-row="${i}" class="hover:bg-[#FAF9F5]/80">
          <td class="py-3 pr-3 font-medium text-[#141413] break-words">${esc(row.model_id)}</td>
          <td class="py-3 px-3 text-xs text-[#6E6D68]">${esc(modelFamily(row.model_id))}</td>
          <td class="py-3 px-3 text-right font-mono-num text-xs text-[#8A8882]">${row.mean_input_cny == null ? missing : '¥'+Number(row.mean_input_cny).toFixed(2)}</td>
          ${fields.map((k,j) => `<td class="py-3 px-3 text-right"><input aria-label="${esc(row.model_id)} ${labels[j]}" data-field="${k}" type="number" step="0.01" min="0" required value="${esc(v[k] ?? '')}" class="w-24 text-right font-mono-num text-xs border border-[#DFDDD4] rounded-lg px-2.5 py-1.5 focus:outline-none focus:border-[#0F766E]"></td>`).join('')}
          <td class="py-3 pl-3 text-right"><div class="inline-flex items-center gap-2 whitespace-nowrap">
            <span class="text-xs ${v.is_public ? 'text-[#0F766E] font-medium' : 'text-[#8A8882]'}">${v.is_public ? t('已开放','Public') : t('未开放','Hidden')}</span>
            <button type="button" role="switch" aria-checked="${v.is_public}" class="ob-switch" aria-label="${esc(row.model_id)} ${t('切换开放状态','Change visibility')}"><span class="ob-switch-thumb"></span></button>
          </div></td></tr>`;
      }).join('') || `<tr><td colspan="7" class="py-10 text-center text-xs text-[#8A8882]">${t('暂无符合条件的记录','No matching models')}</td></tr>`;
      const rowAt = el => rows[el.closest('tr').dataset.row];
      table.oninput = e => {
        const input = e.target;
        if (input.dataset.field) edit(rowAt(input))[input.dataset.field] = input.value;
      };
      table.onclick = e => {
        const toggle = e.target.closest('[role=switch]');
        if (!toggle || busy) return;
        const row = edit(rowAt(toggle));
        row.is_public = !row.is_public;
        draw();
      };
      for (const c of table.querySelectorAll('input,button')) c.disabled = busy;
      recalc.disabled = busy;
      publish.disabled = busy;
    }
    search.oninput = draw;
    pills('data-pfilter',value => {filter=value;draw();});
    async function update(action) {
      if (busy) return;
      busy = true;
      draw();
      try {
        if (action === 'publish') {
          const edits = [...changes.values()];
          if (!edits.length) {
            notify(t('当前价目没有变更。','No changes to publish.'));
            return;
          }
          if (edits.some(v => fields.some(k => !/^(0|[1-9]\d{0,9})(\.\d{1,2})?$/.test(v[k])))) {
            notify(t('请为修改的模型填写三项单价，最多两位小数。','Enter all three prices with up to two decimals.'));
            return;
          }
          await api('publish',{publication:{expected_version:draft.pricing_version,changes:edits}});
          changes.clear();
          notify(t('官网价目已发布。','Prices published.'));
        }
        const latest = await api('prices');
        if (!alive()) return;
        if (action === 'recalc') {
          if (latest.pricing_version !== draft.pricing_version) {
            notify(t('价格已更新，请重新打开价目表核对。','Prices changed. Reopen pricing to review.'));
            return;
          }
          for (const row of latest.items) {
            const values = [row.suggested_input,row.suggested_cache_read,row.suggested_output];
            if (values.every(x => x != null)) Object.assign(edit(row),Object.fromEntries(fields.map((k,i) => [k,values[i]])));
          }
          notify(t('已重算报价完整的模型。','Recalculated models with complete quotes.'));
        }
        draft = latest;
      } catch { failure(); }
      finally { busy = false; draw(); }
    }
    recalc.onclick = () => update('recalc');
    publish.onclick = () => update('publish');
    void update('load');
  }

  function revenue({q,signal,t},ops) {
    const money = v => v == null ? t('待核对','Pending') : '¥' + (Number(v)/1e8).toLocaleString('en-US',{minimumFractionDigits:2,maximumFractionDigits:2});
    const ratio = (n,d) => d ? (100*n/d).toFixed(1) + '%' : '0.0%';
    const margin = r => r.cost_units == null ? t('待核对','Pending') :
      ratio(Number(r.revenue_units)-Number(r.cost_units),Number(r.revenue_units));
    const rev = Number(ops.revenue_units || 0), previous = Number(ops.previous_units || 0);
    const delta = rev - previous;
    q('#kpi-rev').textContent = money(rev);
    q('#kpi-rev-sub').textContent = previous ? t('较上月 ','vs last month ') + (delta > 0 ? '+' : '') + ratio(delta,previous) :
      rev ? t('暂无上月对比','No preceding month') : t('暂无本月营收记录','No revenue this month');
    q('#kpi-cost').textContent = money(ops.cost_units);
    q('#kpi-profit').textContent = money(ops.gross_profit_units);
    q('#kpi-margin').textContent = t('综合毛利率 ','Gross margin ') + margin(ops);
    q('#kpi-users').textContent = String(ops.active_users ?? 0);
    q('#kpi-conversion').textContent = t('付费转化率 ','Paying users ') + ratio(Number(ops.paying_users || 0),Number(ops.active_users));
    q('#revenue-breakdown-body').innerHTML = (ops.models || []).map(row => `
      <tr class="hover:bg-[#FAF9F5]/80">
        <td class="py-3 pr-4 font-medium text-[#141413]">${esc(row.model)}</td>
        <td class="py-3 px-4 text-right font-mono-num text-xs text-[#5A5954]">${Number(row.calls).toLocaleString('en-US')}</td>
        <td class="py-3 px-4 text-right font-mono-num font-medium text-[#141413]">${money(row.revenue_units)}</td>
        <td class="py-3 px-4 text-right font-mono-num text-[#6E6D68]">${money(row.cost_units)}</td>
        <td class="py-3 pl-4 text-right font-mono-num font-semibold text-[#0F766E]">${margin(row)}</td>
      </tr>`).join('') || `<tr><td colspan="5" class="py-8 text-center text-xs text-[#8A8882]">${t('近 7 日暂无模型调用营收数据','No model revenue for the last seven days')}</td></tr>`;
    const days = ops.daily || [];
    const income = days.map(x => Number(x.spent_units)/1e8);
    const cost = days.map(x => x.cost_units == null ? null : Number(x.cost_units)/1e8);
    const zero = [...income,...cost].every(v => !v);
    const chart = new Chart(q('#revenueChart'), {
      type:'line',data:{labels:days.map(x => x.day.slice(5)),datasets:[
        {label:t('平台营收 (¥)','Revenue (¥)'),data:income,borderColor:'#0F766E',backgroundColor:'rgba(15,118,110,0.08)',fill:true,tension:0.3,pointRadius:3},
        {label:t('服务成本 (¥)','Service cost (¥)'),data:cost,borderColor:'#D97757',borderDash:[5,4],backgroundColor:'transparent',tension:0.3,pointRadius:3}
      ]},
      options:{responsive:true,maintainAspectRatio:false,plugins:{legend:{display:false}},scales:{
        x:{grid:{display:false},ticks:{color:'#6E6D68',font:{size:11}}},
        y:{beginAtZero:true,min:0,suggestedMax:zero?100:undefined,grid:{color:'#F0EFE9'},ticks:{color:'#6E6D68',font:{size:11},callback:v=>'¥'+v}}
      }}
    });
    signal.addEventListener('abort',() => chart.destroy());
  }
  return {mount,unmount,resolve};
})();
