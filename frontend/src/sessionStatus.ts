import { endWebSession } from './api/webSession'
import { refreshAuthTokens } from './api/tokenRefresh'

const permitted = new Set(['https://onebridge.site', 'https://api.onebridge.site'])
let parentOrigin = ''
let revision = 0
let member = { email: '', username: '' }

async function publish() {
  if (!parentOrigin) return
  const ownRevision = ++revision
  let authenticated = false
  const profile = { email: '', username: '' }
  try {
    const check = (token: string) => fetch('/api/v1/auth/me', {
      headers: { Authorization: 'Bearer ' + token },
      cache: 'no-store', credentials: 'omit', redirect: 'error'
    })
    const token = localStorage.getItem('auth_token')
    if (token) {
      let response = await check(token)
      if (response.status === 401 && localStorage.getItem('refresh_token')) {
        const refreshed = await refreshAuthTokens({failedAccessToken: token})
        response = await check(refreshed.access_token)
      }
      if (response.ok) {
        const result = await response.json()
        authenticated = result.code === 0 && Number(result.data?.id) > 0
        if (authenticated) {
          if (typeof result.data.email === 'string') profile.email = result.data.email
          if (typeof result.data.username === 'string') profile.username = result.data.username.trim()
        }
      }
    }
  } catch { /* Local storage may be unavailable in privacy mode. */ }
  if (ownRevision !== revision) return
  member = profile
  window.parent.postMessage({ type: 'onebridge-session', authenticated }, parentOrigin)
}
function visitorIdentity() {
  let value=localStorage.getItem('onebridge.support.visitor')
  if (!value || !/^[a-f0-9]{64}$/.test(value)){
    value=Array.from(crypto.getRandomValues(new Uint8Array(32)),n=>n.toString(16).padStart(2,'0')).join('')
    localStorage.setItem('onebridge.support.visitor',value)
  }
  return value
}
type Action={method:string;after?:number;operation_id?:string;content?:string}
async function action(a:Action){
  if(a.method==='logout'){await endWebSession();await publish();return {}}
  if (a.method === 'identity') return member
  const send=a.method==='send', active=a.method==='activity'
  if(!send&&!active&&a.method!=='messages')throw new Error('unknown action')
  const path=active?'/api/v1/client/session/activity':send?'/api/support/messages':'/api/support/messages?after='+Math.max(0,Number(a.after)||0)
  const run=(token:string|null)=>fetch(path,{method:send||active?'POST':'GET',redirect:'error',cache:'no-store',credentials:'omit',
    headers:{...(token?{Authorization:'Bearer '+token}:{'OneBridge-Visitor':visitorIdentity()}),...(send?{'Content-Type':'application/json'}:{})},
    body:send?JSON.stringify({content:a.content,operation_id:a.operation_id}):undefined})
  const token=localStorage.getItem('auth_token')
  if(active&&!token)return {}
  let r=await run(token)
  if(r.status===401&&token&&localStorage.getItem('refresh_token')){
    const pair=await refreshAuthTokens({failedAccessToken:token});r=await run(pair.access_token)
  }
  if(!r.ok)throw new Error('Request unavailable')
  return r.status===204?{}:(await r.json()).data
}
window.addEventListener('message',event => {
  if(window.parent===window||event.source!==window.parent||!permitted.has(event.origin))return
  parentOrigin=event.origin
  if(event.data==='onebridge-session-check'){void publish();return}
  if(event.data?.type!=='onebridge-action'||!event.ports[0]||typeof event.data.method!=='string')return
  const port=event.ports[0]
  void action(event.data).then(data=>port.postMessage({ok:true,data}),()=>port.postMessage({ok:false})).finally(()=>port.close())
})
window.addEventListener('storage', event => {
  if (!event.key || event.key === 'auth_token' || event.key === 'refresh_token') void publish()
})
