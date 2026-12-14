// Keep invitation codes on the first-party site until the visitor signs in.
function onebridgeAuthURL(path) {
  const url=new URL(path,'https://api.onebridge.site');
  if(!['/login','/register'].includes(url.pathname))return url.href;
  const key='onebridge.invite', pattern=/^[A-Za-z0-9_-]{4,32}$/;
  const code=new URLSearchParams(location.search).get('ref');
  let invitation;
  if(code && pattern.test(code)) invitation={code,expires:Date.now()+30*86400000};
  try {
    if(invitation)localStorage.setItem(key,JSON.stringify(invitation));
    else invitation=JSON.parse(localStorage.getItem(key));
    if(invitation?.expires<=Date.now())localStorage.removeItem(key);
  } catch { /* Private storage may be unavailable. */ }
  if(invitation?.expires>Date.now() && pattern.test(invitation.code))url.searchParams.set('ref',invitation.code);
  return url.href;
}
function prepareInvitation() {
  onebridgeAuthURL('/register');
  for(const link of document.querySelectorAll('a[href]')){
    if(link.origin==='https://api.onebridge.site' && ['/login','/register'].includes(link.pathname))link.href=onebridgeAuthURL(link.pathname+link.search);
  }
}
if(window.top===window){
  if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',prepareInvitation);
  else prepareInvitation();
}
function observeSession(notify) {
  const render=notify;
  notify=(signedIn,...args)=>{
    if(signedIn===true){try{localStorage.removeItem('onebridge.invite');}catch{}}
    render(signedIn,...args);
  };
  if(window.onebridgeSession){
    window.onebridgeSession.subscribe(notify);
    return;
  }
  const origin='https://api.onebridge.site', subscribers=new Set([notify]);
  const frame=document.createElement('iframe');
  frame.hidden=true;frame.title='OneBridge';frame.setAttribute('aria-hidden','true');
  let ready, lastActivity=0, member=false;
  const loaded=new Promise(resolve=>{ready=resolve;});
  const check=()=>frame.contentWindow?.postMessage('onebridge-session-check',origin);
  async function request(method,fields={}){
    await Promise.race([loaded,new Promise((_,fail)=>setTimeout(()=>fail(new Error('Session unavailable')),8000))]);
    const channel=new MessageChannel();
    return new Promise((resolve,reject)=>{
      const close=()=>{clearTimeout(timer);channel.port1.close();};
      const timer=setTimeout(()=>{close();reject(new Error('Request timed out'));},12000);
      channel.port1.onmessage=({data})=>{close();if(data?.ok)resolve(data.data);else reject(new Error('Request unavailable'));};
      frame.contentWindow.postMessage({type:'onebridge-action',...fields,method},origin,[channel.port2]);
    });
  }
  window.onebridgeSession={request,subscribe(fn){subscribers.add(fn);fn(member);}};
  window.addEventListener('message',event=>{
    if(event.origin!==origin||event.source!==frame.contentWindow||event.data?.type!=='onebridge-session'||typeof event.data.authenticated!=='boolean')return;
    member=event.data.authenticated;for(const fn of subscribers)fn(member);
  });
  frame.onload=()=>{ready();check();};
  frame.src=origin+'/session-status.html';document.body.append(frame);
  function activity(e){
    if(!e.isTrusted||!member||document.hidden||Date.now()-lastActivity<60000)return;
    lastActivity=Date.now();request('activity').catch(()=>{});
  }
  for(const e of ['pointerdown','keydown','wheel'])document.addEventListener(e,activity,{passive:true});
  document.addEventListener('visibilitychange',()=>{if(!document.hidden)check();});
  window.addEventListener('pageshow',check);
}
