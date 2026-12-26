(() => {
  const by=id=>document.getElementById(id);
  const en=()=>document.documentElement.lang.startsWith('en');
  const t=(zh,english)=>en()?english:zh;
  const copy={
    status:['服务运行正常','Service operational'],chatLink:['在线咨询','Live chat'],billing:['透明账单','Billing'],supportLabel:['官方技术支持 · 通常几分钟内回复','Official Support · Typically replies in minutes'],
    console:['进入控制台','Open console'],account:['账号与安全','Account & security'],logout:['退出登录','Sign out'],
    chatTitle:['OneBridge 在线咨询','OneBridge support'],send:['发送','Send'],chat:['在线咨询','Live chat']
  };
  const toolNames={claude_code:'Claude Code',codex_cli:'Codex',workbuddy:'WorkBuddy'};
  const rt=()=>window.onebridgeSession;
  const menu=by('user-dropdown'),trigger=by('btn-user-menu'),drawer=by('chat-drawer');
  let identity='',epoch=0,open=false,timer,requesting=false,last=0,operation,filter='all',prices,priceError=false;
  const transcript=new Map();
  function menuOpen(value){menu?.classList.toggle('hidden',!value);trigger?.setAttribute('aria-expanded',String(value));}
  function clearOrigin(){
    for(const store of [localStorage,sessionStorage]){
      for(const k of ['auth_token','auth_user','refresh_token','pending_auth_session','token_expires_at','onebridge.support.visitor'])store.removeItem(k);
    }
  }
  const here=new URL(location.href);
  if(here.searchParams.get('signed_out')==='1'){clearOrigin();here.searchParams.delete('signed_out');history.replaceState(null,'',here);}
  trigger?.addEventListener('click',()=>menuOpen(menu.classList.contains('hidden')));
  document.addEventListener('click',e=>{if(menu&&!menu.contains(e.target)&&!trigger?.contains(e.target))menuOpen(false);});
  by('u-menu-profile')?.addEventListener('click',()=>location.assign('https://api.onebridge.site/dashboard?tab=account'));
  by('u-menu-billing')?.addEventListener('click',()=>location.assign('https://api.onebridge.site/dashboard?tab=ledger'));
  by('u-menu-logout')?.addEventListener('click',async e=>{
    const b=e.currentTarget;b.disabled=true;
    try{await rt().request('logout');clearOrigin();location.replace('https://onebridge.site/?signed_out=1');}
    catch{b.disabled=false;b.title=t('退出未完成，请重试','Sign out failed. Try again.');b.textContent=b.title;}
  });
  function bubble(text,mine){
    const row=document.createElement('div'),b=document.createElement('div');
    row.className='flex '+(mine?'justify-end':'justify-start');
    b.className='max-w-[85%] px-3.5 py-2.5 rounded-2xl leading-relaxed whitespace-pre-wrap break-words '+(mine?'bg-tealcta-600 text-white rounded-br-sm':'bg-white border border-cream-200 text-charcoal-800 rounded-bl-sm');
    b.textContent=text;row.append(b);return row;
  }
  function showMessages(){
    const box=by('chat-messages');if(!box)return;
    const nearEnd=box.scrollHeight-box.scrollTop-box.clientHeight<32;
    box.replaceChildren(bubble(t('有什么可以帮你？可在这里咨询接入、充值或发票。','Ask us about setup, billing or invoices.'),false),
      ...Array.from(transcript.values(),m=>bubble(m.content,m.sender_role==='user')));
    if(nearEnd)box.scrollTop=box.scrollHeight;
  }
  async function poll(){
    if(!open||document.hidden||requesting)return;
    requesting=true;const stamp=epoch;
    try{
      let more;
      do{
        const page=await rt().request('messages',{after:last});
        if(stamp!==epoch||!open)return;
        for(const m of page.messages){transcript.set(m.id,m);last=m.id;}
        if(page.messages.length)showMessages();
        more=page.has_more;
      }while(more);
      by('chat-feedback').textContent='';
    }catch{if(open&&stamp===epoch)by('chat-feedback').textContent=t('暂时无法连接，可邮件联系。','Unable to connect. Contact us by email.');}
    finally{requesting=false;clearTimeout(timer);if(open&&!document.hidden)timer=setTimeout(poll,stamp===epoch?1800:0);}
  }
  const fab=by('chat-fab'),footer=by('footer-bottom')?.closest('footer');
  let chatOpener;
  function toggleChat(value,opener){
    if(value)chatOpener=opener;
    open=value;drawer.classList.toggle('hidden',!value);fab?.setAttribute('aria-expanded',String(value));
    clearTimeout(timer);
    if(value){
      showMessages();void poll();by('chat-input').focus();
    }else{
      const target=chatOpener===fab && fab?.inert ? by('footer-open-chat') : chatOpener;
      target?.focus({preventScroll:true});
    }
  }
  async function send(value){
    const input=by('chat-input'),button=by('chat-form').querySelector('[type=submit]'),content=value.trim();
    if(!content||button.disabled)return;
    if(!operation||operation.content!==content)operation={content,operation_id:crypto.randomUUID(),source:by("managed-content")?"console":location.pathname};
    button.disabled=true;const stamp=epoch;
    try{await rt().request('send',operation);if(stamp!==epoch)return;operation=undefined;input.value='';clearTimeout(timer);await poll();}
    catch{if(stamp!==epoch)return;by('chat-feedback').textContent=t('发送失败，请重试。','Message not sent. Try again.');input.value=content;}
    finally{button.disabled=false;}
  }
  if(fab && footer){
    new IntersectionObserver(([entry])=>{
      const hide=entry.isIntersecting;
      fab.inert=hide;
      fab.classList.toggle('opacity-0',hide);
      fab.classList.toggle('invisible',hide);
    }).observe(footer);
  }
  const chatBox=by('chat-form');
  if(chatBox){
    const status=document.createElement('span');status.id='chat-feedback';status.setAttribute('role','status');status.className='text-xs text-clay-600 px-4';chatBox.before(status);
    chatBox.addEventListener('submit',e=>{e.preventDefault();void send(by('chat-input').value);});
    document.addEventListener('click',event=>{
      const opener=event.target.closest('#chat-fab,#footer-open-chat,#btn-cta-support,#guide-open-chat,#u-open-chat,[data-catalog-chat]');
      if(opener)toggleChat(opener===fab?!open:true,opener);
    });
    document.addEventListener('onebridge-console-mode',event=>{
      if (event.detail==='admin' && open) toggleChat(false);
    });
    by('chat-close').onclick=()=>toggleChat(false);
    document.addEventListener('visibilitychange',()=>{clearTimeout(timer);if(!document.hidden)void poll();});
  }
  document.addEventListener('keydown',e=>{if(e.key==='Escape'){menuOpen(false);if(open)toggleChat(false);}});
  // The four price columns hold the first band, outside the listed hours, with
  // the cache write of the shortest lifetime: five minutes on a Messages model,
  // thirty on a Responses model. Everything else a model charges is a line here.
  window.onebridgePriceNotes = (model, english) => {
    const say = (zh, en) => english ? en : zh;
    const size = n => n % 1e6 === 0 ? n / 1e6 + 'M' : n % 1e3 === 0 ? n / 1e3 + 'K' : String(n);
    const kept = {'1h':say('1 小时', '1 hour'), '12h':say('12 小时', '12 hours')};
    const longer = writes => Object.keys(kept).filter(key => writes?.[key] != null)
      .map(key => say('保留 ' + kept[key] + ' ¥', kept[key] + ' ¥') + writes[key]);
    const notes = [];
    const flat = longer(model.cache_write_price_cny_by_ttl);
    if (flat.length) notes.push(say('缓存写入：', 'Cache writes: ') + flat.join(say('，', ', ')));
    const bands = model.price_bands || [];
    bands.slice(1).forEach((band, i) => {
      const writes = band.cache_write_price_cny_by_ttl, extra = longer(writes);
      notes.push(say('输入超过 ' + size(bands[i].max_context_tokens_inclusive) + ' Token 的请求：',
        'Requests with more than ' + size(bands[i].max_context_tokens_inclusive) + ' input tokens: ') + [
        say('输入 ¥', 'input ¥') + band.input_price_cny,
        say('缓存读取 ¥', 'cache read ¥') + band.cache_read_price_cny,
        say('缓存写入 ¥', 'cache write ¥') + (writes['5m'] ?? writes['30m']) + (extra.length ? say('（', ' (') + extra.join(say('，', ', ')) + say('）', ')') : ''),
        say('输出 ¥', 'output ¥') + band.output_price_cny].join(' · '));
    });
    const hours = model.time_prices;
    if (hours?.periods?.length) {
      const zone = hours.timezone === 'Asia/Shanghai' ? say('北京时间', 'Beijing time') : hours.timezone;
      notes.push((hours.weekdays_only ? say('工作日 ', 'Weekdays ') : say('每天 ', 'Every day ')) + hours.periods.map(period =>
        period.start + '–' + period.end + say(' 按表中价格的 ' + period.price_factor + ' 倍计费', ' at ' + period.price_factor + '× the listed prices'))
        .join(say('，', ', ')) + say('（' + zone + '）', ' (' + zone + ')'));
    }
    return notes;
  };
  // Both the site and the console derive every pill from the same live rows.
  // Keep catalog order on ties and reset a retired selection on the next read.
  window.onebridgeFamilyFilters = (container, rows, current, key, allLabel) => {
    const counts = new Map();
    for (const {family} of rows) counts.set(family, (counts.get(family) || 0) + 1);
    if (!counts.has(current)) current = 'all';
    const options = [...counts].sort((a,b) => b[1] - a[1]);
    options.unshift(['all', rows.length]);
    container.replaceChildren(...options.map(([family, count]) => {
      const button = document.createElement('button');
      button.type = 'button';
      button.dataset[key] = family;
      button.setAttribute('aria-pressed', String(current === family));
      const name = family === 'all' ? allLabel : family === 'other' ? t('其他','Other') : family;
      const total = document.createElement('span');
      total.textContent = '(' + count + ')';
      button.append(name + ' ', total);
      return button;
    }));
    return current;
  };

  function drawPrices(){
    const body=by('pricing-tbody');if(!body)return;
    const all=prices?.items||[];
    const filters=by('proto-filters'),empty=by('pricing-empty');
    empty.hidden=all.length>0;
    by('price-families').hidden=by('pricing-table').hidden=!all.length;
    body.replaceChildren();
    if(!all.length){
      filter='all';
      filters.replaceChildren();
      const text=document.createElement('span');
      text.textContent=priceError?t('价目暂时无法加载，请刷新重试。','Prices could not be loaded. Refresh to retry.'):
        prices?t('精选模型接入中','Selected models coming soon'):t('正在加载价目…','Loading prices…');
      empty.replaceChildren(text);
      if(prices || priceError){
        const link=document.createElement('button');
        link.type='button';link.dataset.catalogChat='';
        link.textContent=t('在线咨询','Live chat');
        link.className='ml-3 text-tealcta-700 font-semibold';
        empty.append(link);
      }
      return;
    }
    filter = window.onebridgeFamilyFilters(filters, all, filter, 'filter', t('全部','All'));
    const items=all.filter(p=>filter==='all'||p.family===filter);
    for(const p of items){
      const row=body.insertRow();row.className='hover:bg-cream-50/80 transition';
      function cell(text,classes){const td=row.insertCell();td.className=classes;td.textContent=text;
        td.dataset.label=by('pricing-table').querySelectorAll('th')[td.cellIndex].textContent;return td;}
      cell(p.display_name||p.model_id,'py-4 pl-7 pr-4 font-mono font-bold text-charcoal-950 break-words');
      cell(p.family,'py-4 px-4 text-sm text-charcoal-700');
      cell('¥'+p.input_price_cny,'py-4 px-3 text-right font-mono font-semibold text-charcoal-950 tabular-nums whitespace-nowrap');
      cell('¥'+p.cache_read_price_cny,'py-4 px-3 text-right font-mono font-bold text-clay-600 tabular-nums whitespace-nowrap');
      cell(p.cache_write_price_cny==null?'—':'¥'+p.cache_write_price_cny,'py-4 px-3 text-right font-mono text-charcoal-700 tabular-nums whitespace-nowrap');
      cell('¥'+p.output_price_cny,'py-4 px-3 text-right font-mono text-charcoal-700 tabular-nums whitespace-nowrap');
      const label=p.tools.map(x=>toolNames[x]||x).join(' · ');
      cell(label,'py-4 pl-4 pr-7 text-right text-xs text-charcoal-500');
      const notes=window.onebridgePriceNotes(p,en());
      if(!notes.length)continue;
      const more=body.insertRow(),note=more.insertCell();
      more.className='price-note';note.colSpan=7;
      for(const text of notes){const line=document.createElement('p');line.textContent=text;note.append(line);}
    }
  }
  // The site and the console iframe share one public reader. Changes are
  // version-only signals. The conditional GET remains the sole price source.
  const endpoint='/api/v1/public/models';
  let etag='',lastRead=0,reading=false,again=false,watch,pollPrices,retry;
  let active=false;
  async function loadPrices(){
    if(!active)return;
    if(reading){again=true;return;}
    reading=true;lastRead=Date.now();
    const abort=new AbortController(),timeout=setTimeout(()=>abort.abort(),15000);
    try{
      const res=await fetch(endpoint,{cache:'no-cache',credentials:'omit',signal:abort.signal,
        headers:etag?{'If-None-Match':etag}:{}});
      if(res.status===304 && prices){lastRead=Date.now();return;}
      if(!res.ok)throw Error();
      const {code,data}=await res.json();
      if(code!==0 || !Number.isSafeInteger(data?.catalog_version) || data.currency!=='CNY' ||
        data.per_tokens!==1000000 || !Array.isArray(data.items))throw Error();
      prices=data;etag=res.headers.get('ETag')||'';priceError=false;lastRead=Date.now();
    }catch{
      if(prices)return;
      priceError=true;
    }finally{
      clearTimeout(timeout);reading=false;
      if(again){again=false;void loadPrices();}
    }
    window.dispatchEvent(new CustomEvent('onebridge-pricing',{detail:prices||null}));
    drawPrices();
  }
  function subscribe(){
    if(!active || !window.EventSource)return;
    watch=new EventSource(endpoint+'/events');
    watch.onmessage=e=>{
      if(!prices || Number(e.data)!==prices.catalog_version)void loadPrices();
    };
    watch.onerror=()=>{
      watch.close();
      // Back off if a previous gateway does not support notifications.
      if(active)retry=setTimeout(subscribe,60000);
    };
  }
  function startPrices(){
    if(active)return;
    active=true;
    if(prices)window.dispatchEvent(new CustomEvent('onebridge-pricing',{detail:prices}));
    void loadPrices().then(()=>{if(active&&!watch)subscribe();});
    pollPrices=setInterval(loadPrices,10*60_000);
  }
  function stopPrices(){
    active=false;clearInterval(pollPrices);clearTimeout(retry);
    watch?.close();watch=undefined;
  }
  function reactivate(){
    if(!document.hidden && Date.now()-lastRead>=5*60_000)void loadPrices();
  }
  const sitePrices=!!(by('pricing-tbody')||by('estimate-models'));
  const consolePrices=()=>document.documentElement.dataset.liveCatalog==='true';
  window.addEventListener('focus',reactivate);
  document.addEventListener('visibilitychange',reactivate);
  window.addEventListener('pagehide',stopPrices);
  window.addEventListener('pageshow',e=>{if(e.persisted&&(sitePrices||consolePrices()))startPrices();});
  document.addEventListener('onebridge-console-mode',()=>consolePrices()?startPrices():stopPrices());
  document.addEventListener('click',e=>{if(e.target.closest('[data-refresh-catalog]'))void loadPrices();});
  by('proto-filters')?.addEventListener('click',e=>{const b=e.target.closest('[data-filter]');if(b){filter=b.dataset.filter;drawPrices();}});
  const footerLabels={
    tagline:['面向开发者的透明 AI 算力网关与桌面配置中枢。','Transparent AI inference and desktop configuration for developers.'],
    g1:['产品与文档','Product & docs'],g2:['合规与支持','Legal & support'],guide:['用户手册','User guide'],downloads:['下载中心','Download center'],
    pricing:['官方价目','Pricing'],privacy:['隐私政策','Privacy Policy'],terms:['服务条款','Terms of Service'],copy:['© 2026 OneBridge. 保留所有权利。','© 2026 OneBridge. All rights reserved.']
  };
  function translate(){
    for(const el of document.querySelectorAll('footer [data-i18n^="footer."]')){const pair=footerLabels[el.dataset.i18n.slice(7)];if(pair)el.textContent=t(...pair);}
    by('chat-fab')?.setAttribute('aria-label',t('在线咨询','Live chat'));
    for(const el of document.querySelectorAll('[data-portal-copy]')){const val=copy[el.dataset.portalCopy];if(val)el.textContent=t(...val);}
    if(chatBox){by('chat-input').placeholder=t('输入你的产品或接入问题…','Ask a question…');showMessages();
      const quick=by('chat-quick');quick.replaceChildren();
      for(const q of [t('计费与充值','Billing and top-ups'),t('单笔实付满 ¥200，如何开票？','How do I request an invoice for a payment of ¥200 or more?'),t('WorkBuddy / Claude Code 接入','WorkBuddy / Claude Code setup')]){
        const b=document.createElement('button');b.type='button';b.className='no-scale px-2.5 py-1 rounded-full bg-cream-100 hover:bg-cream-200 text-[11px] font-medium text-charcoal-700';
        b.textContent=q;b.onclick=()=>void send(q);quick.append(b);}
    }
    for(const el of document.querySelectorAll('[data-zh][data-en]'))el.textContent=en()?el.dataset.en:el.dataset.zh;
    drawPrices();window.lucide?.createIcons();
  }
  let memberRevision=0;
  observeSession(async member=>{
    const revision=++memberRevision;
    document.querySelector('[data-brand-wordmark]')?.classList.toggle('max-[479px]:!hidden',member);
    if(!member)menuOpen(false);
    let email='',username='';
    if(member){
      try{
        const profile=await rt().request('identity');
        email=profile.email||'';
        username=profile.username?.trim()||email.split('@')[0];
      }catch{}
    }
    if(revision!==memberRevision)return;
    const next=member?'member:'+email:'visitor';
    if(next!==identity){
      identity=next;epoch++;last=0;operation=undefined;transcript.clear();
      if(chatBox){by('chat-feedback').textContent='';by('chat-input').value='';}
      if(open){showMessages();void poll();}
    }
    if(menu){
      const name=by('member-name'),address=by('member-email');
      name.textContent=name.title=username;
      address.textContent=address.title=email;
      by('member-initial').textContent=(Array.from(username)[0]||'•').toUpperCase();
    }
  });
  new MutationObserver(translate).observe(document.documentElement,{attributes:true,attributeFilter:['lang']});
  translate();
  if(sitePrices||consolePrices())startPrices();
  if(chatBox && here.searchParams.get('chat')==='1'){
    here.searchParams.delete('chat');
    history.replaceState(null,'',here);
    toggleChat(true,by('chat-fab'));
  }
})();
