import { refreshAuthTokens } from './api/tokenRefresh'

const permitted = new Set(['https://onebridge.site', 'https://api.onebridge.site'])
let parentOrigin = ''
let revision = 0

async function publish() {
  if (!parentOrigin) return
  const ownRevision = ++revision
  let authenticated = false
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
      }
    }
  } catch { /* Local storage may be unavailable in privacy mode. */ }
  if (ownRevision === revision) window.parent.postMessage({type:'onebridge-session', authenticated}, parentOrigin)
}
window.addEventListener('message',event => {
  if (window.parent === window || event.source !== window.parent || !permitted.has(event.origin) || event.data !== 'onebridge-session-check') return
  parentOrigin = event.origin
  void publish()
})
window.addEventListener('storage', event => {
  if (!event.key || event.key === 'auth_token' || event.key === 'refresh_token') void publish()
})
