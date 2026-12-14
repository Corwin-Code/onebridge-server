import { endWebSession } from './api/webSession'
import { refreshAuthTokens } from './api/tokenRefresh'

const permitted = new Set(['https://onebridge.site', 'https://api.onebridge.site'])
let parentOrigin = ''
let revision = 0
let member = { email: '', username: '' }
let checking = Promise.resolve()
let memoryVisitor = ''

function stored(key: string) {
  try { return localStorage.getItem(key) } catch { return null }
}

async function checkAccount(token: string) {
  const check = (access: string) => fetch('/api/v1/auth/me', {
    headers: { Authorization: 'Bearer ' + access },
    cache: 'no-store', credentials: 'omit', redirect: 'error'
  })
  const refresh = stored('refresh_token')
  const response = await check(token)
  if (response.status !== 401) return response
  if (stored('auth_token') !== token || stored('refresh_token') !== refresh) return response
  if (refresh) {
    try {
      const pair = await refreshAuthTokens({ failedAccessToken: token })
      return check(pair.access_token)
    } catch (error) {
      if ((error as { response?: { status?: number } }).response?.status !== 401) throw error
    }
  }
  // Only discard a definitively rejected pair. A concurrent sign-in or refresh wins.
  if (stored('auth_token') === token && stored('refresh_token') === refresh) {
    for (const key of ['auth_token', 'auth_user', 'token_expires_at', 'refresh_token']) localStorage.removeItem(key)
  }
  return response
}

async function publish() {
  if (!parentOrigin) return
  const ownRevision = ++revision
  let authenticated = false
  const profile = { email: '', username: '' }
  try {
    const token = stored('auth_token')
    if (token) {
      const response = await checkAccount(token)
      if (response.ok) {
        const result = await response.json()
        authenticated = result.code === 0 && Number(result.data?.id) > 0
        if (authenticated) {
          if (typeof result.data.email === 'string') profile.email = result.data.email
          if (typeof result.data.username === 'string') profile.username = result.data.username.trim()
        }
      }
    }
  } catch { /* Keep credentials intact on transient failures. */ }
  if (ownRevision !== revision) return
  member = profile
  window.parent.postMessage({ type: 'onebridge-session', authenticated }, parentOrigin)
}

function syncSession() {
  checking = publish()
  return checking
}

function visitorIdentity() {
  const key = 'onebridge.support.visitor'
  const saved = stored(key)
  if (saved && /^[a-f0-9]{64}$/.test(saved)) return saved
  if (memoryVisitor) return memoryVisitor
  const value = Array.from(crypto.getRandomValues(new Uint8Array(32)), n => n.toString(16).padStart(2, '0')).join('')
  try { localStorage.setItem(key, value) } catch { memoryVisitor = value }
  return value
}

type Action = { method: string; after?: number; operation_id?: string; content?: string; source?: string }
async function action(a: Action) {
  if (a.method === 'logout') {
    await endWebSession()
    memoryVisitor = ''
    await syncSession()
    return {}
  }
  if (a.method === 'identity') return member
  const send = a.method === 'send', active = a.method === 'activity'
  if (!send && !active && a.method !== 'messages') throw new Error('unknown action')
  // The first poll can arrive before /auth/me and the rotating refresh have settled.
  const sender = member.email
  const initialToken = stored('auth_token')
  await checking
  const token = stored('auth_token')
  if (send && (sender !== member.email || (sender && !token) || Boolean(initialToken) !== Boolean(token))) {
    throw new Error('Session changed')
  }
  if (active && !token) return {}
  const path = active ? '/api/v1/client/session/activity' : send ? '/api/support/messages'
    : '/api/support/messages?after=' + Math.max(0, Number(a.after) || 0)
  const run = (access: string | null) => fetch(path, {
    method: send || active ? 'POST' : 'GET', redirect: 'error', cache: 'no-store', credentials: 'omit',
    headers: {
      ...(access ? { Authorization: 'Bearer ' + access } : { 'OneBridge-Visitor': visitorIdentity() }),
      ...(send ? { 'Content-Type': 'application/json' } : {})
    },
    body: send ? JSON.stringify({ content: a.content, operation_id: a.operation_id, source: a.source }) : undefined
  })
  let response = await run(token)
  if (response.status === 401 && token) {
    const owner = member.email
    await syncSession()
    const renewed = stored('auth_token')
    // Never replay a member's text as a guest or another account.
    if (renewed && renewed !== token && owner && owner === member.email) response = await run(renewed)
    else if (!renewed && !active && !send) response = await run(null)
  }
  if (!response.ok) throw new Error('Request unavailable')
  return response.status === 204 ? {} : (await response.json()).data
}

window.addEventListener('message', event => {
  if (window.parent === window || event.source !== window.parent || !permitted.has(event.origin)) return
  parentOrigin = event.origin
  if (event.data === 'onebridge-session-check') { void syncSession(); return }
  if (event.data?.type !== 'onebridge-action' || !event.ports[0] || typeof event.data.method !== 'string') return
  const port = event.ports[0]
  void action(event.data).then(data => port.postMessage({ ok: true, data }), () => port.postMessage({ ok: false })).finally(() => port.close())
})
window.addEventListener('storage', event => {
  if (!event.key || event.key === 'auth_token' || event.key === 'refresh_token') void syncSession()
})
