// The parent owns credentials and checks the current operator seat. Fetch the
// editable rows and their live/pending identities together on every mutation.
function operatorModels({root, q, t, api, notify, signal, alive}) {
  const editor = q('#model-editor'), deletion = q('#model-delete'), form = q('#model-form');
  const list = q('#admin-pricing-tbody'), search = q('#price-search-input');
  const routeList = q('#model-routes'), listed = q('#model-listed');
  const add = q('#model-add'), publish = q('#model-publish');
  const tools = {claude_code:'Claude Code', codex_cli:'Codex', workbuddy:'WorkBuddy'};
  const labels = [t('输入','Input'), t('缓存读取','Cache read'), t('输出','Output'), t('缓存写入','Cache write')];
  const parts = ['input','cache_read','output','cache_write'];
  const priceFields = parts.map(key => key + '_price_cny');
  const costFields = parts.map(key => key + '_per_million');
  const pricePattern = /^(0|[1-9]\d{0,9})(\.\d{1,2})?$/;
  const costPattern = /^(0|[1-9]\d{0,11})(\.\d{1,12})?$/;
  const needsRoute = t(q('#view-admin-pricing').dataset.needsRoute,'Enable at least one available group before listing this model.');
  const errors = {
    model_exists:t('该模型 ID 已存在，请使用其他 ID。','This model ID already exists.'),
    invalid_model:t('请检查模型 ID、名称、系列和排序。','Check the ID, name, family and sort order.'),
    invalid_model_price:t('请输入有效单价，最多保留两位小数。','Enter valid prices with up to two decimals.'),
    invalid_model_route:t('请检查绑定。组与优先级均不能重复。','Check for duplicate groups or priorities.'),
    primary_required:t('请为主力组设置优先级 1。','Set priority 1 for the primary group.'),
    enabled_route_required:needsRoute,
    model_unavailable:t('部分工具没有可用账号，请核对工具、组和映射模型名。','Check the groups and mapped names for each selected tool.'),
    invalid_cost:t('请检查成本，最多保留 12 位小数。','Check costs. Use up to 12 decimal places.'),
    price_version_changed:t('生效版本已更新，请刷新后核对再保存。','Prices changed elsewhere. Refresh and review your edits.'),
    invalid_model_selection:t('待发布内容有变化，请刷新后再试。','Pending changes have changed. Refresh to retry.')
  };
  let catalog, options = [], filter = 'all', busy = false, failed = false;
  let live = new Set(), pending = new Set(), editing, deleting, basis, multiple;
  const qa = (selector, node = root) => [...node.querySelectorAll(selector)];
  const pressed = el => el.getAttribute('aria-pressed') === 'true';
  const enabled = el => el.getAttribute('aria-checked') === 'true';
  const field = key => form.elements.namedItem(key);
  const show = (box, msg = '') => { box.textContent = msg; box.hidden = !msg; };
  const money = value => '¥' + Number(value).toFixed(2);
  function icons(node) {
    for (const el of qa('[data-icon]',node)) {
      const svg = lucide.createElement(lucide.icons[el.dataset.icon]);
      svg.setAttribute('aria-hidden','true');
      el.replaceWith(svg);
    }
  }
  icons(root);
  search.setAttribute('aria-label',search.placeholder);
  q('#catalog-version').title = t('当前生效版本','Active revision');

  function routeSummary(routes) {
    const sorted = [...routes].sort((a,b) => a.priority-b.priority);
    const groups = sorted.filter(r => r.enabled);
    if (!groups.length) return `<span class="text-[#8A8882]">${routes.length?t('已停用','Disabled'):t('未绑定','None')}</span>`;
    const primary = groups.find(r => r.priority === 1);
    const backups = groups.filter(r => r.priority > 1);
    const title = sorted.map(r => `${r.priority} · #${r.group_id} → ${r.upstream_model}${r.enabled?'':t(' (停用)',' (off)')}`).join('\n');
    return `<div title="${esc(title)}" class="leading-5">
      <div>${t('主力','Main')} ${primary?'#'+esc(primary.group_id):'—'}</div>
      <div class="text-[#6E6D68]">${t('备用','Backup')} ${backups.length?'#'+esc(backups[0].group_id):'—'}${backups.length>1?' +'+(backups.length-1):''}</div></div>`;
  }

  function row(m) {
    const id = esc(m.model_id), on = live.has(m.model_id), changed = pending.has(m.model_id);
    const requested = m.status === 'published';
    const state = on ? t('已上架','Live') : requested && !changed ? t('不可用','Inactive') : t('草稿','Draft');
    const status = on ? 'text-[#0F766E] bg-[#EAF5F2]' : 'bg-[#F4F3EE] text-[#6E6D68]';
    const badge = changed ? `<div class="text-[#A24B2D] text-[11px] mt-1">${!on && requested?t('待上架','Pending listing'):t('待发布','Pending')}</div>` : '';
    const tags = m.tools.map(k => `<span class="rounded-md px-1.5 py-1 text-[11px] leading-none text-[#5A5954] bg-[#F4F3EE]">${esc(tools[k])}</span>`).join('');
    const price = priceFields.slice(0,3).map((k,i) =>
      `<td data-caption="${labels[i]}" class="${i===1?'text-[#0F766E]':''} font-medium">${money(m[k])}</td>`).join('');
    const toggle = requested ? (changed && !on ? t('撤销上架','Cancel') : t('下架','Unlist')) : t('上架','List');
    return `<tr data-model="${id}">
      <td><div class="text-sm font-semibold">${esc(m.display_name)}</div>
        <div class="text-[11px] leading-4 mt-1 text-[#6E6D68]">${esc(m.family)} · ${id}</div></td>
      <td><div class="flex flex-wrap gap-1">${tags}</div></td>${price}
      <td>${routeSummary(m.routes || [])}</td>
      <td><span class="inline-block rounded-full text-[11px] font-medium px-2 py-1 ${status}">${state}</span>${badge}</td>
      <td><div class="flex flex-wrap items-center justify-end gap-x-2">
        <button type="button" data-op="edit" class="text-[#0F766E]">${t('编辑','Edit')}</button>
        <button type="button" data-op="toggle" class="text-[#5A5954]">${toggle}</button>
        <button type="button" data-op="delete" class="mc-icon" aria-label="${t('删除','Delete')}" title="${t('删除','Delete')}"><i data-icon="Trash2"></i></button>
      </div></td></tr>`;
  }

  function draw() {
    const items = catalog?.items || [];
    const needle = search.value.trim().toLowerCase();
    const rows = items.filter(m => (filter==='all' || live.has(m.model_id)===(filter==='published')) &&
      [m.model_id,m.display_name,m.family,...m.tools.map(key => tools[key])].join(' ').toLowerCase().includes(needle));
    rows.sort((a,b) => a.sort_order-b.sort_order || a.model_id.localeCompare(b.model_id));
    q('#catalog-version').textContent = catalog ? 'v'+catalog.catalog_version : 'v—';
    q('#catalog-live').textContent = catalog?.published_count ?? '—';
    q('#catalog-pending').textContent = catalog ? pending.size : '—';
    q('#catalog-pending').classList.toggle('text-[#A24B2D]',pending.size>0);
    for (const btn of qa('[data-pfilter]')) {
      const key = btn.dataset.pfilter;
      btn.setAttribute('aria-pressed',String(key===filter));
      const count = key==='all' ? items.length : key==='published' ? live.size : items.length-live.size;
      btn.lastElementChild.textContent = '('+count+')';
    }
    list.innerHTML = rows.map(row).join('');
    icons(list);
    q('#catalog-list').hidden = !rows.length;
    q('#catalog-empty').hidden = !!rows.length;
    const emptyAction = q('#catalog-empty button');
    q('#catalog-empty h3').textContent = failed ? t('模型加载失败','Could not load models')
      : !catalog ? t('正在加载模型…','Loading models…')
      : items.length ? t('没有符合条件的模型','No matching models') : t('还没有模型','No models yet');
    q('#catalog-empty p').hidden = !catalog || items.length>0;
    emptyAction.hidden = !catalog && !failed;
    emptyAction.textContent = failed ? t('重新加载','Retry') : items.length ? t('清除筛选','Reset filters') : t('新增第一个模型','Add first model');
    emptyAction.onclick = failed ? refresh : items.length ? () => { filter='all'; search.value=''; draw(); } : () => openEditor();
    disableControls();
  }
  function disableControls() {
    add.disabled = busy || !catalog;
    publish.disabled = busy || !pending.size;
    for (const button of qa('tbody button, #catalog-empty button, dialog button[type=submit], #model-delete-confirm')) button.disabled=busy;
    for (const group of qa('fieldset',form)) group.disabled=busy;
  }
  function displayError(e) {
    return errors[e.reason] || t('操作未完成，请刷新并重试。','Could not complete the action. Refresh to retry.');
  }
  async function refresh() {
    busy=true;
    disableControls();
    try {
      const [data, groups] = await Promise.all([api('models'),api('modelOptions')]);
      if (!alive()) return;
      catalog = data;
      options = groups;
      live = new Set(data.published_model_ids);
      pending = new Set(data.pending_model_ids);
      failed = false;
    } catch {
      catalog = null;
      failed = true;
      live.clear();
      pending.clear();
    } finally {
      busy=false;
      if (alive()) draw();
    }
  }
  async function update(action, args, success) {
    if (busy || !catalog) return;
    busy=true;
    disableControls();
    const message = editor.open ? q('#editor-error') : deletion.open ? q('#delete-error') : q('#model-feedback');
    show(message);
    try {
      await api(action,{...args,version:catalog.catalog_version});
      if (!alive()) return;
      if (editor.open) editor.close();
      if (deletion.open) deletion.close();
      if (action==='createModel') {filter='all';search.value='';}
      show(q('#model-feedback'));
      notify(success);
      await refresh();
    } catch (e) {
      if (alive()) show(message,displayError(e));
    } finally {
      busy=false;
      if (alive()) disableControls();
    }
  }

  function listingIssue(routes, selected) {
    const active = routes.filter(r => r.enabled && options.some(o => o.group_id===r.group_id));
    if (!active.length) return needsRoute;
    if (!routes.some(r => r.priority===1)) return errors.primary_required;
    const available = active.map(r => options.find(o => o.group_id===r.group_id).platform);
    if (selected.some(key => !available.includes(key==='claude_code'?'anthropic':'openai'))) return errors.model_unavailable;
    return '';
  }

  search.oninput = draw;
  for (const b of qa('[data-pfilter]')) b.onclick = () => {filter=b.dataset.pfilter; draw();};
  add.onclick = () => openEditor();
  publish.onclick = () => update('publishModels',{},t('目录已发布，新请求按当前价格计费。','Catalog published. New requests use these prices.'));
  list.onclick = event => {
    const btn = event.target.closest('[data-op]');
    if (!btn || busy) return;
    const m = catalog.items.find(x => x.model_id===btn.closest('tr').dataset.model);
    show(q('#model-feedback'));
    if (btn.dataset.op==='edit') return openEditor(m);
    if (btn.dataset.op==='delete') {
      deleting=m.model_id;
      q('#delete-name').textContent = m.display_name+' · '+m.model_id;
      show(q('#delete-error'));
      deletion.showModal();
      return;
    }
    if (m.status==='published') return update('withdrawModel',{id:m.model_id},t('模型已下架并保留为草稿。','Model unlisted and kept as a draft.'));
    const issue = listingIssue(m.routes || [],m.tools);
    if (issue) return show(q('#model-feedback'),issue);
    return update('editModel',{id:m.model_id,body:{...m,status:'published',expected_version:catalog.catalog_version}},
      t('已加入待发布列表，发布后上架。','Queued for publication.'));
  };
  q('#model-delete-confirm').onclick = () => update('deleteModel',{id:deleting},t('模型已删除，历史账单已保留。','Model deleted. Previous bills are preserved.'));
  for (const dialog of [editor,deletion]) {
    dialog.addEventListener('cancel',e => {if (busy) e.preventDefault();});
    for (const b of qa('[data-dismiss]',dialog)) b.onclick = () => {if (!busy) dialog.close();};
    signal.addEventListener('abort',() => dialog.close());
  }

  // Keep price calculations exact to the cent, even for 12-decimal quotes.
  const scaled = s => {
    const [whole,fraction=''] = s.split('.');
    return BigInt(whole+fraction.padEnd(12,'0'));
  };
  function quote(value) {
    const cents = (value*BigInt(multiple)+50000000000n)/100000000000n;
    return (cents/100n)+'.'+String(cents%100n).padStart(2,'0');
  }
  const moneyFields = (keys, values) => keys.map((name,i) =>
    `<label>${labels[i]}${keys===costFields?t('成本',' cost'):''}<input class="ob-input" name="${name}" inputmode="decimal" maxlength="${keys===priceFields?13:25}"
     placeholder="${keys===priceFields?'0.00':t('选填','Optional')}" value="${esc(values?.[name]??'')}"></label>`).join('');

  function setBasis(key, factor) {
    basis=key;
    multiple=factor;
    for (const b of qa('[data-basis]')) b.setAttribute('aria-pressed',String(b.dataset.basis===key));
    q('#model-multiple').textContent = (multiple/10).toFixed(1)+'×';
    for (const b of qa('[data-step]')) {
      const next = multiple+Number(b.dataset.step);
      b.disabled=next<16 || next>20;
      b.setAttribute('aria-label',next>multiple?t('提高倍数','Increase multiplier'):t('降低倍数','Decrease multiplier'));
    }
    q('#model-calculation').textContent = basis==='highest'
      ? t('逐项取已启用组中的最高成本，试算后可手动微调。','Uses the highest enabled cost per field. Prices stay editable.')
      : t('使用下方主力组的参考成本，试算后可手动微调。','Uses the primary group’s costs below. Prices stay editable.');
  }
  for (const b of qa('[data-step]')) b.onclick = () => setBasis(basis,multiple+Number(b.dataset.step));
  for (const b of qa('[data-basis]')) b.onclick = () => setBasis(b.dataset.basis,multiple);

  function invalid(message, input) {
    show(q('#editor-error'),message);
    if (input) {
      input.setAttribute('aria-invalid','true');
      input.focus();
    }
  }
  function clearError() {
    show(q('#editor-error'));
    for (const item of qa('[aria-invalid]')) item.removeAttribute('aria-invalid');
  }
  form.oninput = clearError;
  q('#model-calculate').onclick = () => {
    clearError();
    const sources = readRoutes().filter(r => r.enabled && (basis==='highest'||r.priority===1));
    if (!sources.length) return invalid(t('请先绑定对应的可用组并填写成本。','Add an enabled group and enter its costs first.'));
    const proposals = {};
    for (const [i,key] of costFields.entries()) {
      const values = sources.map(r => r.cost_cny[key]);
      if (i===3 && values.some(x => !x)) continue;
      if (values.some(x => !x)) return invalid(t('请补全所选组的输入、缓存读取和输出成本。','Complete all three costs for the selected groups.'));
      if (!values.every(x => costPattern.test(x))) return invalid(errors.invalid_cost);
      const highest = values.map(scaled).reduce((a,b) => a>b ? a : b);
      const amount = quote(highest);
      if (!pricePattern.test(amount)) return invalid(errors.invalid_model_price);
      proposals[priceFields[i]] = amount;
    }
    for (const [key,amount] of Object.entries(proposals)) field(key).value=amount;
    q('#model-calculation').textContent = t('试算结果已填入，可在保存前调整。','Calculated prices filled in. Adjust them before saving.');
  };

  const groupLabel = option => '#'+option.group_id+' · '+(option.platform==='anthropic'?'Anthropic':'OpenAI')+' · '+option.accounts+t(' 个账号',' accounts');
  function closeMenus() {
    for (const b of qa('[aria-haspopup=listbox]')) {
      b.setAttribute('aria-expanded','false');
      b.nextElementSibling.hidden=true;
    }
  }
  function groupPicker(route, id) {
    const trigger = route.querySelector('[aria-haspopup=listbox]');
    const menu = trigger.nextElementSibling;
    function choose(group) {
      const selected = options.find(o => o.group_id===group);
      trigger.dataset.group=group || '';
      trigger.querySelector('span').textContent=selected ? groupLabel(selected) : group ? '#'+group+t(' · 不可用',' · Unavailable') : t('请选择','Select a group');
      for (const el of qa('[role=option]',menu)) el.setAttribute('aria-selected',String(Number(el.dataset.group)===group));
      closeMenus();
    }
    function open() {
      closeMenus();
      menu.hidden=false;
      trigger.setAttribute('aria-expanded','true');
      (menu.querySelector('[aria-selected=true]') || menu.firstElementChild)?.focus();
    }
    menu.innerHTML=options.map(o => `<button type="button" role="option" data-group="${esc(o.group_id)}">${esc(groupLabel(o))}</button>`).join('');
    trigger.disabled=!options.length;
    trigger.onclick=() => menu.hidden ? open() : closeMenus();
    trigger.onkeydown=e => {
      if (['ArrowDown','ArrowUp'].includes(e.key)) {e.preventDefault();open();}
    };
    menu.onclick=e => {
      const item=e.target.closest('[role=option]');
      if (!item) return;
      choose(Number(item.dataset.group));
      clearError();
      trigger.focus();
    };
    menu.onkeydown=e => {
      if (e.key==='Escape' || e.key==='Tab') {
        if (e.key==='Escape') {e.preventDefault();e.stopPropagation();}
        closeMenus();
        trigger.focus();
      } else if (['ArrowDown','ArrowUp'].includes(e.key)) {
        e.preventDefault();
        const items=[...menu.children];
        items[(items.indexOf(e.target)+(e.key==='ArrowUp'?-1:1)+items.length)%items.length].focus();
      }
    };
    choose(id);
  }
  editor.addEventListener('click',e => {
    if (!e.target.closest('[data-picker]')) closeMenus();
  });

  function addRoute(r) {
    const section = document.createElement('div');
    section.className='mc-route p-3.5 rounded-xl border border-[#E8E6DF] bg-[#FAF9F5]';
    const priority = r?.priority || 1+Math.max(0,...readRoutes().map(x => x.priority));
    section.innerHTML = `<div class="flex gap-3 items-center mb-2">
      <b class="text-[#141413] font-semibold mr-auto"></b>
      <span class="text-xs">${t('启用','Enabled')}</span>
      <button type="button" role="switch" class="ob-switch" aria-label="${t('启用此组','Enable group')}" aria-checked="${r?.enabled!==false}"><span class="ob-switch-thumb"></span></button>
      <button type="button" class="mc-icon" data-remove aria-label="${t('移除绑定','Remove group')}"><i data-icon="Trash2"></i></button>
    </div>
    <div class="mc-route-fields">
      <div class="relative" data-picker>
        <div class="text-xs font-medium">${t('选择组','Group')}</div>
        <button type="button" aria-label="${t('选择组','Group')}" aria-haspopup="listbox" class="ob-input flex items-center justify-between gap-1 text-left"><span class="truncate"></span><i data-icon="ChevronDown"></i></button>
        <div role="listbox" hidden></div>
      </div>
      <label>${t('优先级','Priority')}<input class="ob-input" inputmode="numeric" maxlength="5" name="priority" value="${esc(priority)}"></label>
      <label>${t('实际映射模型名','Mapped model ID')}<input class="ob-input" spellcheck="false" name="upstream_model" maxlength="200" value="${esc(r?.upstream_model??field('model_id').value.trim())}" placeholder="example-pro"></label>
    </div>
    <div class="mc-money-grid mt-3">${moneyFields(costFields,r?.cost_cny)}</div>`;
    routeList.append(section);
    icons(section);
    groupPicker(section,r?.group_id);
    const priorityField=section.querySelector('[name=priority]'), toggle=section.querySelector('[role=switch]');
    const caption=() => section.querySelector('b').textContent=Number(priorityField.value)===1?t('主力组','Primary group'):t('备用组','Backup group');
    priorityField.oninput=caption;
    caption();
    toggle.onclick=() => {toggle.setAttribute('aria-checked',String(!enabled(toggle)));clearError();};
    section.querySelector('[data-remove]').onclick=() => {
      section.remove();
      clearError();
      q('#route-add').focus({preventScroll:true});
    };
    if (!r) section.scrollIntoView({block:'nearest'});
  }
  q('#route-add').onclick=() => {clearError(); addRoute();};
  const routeNodes = () => qa('.mc-route',routeList);
  function readRoutes() {
    return routeNodes().map(node => {
      const input = name => node.querySelector('[name='+name+']').value.trim();
      return {
        group_id:Number(node.querySelector('[aria-haspopup=listbox]').dataset.group),
        priority:Number(input('priority')), upstream_model:input('upstream_model'),
        enabled:enabled(node.querySelector('[role=switch]')),
        cost_cny:Object.fromEntries(costFields.filter(key => input(key)).map(key => [key,input(key)]))
      };
    });
  }
  const selectedTools = () => qa('[data-tool]').filter(pressed).map(b => b.dataset.tool);
  for (const b of qa('[data-tool]')) b.onclick = () => {
    b.setAttribute('aria-pressed',String(!pressed(b)));
    clearError();
  };
  function setStatus(on) {
    listed.setAttribute('aria-checked',String(on));
    const withdraw = !on && live.has(editing);
    q('#model-status').textContent=on?t('发布后上架','List on publication'):t('保留为草稿','Keep as draft');
    q('#model-status-description').textContent=withdraw
      ? t('保存后会立即下架，不再接受新请求。','Saving will unlist this model immediately.')
      : on ? t('保存后，点击列表顶部的「保存并发布生效」。','Save these changes, then choose Save and publish above the list.')
        : t('草稿仅管理员可见，用户无法调用。','Drafts are private and cannot be used.');
    q('#model-save').textContent = withdraw ? t('保存并下架','Save and unlist') : on ? t('保存变更','Save changes'):t('保存草稿','Save draft');
  }
  listed.onclick = () => {
    clearError();
    const issue = !enabled(listed) && listingIssue(readRoutes(),selectedTools());
    if (issue) return invalid(issue);
    setStatus(!enabled(listed));
  };

  function openEditor(model) {
    if (busy || !catalog) return;
    editing=model?.model_id;
    form.reset();
    clearError();
    q('#model-editor-heading').textContent = editing ? t('编辑模型','Edit model') : t('新增模型','New model');
    for (const key of ['model_id','display_name','family','sort_order']) field(key).value=model?.[key] ?? (key==='sort_order' ? 0 : '');
    field('model_id').readOnly=!!editing;
    for (const b of qa('[data-tool]')) b.setAttribute('aria-pressed',String(!!model?.tools.includes(b.dataset.tool)));
    q('#retail-fields').innerHTML=moneyFields(priceFields,model);
    setBasis('primary',18);
    routeList.replaceChildren();
    q('#route-add').disabled=!options.length;
    q('#route-empty').hidden=!!options.length;
    for (const route of model?.routes || []) addRoute(route);
    setStatus(model?.status==='published');
    editor.showModal();
    q('#model-scroll').scrollTop=0;
    field(editing?'display_name':'model_id').focus();
  }

  form.onsubmit = e => {
    e.preventDefault();
    if (busy) return;
    clearError();
    const body={expected_version:catalog.catalog_version,tools:selectedTools(),routes:readRoutes(),
      status:enabled(listed)?'published':'draft'};
    for (const key of ['model_id','display_name','family']) {
      body[key]=field(key).value.trim();
      if (!body[key]) return invalid(t('请补全基础信息。','Complete the basic information.'),field(key));
    }
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,199}$/.test(body.model_id))
      return invalid(t('模型 ID 需以字母或数字开头，可使用点、下划线、冒号和短横线。','Use an alphanumeric ID with dots, underscores, colons or hyphens.'),field('model_id'));
    if (!/^\d{1,7}$/.test(field('sort_order').value) || Number(field('sort_order').value)>1000000)
      return invalid(t('排序请输入 0 至 1000000 的整数。','Enter an integer from 0 to 1000000.'),field('sort_order'));
    body.sort_order=Number(field('sort_order').value);
    if (!body.tools.length) return invalid(t('请至少选择一种支持工具。','Select at least one tool.'),q('[data-tool]'));
    for (const [i,key] of priceFields.entries()) {
      const val=field(key).value.trim();
      if (i===3 && !val)
        return invalid(t('请填写缓存写入单价，不单独计费时填 0。','Enter the cache write price. Use 0 when it is not charged.'),field(key));
      if (!pricePattern.test(val) || ((i===0 || i===2) && Number(val)===0))
        return invalid(t('输入与输出单价应大于零，其他单价可为零，最多两位小数。','Input and output must be positive. Use up to two decimals.'),field(key));
      body[key]=Number(val).toFixed(2);
    }
    const routes=routeNodes();
    for (const [i,r] of body.routes.entries()) {
      if (!r.group_id || body.routes.slice(0,i).some(x=>x.group_id===r.group_id))
        return invalid(t('请选择一个尚未绑定的组。','Choose a group that has not been added.'),routes[i].querySelector('[aria-haspopup=listbox]'));
      if (!Number.isInteger(r.priority) || r.priority<1 || r.priority>10000 || body.routes.slice(0,i).some(x=>x.priority===r.priority))
        return invalid(t('优先级应为 1 至 10000 的整数，且不能重复。','Use a unique priority from 1 to 10000.'),routes[i].querySelector('[name=priority]'));
      if (!/^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,199}$/.test(r.upstream_model))
        return invalid(t('请填写有效的映射模型名。','Enter a valid mapped model ID.'),routes[i].querySelector('[name=upstream_model]'));
      for (const [key,val] of Object.entries(r.cost_cny)) if (!costPattern.test(val))
        return invalid(errors.invalid_cost,routes[i].querySelector('[name='+key+']'));
    }
    const issue = enabled(listed) && listingIssue(body.routes,body.tools);
    if (issue) return invalid(issue);
    update(editing?'editModel':'createModel',{body,id:editing},t('模型已保存。','Model saved.'));
  };
  void refresh();
}
