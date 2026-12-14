// The server supplies the privileged view only after verifying the operator.
const operatorUI=(()=>{
  const pending=new Map();
  let generation=0,timer;
  function rpc(send,action,fields={}){
    const call=crypto.randomUUID();
    return new Promise((done,fail)=>{
      const timeout=setTimeout(()=>{pending.delete(call);fail(Error('Request timed out'));},15000);
      pending.set(call,response=>{clearTimeout(timeout);response.ok?done(response.value):fail(Error('Operation failed'));});
      send('manage',{action,call,...fields});
    });
  }
  function resolve(response){const fn=pending.get(response.rpc);if(fn){pending.delete(response.rpc);fn(response);}}
  function element(tag,cls,text){
    const el=document.createElement(tag);el.className=cls;if(text!==undefined)el.textContent=text;return el;
  }
  function mount(root,state,send){
    const current=++generation;clearTimeout(timer);
    if(!root||!state.isAdmin||state.role!=='admin'||!state.managementView)return;
    if(state.adminTab==='notices'||state.adminTab==='codes'){
      operatorCommerce(root,state.adminTab,(action,data)=>rpc(send,action,data),state.lang);return;
    }
    const templates=document.createElement('template');templates.innerHTML=state.managementView;
    const chat=state.adminTab==='chats';
    root.replaceChildren(templates.content.querySelector(chat?'#operator-chat':'#operator-prices').content.cloneNode(true));
    const t=(zh,en)=>state.lang==='en'?en:zh;
    const sel=q=>root.querySelector(q);
    root.querySelectorAll('[data-zh]').forEach(el=>el.textContent=t(el.dataset.zh,el.dataset.en));
    const status=element('div','text-xs text-charcoal-500 mt-2');status.setAttribute('role','status');root.append(status);
    const alive=()=>generation===current&&root.isConnected&&state.role==="admin"&&!root.hidden&&status.isConnected;
    const failure=()=>{if(alive())status.textContent=t('操作未完成，请重试。','Unable to complete this request. Try again.');};
    const api=(action,data)=>rpc(send,action,data);
    if(chat){
      const list=sel('[data-session-list]'),thread=sel('[data-thread]'),form=sel('form'),reply=sel('input'),close=sel('[data-close-chat]'),more=sel('[data-load-more]');
      reply.placeholder=t('输入回复内容…','Write your reply…');
      let selected='',cursor=0,selection=0,offset=0,history=[],running=false,operation;
      const name=s=>s.email||t('访客 ','Visitor ')+s.visitor_label;
      function choose(s){
        if(s.session_id!==selected){selected=s.session_id;cursor=0;selection++;operation=undefined;reply.value='';thread.replaceChildren();}
        sel('[data-correspondent]').textContent=name(s);
        close.disabled=s.status==='closed';
        close.textContent=close.disabled?t('已关闭','Closed'):t('关闭会话','Close conversation');
      }
      async function sync(){
        if(!alive()||running)return;
        running=true;clearTimeout(timer);
        try{
          if(document.hidden)return;
          const page=await api('inbox',{offset});
          if(!alive())return;
          history=offset===0?page.items:[...history.slice(0,offset),...page.items];more.hidden=page.items.length<100;
          const badge=document.getElementById('admin-unread-badge');
          const unread=history.reduce((sum,s)=>sum+s.unread_admin_count,0);
          if(badge){badge.hidden=!unread;badge.textContent=String(unread);}
          const item=history.find(r=>r.session_id===selected)||history[0];
          reply.disabled=!item;form.querySelector('button').disabled=!item;close.hidden=!item;
          if(!item){list.textContent=t('暂无咨询会话','No conversations');return;}
          choose(item);
          list.replaceChildren(...history.map(s=>{
            const b=element('button','no-scale w-full text-left p-3.5 rounded-2xl transition '+(s.session_id===selected?'bg-white border border-cream-300 shadow-sm':'hover:bg-white/70'));
            const h=element('div','flex items-center justify-between gap-2');h.append(element('span','font-bold text-xs text-charcoal-950 truncate',name(s)));
            if(s.unread_admin_count)h.append(element('span','px-1.5 py-0.5 rounded-full bg-clay-500 text-white text-[10px] font-bold',s.unread_admin_count));b.append(h,element('div','text-xs text-charcoal-500 truncate mt-1',s.preview));
            b.onclick=()=>{choose(s);void sync();};return b;
          }));
          const bound=selection;
          let moreMessages;
          do{
            const page=await api('messages',{session:selected,after:cursor});
            if(!alive()||selection!==bound)return;
            for(const m of page.messages){
              const admin=m.sender_role==='admin',row=element('div','flex '+(admin?'justify-end':'justify-start'));
              const box=element('div','max-w-[80%] px-4 py-2.5 rounded-2xl text-xs leading-relaxed break-words '+(admin?'bg-charcoal-950 text-cream-50':'bg-white border border-cream-200 text-charcoal-900'));
              box.append(element('div','whitespace-pre-wrap',m.content),element('div','text-[10px] opacity-60 mt-1 text-right',new Date(m.created_at).toLocaleTimeString()));
              row.append(box);thread.append(row);cursor=m.id;
            }
            if(page.messages.length)thread.scrollTop=thread.scrollHeight;
            moreMessages=page.has_more;
          }while(moreMessages);
          if(cursor&&item.unread_admin_count)await api('read',{session:selected,through:cursor});
          status.textContent='';
        }catch{failure();}finally{running=false;if(alive())timer=setTimeout(sync,1800);}
      }
      more.onclick=()=>{offset=history.length;void sync();};
      close.onclick=async()=>{try{await api('close',{session:selected});await sync();}catch{failure();}};
      form.onsubmit=async e=>{
        e.preventDefault();const content=reply.value.trim(),session=selected;if(!content||!session||reply.disabled)return;
        if(!operation||operation.content!==content||operation.session!==session)operation={content,session,operation:crypto.randomUUID()};
        reply.disabled=true;
        try{await api('reply',operation);if(selected===session){reply.value='';operation=undefined;}await sync();}
        catch{failure();}finally{reply.disabled=false;}
      };
      void sync();return;
    }
    const tbody=sel('[data-prices]'),recalc=sel('#a-recalc-2x'),publish=sel('#a-publish-price');
    const announce=sel('#a-publish-reference'),withdraw=sel('#a-withdraw-reference');
    let draft,edition,dirty=new Map(),saving=false;
    const keys=['input_price_cny','cache_read_price_cny','output_price_cny'];
    function referenceItems(){
      return draft.items.filter(row=>!row.is_public&&keys.every(k=>row[k]!=null))
        .map(row=>({model_id:row.model_id,...Object.fromEntries(keys.map(k=>[k,row[k]]))}));
    }
    function referenceControls(){
      const count=referenceItems().length;
      announce.disabled=saving||dirty.size>0||count===0;
      withdraw.disabled=saving||dirty.size>0||edition.items.length===0;
      sel('[data-reference-count]').textContent=t(
        '可预告 '+count+' 条 · 已发布参考价 '+edition.items.length+' 条',
        count+' eligible · '+edition.items.length+' reference prices published');
    }
    function draw(){
      tbody.replaceChildren();
      for(const row of draft.items){
        const tr=tbody.insertRow(),td=(cls,txt)=>{const cell=tr.insertCell();cell.className=cls;if(txt!=null)cell.textContent=txt;return cell;};
        td('py-3.5 pr-3 font-mono font-bold text-charcoal-950',row.model_id);
        td('py-3.5 px-3 text-right font-mono text-charcoal-400',row.mean_input_cny==null?'—':'¥'+row.mean_input_cny);
        const edit=dirty.get(row.model_id)||{model_id:row.model_id,is_public:row.is_public,...Object.fromEntries(keys.map(k=>[k,row[k]??'']))};
        keys.forEach(k=>{
          const f=element('input','w-20 text-right font-mono px-2 py-1 rounded-lg border border-cream-300 bg-cream-50');
          f.type='number';f.min='0';f.step='0.01';f.value=edit[k];f.setAttribute('aria-label',row.model_id+' '+k);
          f.oninput=()=>{edit[k]=f.value;dirty.set(row.model_id,edit);publish.disabled=false;referenceControls();};
          td('py-3.5 px-3 text-right').append(f);
        });
        const toggle=element('button','ob-switch');
        toggle.setAttribute('role','switch');toggle.setAttribute('aria-checked',String(edit.is_public));
        toggle.setAttribute('aria-label',row.model_id+' '+t('对外开放','Public'));
        toggle.append(element('span','ob-switch-thumb'));
        toggle.type='button';toggle.disabled=!row.can_publish&&!edit.is_public;
        toggle.onclick=()=>{edit.is_public=!edit.is_public;dirty.set(row.model_id,edit);draw();};td('py-3.5 pl-3 text-right').append(toggle);
      }
      if(!draft.items.length){const c=tbody.insertRow().insertCell();c.colSpan=6;c.textContent=t('暂无模型','No models');}
      publish.disabled=saving||!dirty.size;
      referenceControls();
    }
    async function load(){[draft,edition]=await Promise.all([api('prices'),api('references')]);if(alive())draw();}
    async function publishReferences(items){
      if(saving||!draft||!edition||dirty.size)return;
      saving=true;recalc.disabled=true;draw();
      root.querySelectorAll('input,[role=switch]').forEach(el=>el.disabled=true);
      try{
        await api('publishReferences',{publication:{expected_version:edition.reference_version,items}});
        await load();
        status.textContent=items.length?t('标准参考价已发布。','Reference prices published.'):t('参考价已撤回。','Reference prices withdrawn.');
      }catch{
        if(alive())status.textContent=t('发布未完成，请重新打开价目表后核对。','Publication did not complete. Reopen pricing to review the current draft.');
      }finally{saving=false;recalc.disabled=false;if(alive()&&draft)draw();}
    }
    announce.onclick=()=>publishReferences(referenceItems());
    withdraw.onclick=()=>publishReferences([]);
    recalc.onclick=async()=>{
      if(saving)return;
      saving=true;recalc.disabled=true;publish.disabled=true;
      root.querySelectorAll('input,[role=switch]').forEach(el=>el.disabled=true);
      try{const latest=await api('prices');if(latest.pricing_version!==draft.pricing_version){status.textContent=t('价目表已更新，请重新打开。','Prices have changed. Reopen the catalogue.');return;}
        for(const r of latest.items){const values=[r.suggested_input,r.suggested_cache_read,r.suggested_output];
          if(values.some(v=>v==null))continue;
          dirty.set(r.model_id,{model_id:r.model_id,is_public:dirty.get(r.model_id)?.is_public??r.is_public,...Object.fromEntries(keys.map((k,i)=>[k,values[i]]))});}
        draw();status.textContent=t('已重算有完整报价的模型。','Updated models with complete quotes.');
      }catch{failure();}finally{saving=false;recalc.disabled=false;if(alive()&&draft)draw();}
    };
    publish.onclick=async()=>{
      if(saving||!dirty.size)return;saving=true;publish.disabled=true;recalc.disabled=true;
      root.querySelectorAll('input,[role=switch]').forEach(el=>el.disabled=true);
      try{const result=await api('publish',{publication:{expected_version:draft.pricing_version,changes:[...dirty.values()]}});
        dirty.clear();await load();status.textContent=t('已发布版本 ','Published version ')+result.pricing_version;
      }catch{failure();}finally{saving=false;recalc.disabled=false;if(alive()&&draft)draw();}
    };
    load().catch(failure);
  }
  return {mount,resolve};
})();
