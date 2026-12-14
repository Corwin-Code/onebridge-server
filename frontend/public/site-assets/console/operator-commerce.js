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
    function selectKind(index) {
      kind = index ? 'coupon' : 'redemption';
      tabs.forEach((el,i) => {
        el.className = classes[Number(index !== i)];
        el.setAttribute('aria-pressed',String(index === i));
      });
      q('#code-type-desc').textContent = index ? t('用户可在扫码充值时使用优惠码抵扣金额','Apply a coupon during checkout') :
        t('用户可在「扫码充值」或「透明账单」中一键核销入账','Redeem from top-up or billing');
      find.placeholder = index ? t('搜索优惠码或活动备注…','Search coupons or notes…') : t('搜索兑换码或活动备注…','Search codes or notes…');
      resetFilter();
    }
    tabs.forEach((el,i) => el.onclick = () => selectKind(i));
    selectKind(0);
  } else void load();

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
