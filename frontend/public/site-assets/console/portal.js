(() => {
  const by=id=>document.getElementById(id);
  const en=()=>document.documentElement.lang.startsWith('en');
  const t=(zh,english)=>en()?english:zh;
  const copy={
    status:['服务运行正常','Service operational'],chatLink:['在线咨询','Live chat'],billing:['透明账单','Billing'],supportLabel:['官方技术支持 ·','Official support ·'],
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
      const opener=event.target.closest('#chat-fab,#footer-open-chat,#btn-cta-support,#guide-open-chat,#u-open-chat');
      if(opener)toggleChat(opener===fab?!open:true,opener);
    });
    document.addEventListener('onebridge-console-mode',event=>{
      if (event.detail==='admin' && open) toggleChat(false);
    });
    by('chat-close').onclick=()=>toggleChat(false);
    document.addEventListener('visibilitychange',()=>{clearTimeout(timer);if(!document.hidden)void poll();});
  }
  document.addEventListener('keydown',e=>{if(e.key==='Escape'){menuOpen(false);if(open)toggleChat(false);}});
  function drawPrices(){
    const body=by('pricing-tbody');if(!body)return;
    const announced=prices?.reference_prices?.items||[];
    const referenceIds=new Set(announced.map(p=>p.model_id));
    const all=[...(prices?.items||[]),...announced];
    const note=by('reference-price-note');
    if(note)note.hidden=announced.length===0;
    const family=id=>{
      const model=id.toLowerCase().split('/').pop();
      if(model.startsWith('claude'))return 'Claude';
      if(/^(gpt|codex|chatgpt|o[1-9](?:-|$))/.test(model))return 'OpenAI / Codex';
      if(model.startsWith('deepseek'))return 'DeepSeek';
      if(model.startsWith('gemini'))return 'Gemini';
      if(model.startsWith('grok'))return 'Grok';
      return 'other';
    };
    const families=[...new Set(all.map(p=>family(p.model_id)))].sort();
    if(filter!=='all'&&!families.includes(filter))filter='all';
    const items=all.filter(p=>filter==='all'||family(p.model_id)===filter);
    const name=f=>f==='all'?t('全部模型','All models'):f==='other'?t('其他','Other'):f;
    const filters=by('proto-filters');
    filters.replaceChildren(...['all',...families].map(f=>{
      const b=document.createElement('button'),selected=f===filter;
      b.type='button';b.dataset.filter=f;b.textContent=name(f);
      b.className='no-scale whitespace-nowrap px-3.5 py-1.5 rounded-lg text-xs font-semibold transition '+(selected?'bg-charcoal-950 text-cream-50 shadow-sm':'text-charcoal-500 hover:text-charcoal-950');
      b.setAttribute('aria-pressed',String(selected));return b;
    }));
    body.replaceChildren();
    for(const p of items){
      const row=body.insertRow();row.className='hover:bg-cream-50/80 transition';
      function cell(text,classes){const td=row.insertCell();td.className=classes;td.textContent=text;return td;}
      cell(p.model_id,'py-4 pl-7 pr-4 font-mono font-bold text-charcoal-950 break-words');
      cell(name(family(p.model_id)),'py-4 px-4 text-sm text-charcoal-700');
      cell('¥'+p.input_price_cny,'py-4 px-4 text-right font-mono font-semibold text-charcoal-950 tabular-nums whitespace-nowrap');
      cell('¥'+p.cache_read_price_cny,'py-4 px-4 text-right font-mono font-bold text-clay-600 tabular-nums whitespace-nowrap');
      cell('¥'+p.output_price_cny,'py-4 px-4 text-right font-mono text-charcoal-700 tabular-nums whitespace-nowrap');
      const label=referenceIds.has(p.model_id)?t('暂未开放调用','Not available for use'):p.tools.map(x=>toolNames[x]||x).join(' · ');
      cell(label,'py-4 pl-4 pr-7 text-right text-xs text-charcoal-500');
    }
    if(!items.length){const cell=body.insertRow().insertCell();cell.colSpan=6;cell.className='py-6 text-center text-charcoal-500';
      cell.textContent=priceError?t('价目暂时无法加载，请刷新重试。','Prices could not be loaded. Refresh to retry.'):prices?t('模型价目准备中。需要报价可联系在线咨询。','Pricing will be available here. Contact support for a quote.'):t('正在加载价目…','Loading prices…');}
  }
  async function loadPrices(){
    if(!by('pricing-tbody')&&!by('estimate-models'))return;
    try{
      const url=by('pricing-tbody')?'/api/public/pricing?view=website':'/api/public/pricing';
      const res=await fetch(url,{cache:'no-store',credentials:'omit'});
      if(!res.ok)throw Error();
      const json=await res.json();if(json.code!==0||!Array.isArray(json.data?.items))throw Error();
      prices=json.data;priceError=false;window.dispatchEvent(new CustomEvent('onebridge-pricing',{detail:prices}));
    }catch{priceError=true;}drawPrices();
  }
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
      for(const q of [t('计费与充值','Billing and top-ups'),t('单笔实付满 ¥500，如何开票？','How do I request an invoice for a payment of ¥500 or more?'),t('WorkBuddy / Claude Code 接入','WorkBuddy / Claude Code setup')]){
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
  translate();void loadPrices();
  window.addEventListener('pageshow',e=>{if(e.persisted)void loadPrices();});
})();
