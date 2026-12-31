function operatorCommerce({q, root, t, signal, pills, api, failure, notify, alive}, tab) {
  const isNotice = tab === 'notices';
  const modal = q('[role=dialog]'), form = q('form'), create = q('[data-create]');
  const table = q('tbody'), pager = q('[data-pages]');
  const size = isNotice ? 30 : 50;
  let offset = 0, request = 0, busy = false, filter = 'all';
  let kind = 'redemption', pending, debounce;
  const find = q('#code-search-input'), copy = q('#copy-usable');
  const date = (value, short = false) => {
    if (!value) return '';
    const d = new Date(value);
    if (Number.isNaN(d.valueOf())) return '';
    const two = n => String(n).padStart(2,'0');
    return d.getFullYear() + '-' + two(d.getMonth()+1) + '-' + two(d.getDate()) +
      (short ? '' : ' ' + two(d.getHours()) + ':' + two(d.getMinutes()));
  };
  const btn = 'text-xs font-medium text-[#0F766E] hover:underline';
  const danger = 'text-xs font-medium text-[#B91C1C] hover:underline';
  const categories = {
    models:t('模型上新','New models'),
    service:t('服务通知','Service update'),
    desktop:t('功能升级','Feature update')
  };
  const states = {
    active:t('已发布','Published'),draft:t('草稿','Draft'),archived:t('已下线','Offline'),
    unused:t('未使用','Unused'),used:t('已使用','Used'),void:t('已作废','Voided'),
    expired:t('已过期','Expired'),reserved:t('使用中','In use')
  };
  const searchFilter = () => ({
    kind, state:filter === 'all' ? '' : filter, query: find.value.trim(), offset
  });

  function close() {
    if (busy || modal.hidden) return;
    modal.hidden = true;
    create.focus();
  }
  for (const b of modal.querySelectorAll('[data-dismiss]')) b.onclick = close;
  modal.onclick = e => { if (e.target === modal) close(); };
  document.addEventListener('keydown',e => {
    if (modal.hidden) return;
    if (e.key === 'Escape') {
      if (isNotice && !q('#ann-categories').hidden) categoryMenu(false);
      else close();
    }
    if (e.key === 'Tab') {
      const nodes = [...modal.querySelectorAll('button,input,textarea')].filter(n => n.offsetWidth && !n.disabled);
      if (e.shiftKey && nodes[0] === document.activeElement) {
        e.preventDefault(); nodes.at(-1).focus();
      } else if (!e.shiftKey && nodes.at(-1) === document.activeElement) {
        e.preventDefault(); nodes[0].focus();
      }
    }
  },{signal});
  const category = q('#ann-cat-input');
  function setCategory(k) {
    category.dataset.value = k;
    category.firstElementChild.textContent = categories[k];
    categoryMenu(false);
  }
  function categoryMenu(open) {
    category.setAttribute('aria-expanded',String(open));
    q('#ann-categories').hidden = !open;
  }
  if (isNotice) {
    category.onclick = () => categoryMenu(q('#ann-categories').hidden);
    for (const [key, name] of Object.entries(categories)) {
      const option = document.createElement('button');
      option.type = 'button';
      option.className = 'w-full text-left text-xs py-2 px-3 rounded-lg hover:bg-[#F4F3EE]';
      option.textContent = name;
      option.onclick = () => {setCategory(key);category.focus();};
      q('#ann-categories').append(option);
    }
    modal.addEventListener('click',e => {
      if (!category.parentElement.contains(e.target)) categoryMenu(false);
    });
  }
  create.onclick = () => {
    form.reset();
    if (isNotice) setCategory('models');
    else {
      const redemption = kind === 'redemption';
      q('#dialog-title').textContent = redemption ? t('批量生成兑换码','Generate redemption codes') : t('批量生成优惠码','Generate coupons');
      q('label[for=code-amt-input]').textContent = redemption ? t('人民币面额 (¥)','Face value (¥)') : t('减免比例（%）','Discount (%)');
      q('#code-amt-input').max = redemption ? '1000000' : '99.99';
    }
    modal.hidden = false;
    form.querySelector('input').focus();
  };

  function announcement(a,i) {
    const published = a.status === 'active';
    const badge = published ? 'bg-[#ECFDF5] text-[#047857]' : a.status === 'draft'
      ? 'bg-[#FEF8F5] text-[#B8593A]' : 'bg-[#F4F3EE] text-[#8A8882]';
    return `<tr data-row="${i}" class="hover:bg-[#FAF9F5]/80">
      <td class="py-3.5 pr-4"><p class="font-medium text-[#141413] break-words">${esc(a.title)}</p>
        <p class="text-xs text-[#6E6D68] mt-0.5 line-clamp-1 break-all">${esc(a.content)}</p></td>
      <td class="py-3.5 px-4 whitespace-nowrap"><span class="px-2 py-0.5 rounded-md bg-[#F4F3EE] text-xs text-[#5A5954]">${categories[a.category] || categories.service}</span></td>
      <td class="py-3.5 px-4 whitespace-nowrap"><span class="px-2 py-0.5 rounded-full text-xs font-medium ${badge}">${states[a.status]}</span></td>
      <td class="py-3.5 px-4 text-xs text-[#6E6D68] whitespace-nowrap">${date(a.published_at) || '—'}</td>
      <td class="py-3.5 pl-4 text-right space-x-2 whitespace-nowrap">
        <button type="button" data-op="publish" class="${btn}">${published?t('下线','Take offline'):t('发布','Publish')}</button>
        <button type="button" data-op="delete" class="${danger}">${t('删除','Delete')}</button>
      </td>
    </tr>`;
  }
  function code(c,i) {
    const unused = c.state === 'unused';
    const badge = unused ? 'bg-[#ECFDF5] text-[#047857]' : ['used','reserved'].includes(c.state)
      ? 'bg-[#F4F3EE] text-[#5A5954]' : 'bg-[#FEF2F2] text-[#B91C1C]';
    const value = kind === 'coupon' ? t('减免 ','Discount ') + Number(c.discount_bps)/100+'%' :
      c.face_fen == null ? t('待核定','Pending') : '¥'+(Number(c.face_fen)/100).toFixed(2);
    return `<tr data-row="${i}" class="hover:bg-[#FAF9F5]/80">
      <td class="py-3.5 pr-4 font-mono-num font-semibold text-[#141413] whitespace-nowrap">•••• ${esc(c.suffix)}</td>
      <td class="py-3.5 px-4 font-mono-num font-medium text-[#0F766E]">${value}</td>
      <td class="py-3.5 px-4 text-xs text-[#6E6D68] break-words">${esc(c.note || '')}</td>
      <td class="py-3.5 px-4 whitespace-nowrap"><span class="px-2 py-0.5 rounded-full text-xs font-medium ${badge}">${states[c.state]}</span></td>
      <td class="py-3.5 px-4 text-xs text-[#6E6D68] font-mono-num">${date(c.expires_at,true) || t('长期有效','No expiry')}</td>
      <td class="py-3.5 pl-4 text-right space-x-2 whitespace-nowrap">
        ${unused ? `<button type="button" data-op="copy" class="${btn}">${t('复制','Copy')}</button>
        <button type="button" data-op="void" class="${danger}">${t('作废','Void')}</button>` : ''}
      </td>
    </tr>`;
  }
  async function copyCodes(id = 0) {
    if (copy.disabled) return;
    copy.disabled = true;
    const mark = request;
    const filter = {...searchFilter(),id};
    try {
      const content = api('copyCodes',{filter}).then(result => {
        if (!alive() || mark !== request || !result.codes.length) throw Error('Copy expired');
        return result.codes.join('\n');
      });
      // Keep user activation on browsers requiring the write to start in a click.
      if (window.ClipboardItem && navigator.clipboard?.write) {
        const data = content.then(value => new Blob([value],{type:'text/plain'}));
        await navigator.clipboard.write([new ClipboardItem({'text/plain':data})]);
      } else {
        const text = await content;
        await navigator.clipboard.writeText(text);
      }
      notify(t('已复制。','Copied.'));
    } catch {
      notify(t('复制失败，请确认可用状态和剪贴板权限。','Check availability and clipboard permissions.'));
    } finally { if (mark === request) copy.disabled = false; }
  }
  function confirmControl(b) {
    if (b.dataset.confirm) return true;
    const first = b.textContent;
    b.dataset.confirm = '1';
    b.textContent = t('确认','Confirm') + first;
    setTimeout(() => {delete b.dataset.confirm;b.textContent = first;},4000);
    return false;
  }
  async function rowAction(e,items) {
    const b = e.target.closest('[data-op]');
    if (!b || b.disabled) return;
    const row = items[Number(b.closest('tr').dataset.row)];
    const op = b.dataset.op;
    if (op === 'copy') return copyCodes(row.id);
    if ((op === 'delete' || op === 'void') && !confirmControl(b)) return;
    b.disabled = true;
    try {
      if (op === 'delete') await api('deleteNotice',{id:row.id});
      else if (op === 'void') await api('voidCode',{kind,id:row.id});
      else await api('saveNotice',{id:row.id,body:{
        status:row.status === 'active' ? 'archived' : 'active',notify_mode:'silent'
      }});
      if (alive()) await load(offset);
    } catch {failure();}
    finally {b.disabled = false;}
  }
  async function load(start = 0) {
    const mark = ++request;
    offset = start;
    if (copy) copy.disabled = true;
    table.inert = true;
    try {
      const result = isNotice ? await api('announcements',{page:offset/size+1,status:filter==='all'?'':filter}) :
        await api('codes',{filter:searchFilter()});
      if (!alive() || request !== mark) return;
      const {items,total} = result;
      if (offset && !items.length) return load(Math.max(0,offset-size));
      table.innerHTML = items.map(isNotice ? announcement : code).join('') ||
        `<tr><td colspan="${isNotice?5:6}" class="py-10 text-center text-xs text-[#8A8882]">${t('暂无符合条件的记录','No matching records')}</td></tr>`;
      table.onclick = e => rowAction(e,items);
      if (copy) copy.disabled = !result.unused;
      pager.hidden = total <= size;
      if (!pager.hidden) {
        pager.innerHTML = `<button type="button" class="${btn}">${t('上一页','Previous')}</button>
          <span>${offset+1}–${offset+items.length} / ${total}</span>
          <button type="button" class="${btn}">${t('下一页','Next')}</button>`;
        pager.firstElementChild.disabled = !offset;
        pager.lastElementChild.disabled = offset+size >= total;
        pager.firstElementChild.onclick = () => load(offset-size);
        pager.lastElementChild.onclick = () => load(offset+size);
      }
    } catch {
      if (mark === request) {
        table.replaceChildren();
        pager.hidden = true;
        failure();
      }
    } finally { if (mark === request) table.inert = false; }
  }
  const attr = isNotice ? 'data-afilter' : 'data-cfilter';
  pills(attr,value => {filter=value;void load();});
  function resetFilter() {
    if (find) find.value = '';
    q('['+attr+'="all"]').click();
  }
  if (!isNotice) {
    copy.onclick = () => copyCodes();
    find.maxLength = 200;
    find.oninput = () => {
      clearTimeout(debounce);
      request++;
      copy.disabled = true;
      table.inert = true;
      debounce = setTimeout(() => load(),180);
    };
    signal.addEventListener('abort',() => clearTimeout(debounce));
    const tabs = [q('#tab-code-redeem'),q('#tab-code-promo')];
    const classes = tabs.map(el => el.className);
    // A tab past the two code lists puts a panel of its own in place of the
    // list. The gateway serves the markup and this file comes with the site,
    // so either can be the older one. Such a tab stays hidden unless both
    // know it.
    const panels = [];
    const panel = (tab, box, make, about) => {
      if (!q(tab) || !q(box)) return;
      q(tab).hidden = false;
      panels.push({index:tabs.push(q(tab))-1, box:q(box), view:make(), about});
    };
    panel('#tab-code-bonus','#bonus-panel',topupBonus,t('用户充值时按比例加送的赠额','Bonus credit added to a top-up'));
    panel('#tab-code-gift','#gift-panel',signupGift,t('新账号注册后自动到账的赠额','Credit a new account receives on signing up'));
    function selectKind(index) {
      tabs.forEach((el,i) => {
        el.className = classes[Number(index !== i)];
        el.setAttribute('aria-pressed',String(index === i));
      });
      const shown = panels.find(p => p.index === index);
      for (const el of root.querySelectorAll('[data-codes-only]')) el.hidden = Boolean(shown);
      for (const p of panels) p.box.hidden = p !== shown;
      if (shown) {
        clearTimeout(debounce);
        request++;
        pager.hidden = true;
        q('#code-type-desc').textContent = shown.about;
        return shown.view.load();
      }
      kind = index ? 'coupon' : 'redemption';
      q('#code-type-desc').textContent = index ? t('用户可在扫码充值时使用优惠码抵扣金额','Apply a coupon during checkout') :
        t('用户可在「扫码充值」或「透明账单」中一键核销入账','Redeem from top-up or billing');
      find.placeholder = index ? t('搜索优惠码或活动备注…','Search coupons or notes…') : t('搜索兑换码或活动备注…','Search codes or notes…');
      resetFilter();
    }
    tabs.forEach((el,i) => el.onclick = () => selectKind(i));
    selectKind(0);
  } else void load();

  function topupBonus() {
    const body = q('#bonus-tbody'), save = q('#bonus-save'), status = q('#bonus-status');
    const every = q('#bonus-all-input'), fill = q('#bonus-all-apply');
    const idle = save.textContent;
    let offers = [], limit = 0, mark = 0, saving = false, armed = false;
    const yuan = n => '¥' + (n/1e8).toFixed(2);
    const percent = bps => String(bps/100);
    const current = o => Math.round(Number(o.bonus_units)*10000/Number(o.paid_units));
    const granted = (o,bps) => Math.floor(Number(o.paid_units)*bps/10000);
    // What the operator typed, in basis points, or null when it cannot be saved.
    const typed = input => {
      const text = input.value.trim();
      if (!/^\d{1,3}(\.\d{1,2})?$/.test(text)) return null;
      const bps = Math.round(Number(text)*100);
      return bps <= limit ? bps : null;
    };
    const inputs = () => [...body.querySelectorAll('input')];
    function review() {
      armed = false;
      save.textContent = idle;
      let changed = 0, invalid = false;
      inputs().forEach((input,i) => {
        const o = offers[i], bps = typed(input), cells = input.closest('tr').cells;
        input.setAttribute('aria-invalid',String(bps == null));
        if (bps == null) {
          invalid = true;
          cells[2].textContent = cells[3].textContent = '—';
          return;
        }
        const differs = bps !== current(o);
        const gift = differs ? granted(o,bps) : Number(o.bonus_units);
        if (differs) changed++;
        cells[2].textContent = yuan(gift);
        cells[3].textContent = yuan(Number(o.paid_units)+gift);
        input.closest('tr').classList.toggle('bg-[#FEF8F5]',differs);
      });
      save.disabled = saving || invalid || !changed;
      status.textContent = invalid ? t('比例须在 0 到 '+percent(limit)+' 之间，最多两位小数。','Enter 0 to '+percent(limit)+', with at most two decimals.') :
        changed ? t(changed+' 档有改动，尚未保存。',changed+' changed, not saved yet.') :
        t('以上是当前生效的赠送比例。','These are the bonuses in effect.');
    }
    function show(result) {
      offers = result.offers;
      limit = Number(result.max_bonus_bps);
      every.max = percent(limit);
      every.value = '';
      body.innerHTML = offers.map(o => `<tr>
        <td class="py-3.5 pr-4 font-mono-num font-semibold text-[#141413] whitespace-nowrap">¥${Number(o.amount_cny_fen)/100}</td>
        <td class="py-2.5 px-4"><input type="number" min="0" max="${percent(limit)}" step="0.01" inputmode="decimal" value="${percent(current(o))}"
          aria-label="${t('赠送比例（%）','Bonus (%)')} ¥${Number(o.amount_cny_fen)/100}" class="ob-input font-mono-num w-28 py-1.5 text-xs" /></td>
        <td class="py-3.5 px-4 text-right font-mono-num font-medium text-[#0F766E] whitespace-nowrap"></td>
        <td class="py-3.5 pl-4 text-right font-mono-num text-[#141413] whitespace-nowrap"></td>
      </tr>`).join('') || `<tr><td colspan="4" class="py-10 text-center text-xs text-[#8A8882]">${t('暂无在售的充值档位','No top-up tiers on sale')}</td></tr>`;
      review();
    }
    async function load() {
      const turn = ++mark;
      body.inert = true;
      save.disabled = true;
      try {
        const result = await api('topupOffers',{});
        if (alive() && turn === mark) show(result);
      } catch {
        if (turn === mark) {
          body.replaceChildren();
          status.textContent = '';
          failure();
        }
      } finally { if (turn === mark) body.inert = false; }
    }
    body.oninput = review;
    fill.onclick = () => {
      if (!every.value.trim()) return;
      for (const input of inputs()) input.value = every.value.trim();
      review();
    };
    save.onclick = async () => {
      if (saving || save.disabled) return;
      if (!armed) {
        armed = true;
        save.textContent = t('确认保存','Confirm and save');
        status.textContent = t('再点一次「确认保存」生效。只影响之后新建的订单。','Click “Confirm and save” once more. Only orders created afterwards are affected.');
        return;
      }
      const changes = inputs().map((input,i) => ({
        amount_cny_fen:offers[i].amount_cny_fen,bonus_bps:typed(input),expected_bonus_units:offers[i].bonus_units
      })).filter((c,i) => c.bonus_bps !== current(offers[i]));
      const turn = ++mark;
      saving = true;
      save.disabled = body.inert = true;
      try {
        const result = await api('saveTopupBonus',{offers:changes});
        saving = false;
        if (!alive() || turn !== mark) return;
        show(result);
        notify(t('赠送比例已保存，新订单开始生效。','Saved. New orders get this bonus.'));
      } catch (e) {
        saving = false;
        if (!alive() || turn !== mark) return;
        if (e.reason === 'bonus_changed' || e.reason === 'product_unavailable') {
          notify(t('档位或赠送比例已有变动，已重新读取，请核对后再保存。','The tiers changed meanwhile. They were reloaded; check and save again.'));
          return load();
        }
        failure();
        review();
      } finally { if (turn === mark) body.inert = false; }
    };
    return {load};
  }

  function signupGift() {
    const sw = q('#gift-enabled'), budget = q('#gift-budget-input'), save = q('#gift-save'), status = q('#gift-status');
    const idle = save.textContent;
    let gift = null, limit = 0, mark = 0, saving = false, armed = false;
    const yuan = n => '¥' + (Number(n)/1e8).toFixed(2);
    const on = () => sw.getAttribute('aria-checked') === 'true';
    const given = c => t(c.accounts+' 个账号，共 '+yuan(c.units),c.accounts+(c.accounts === 1 ? ' account, ' : ' accounts, ')+yuan(c.units));
    // The budget typed, in units: null for none, undefined when it cannot be saved.
    const typed = () => {
      const text = budget.value.trim();
      if (!text) return null;
      if (!/^\d{1,9}$/.test(text)) return undefined;
      const units = Number(text)*1e8;
      return units >= Number(gift.grant_units) && units <= limit ? String(units) : undefined;
    };
    const lock = held => { sw.disabled = budget.disabled = held || !gift; };
    function review() {
      armed = false;
      save.textContent = idle;
      const want = typed(), invalid = want === undefined;
      budget.setAttribute('aria-invalid',String(invalid));
      const changed = on() !== gift.enabled || (!invalid && want !== gift.daily_budget_units);
      save.disabled = saving || invalid || !changed;
      status.textContent = invalid ? t('上限须为整数元，在 '+yuan(gift.grant_units)+' 到 '+yuan(limit)+' 之间。','Enter whole yuan from '+yuan(gift.grant_units)+' to '+yuan(limit)+'.') :
        changed ? t('有改动，尚未保存。','Changed, not saved yet.') :
        gift.enabled ? t('发放中。','The gift is being given.') : t('未开启，新注册的账号不会收到赠额。','Off. New accounts receive nothing.');
    }
    function show(result) {
      gift = result.gift;
      limit = Number(result.max_daily_budget_units);
      sw.setAttribute('aria-checked',String(gift.enabled));
      budget.min = String(Number(gift.grant_units)/1e8);
      budget.max = String(limit/1e8);
      budget.value = gift.daily_budget_units == null ? '' : String(Number(gift.daily_budget_units)/1e8);
      q('#gift-amount').textContent = yuan(gift.grant_units);
      q('#gift-since').textContent = gift.enabled && gift.since ? t(date(gift.since)+' 起注册的账号','Accounts created from '+date(gift.since)) : '';
      q('#gift-today').textContent = given(gift.granted_today);
      q('#gift-total').textContent = given(gift.granted_total);
      review();
    }
    async function load() {
      const turn = ++mark;
      save.disabled = true;
      lock(true);
      try {
        const result = await api('signupGift',{});
        if (alive() && turn === mark) show(result);
      } catch {
        if (turn === mark) failure();
      } finally { if (turn === mark) lock(false); }
    }
    sw.onclick = () => {
      sw.setAttribute('aria-checked',String(!on()));
      review();
    };
    budget.oninput = review;
    save.onclick = async () => {
      if (saving || save.disabled) return;
      if (!armed) {
        armed = true;
        save.textContent = t('确认保存','Confirm and save');
        status.textContent = t('再点一次「确认保存」生效。','Click “Confirm and save” once more. ') + (
          on() && !gift.enabled ? t('从保存那一刻起注册的账号，每个到账 '+yuan(gift.grant_units)+'。','Accounts created from then on each receive '+yuan(gift.grant_units)+'.') :
          !on() && gift.enabled ? t('此后新注册的账号不再到账。','New accounts stop receiving the gift.') : '');
        return;
      }
      const turn = ++mark;
      saving = true;
      save.disabled = true;
      lock(true);
      try {
        const result = await api('saveSignupGift',{change:{
          enabled:on(),daily_budget_units:typed(),expected_enabled:gift.enabled,expected_daily_budget_units:gift.daily_budget_units
        }});
        saving = false;
        if (!alive() || turn !== mark) return;
        show(result);
        notify(t('新注册赠额已保存。','Sign-up gift saved.'));
      } catch (e) {
        saving = false;
        if (!alive() || turn !== mark) return;
        if (e.reason === 'signup_gift_changed') {
          notify(t('设置已有变动，已重新读取，请核对后再保存。','The settings changed meanwhile. They were reloaded; check and save again.'));
          return load();
        }
        failure();
        review();
      } finally { if (turn === mark) lock(false); }
    };
    return {load};
  }

  form.onsubmit = async e => {
    e.preventDefault();
    if (busy) return;
    busy = true;
    const buttons = modal.querySelectorAll('button');
    buttons.forEach(b => b.disabled = true);
    try {
      if (isNotice) {
        const draft = e.submitter?.hasAttribute('data-draft');
        await api('saveNotice',{body:{
          title:q('#ann-title-input').value.trim(),content:q('#ann-body-input').value.trim(),
          category:category.dataset.value,notify_mode:'silent',status:draft?'draft':'active'
        }});
        notify(draft?t('已保存草稿。','Draft saved.'):t('公告已发布。','Announcement published.'));
      } else {
        const body = {kind, count:Number(q('#code-qty-input').value),note:q('#code-note-input').value.trim()};
        body[kind === 'coupon' ? 'discount_bps' : 'face_fen'] = Math.round(Number(q('#code-amt-input').value)*100);
        const fingerprint = JSON.stringify(body);
        if (pending?.fingerprint !== fingerprint) pending = {fingerprint,operation:crypto.randomUUID()};
        await api('issueCodes',{operation:pending.operation,body});
        pending = null;
        notify(t('已生成，可在列表中复制。','Generated. Copy codes from the list.'));
      }
      if (alive()) {
        busy = false;
        close();
        resetFilter();
      }
    } catch { failure(); }
    finally {busy=false;buttons.forEach(b => b.disabled = false);}
  };
}
