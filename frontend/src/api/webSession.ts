// Shared by the console and the minimal same-origin status frame.
export function clearWebSession() {
  for (const storage of [localStorage,sessionStorage]) {
    for (const key of ['auth_token','refresh_token','auth_user','token_expires_at','pending_auth_session','onebridge.support.visitor']) storage.removeItem(key)
  }
}
export async function endWebSession() {
  const access=localStorage.getItem('auth_token')
  const refresh=localStorage.getItem('refresh_token')
  if(access || refresh){
    const result=await fetch('/api/v1/auth/logout',{method:'POST',credentials:'same-origin',cache:'no-store',redirect:'error',
      headers:{'Content-Type':'application/json',...(access ? {Authorization:'Bearer '+access} : {})},
      body:JSON.stringify({refresh_token:refresh || ''})})
    if(!result.ok) throw new Error('Sign out unavailable')
  }
  clearWebSession()
}
