<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import QRCode from 'qrcode'
import { endWebSession } from '@/api/webSession'
import api from '@/api/client'
import { getCurrentUser } from '@/api/auth'
import { useAuthStore } from '@/stores/auth'
import DeviceKeyDialog from '@/components/keys/DeviceKeyDialog.vue'

const auth = useAuthStore()
const frame = ref<HTMLIFrameElement>()
const rotation=ref<{ id: string; label: string }>()
const issuingFor = ref<number | null>(null)
const router = useRouter(), route = useRoute()
let channel: MessagePort | undefined, timer: ReturnType<typeof setTimeout> | undefined
let finishingBinding = false
let noticePoll: ReturnType<typeof setTimeout> | undefined
let noticeEpoch = 0
async function watchNotices(user: number) {
  clearTimeout(noticePoll)
  const epoch = ++noticeEpoch
  async function refresh() {
    if (epoch !== noticeEpoch || !['Dashboard','AdminDashboard'].includes(String(route.name)) || user !== auth.user?.id) return
    try {
      const page = await get('/client/notifications')
      if (epoch === noticeEpoch) channel?.postMessage({announcements: page.items})
    } catch {
      // Keep the last visible notices while the connection recovers.
    } finally {
      if (epoch === noticeEpoch) noticePoll = setTimeout(refresh, 10_000)
    }
  }
  await refresh()
}
let account = 0, admin = false, revision = 0, paying = false
type Product = { product_id: string; amount_cny_fen: string; methods: string[] }
let products: Product[] = []
const get = async (url:string) => (await api.get(url,{headers:{'OneBridge-Contract':'0.1.0-draft.5'}})).data
const portalGet = async (url:string) => (await api.get(url,{baseURL:'/api'})).data
const portalPost = async (url:string,body:unknown) => (await api.post(url,body,{baseURL:'/api'})).data
const notice = (message:string) => channel?.postMessage({notice:message})
const english = () => localStorage.getItem('onebridge.console.lang') === 'en'
const words = (zh:string,en:string) => english()?en:zh
async function readKeys() {
  const items = []
  let cursor = ''
  do {
    const page = await get('/client/api-keys?limit=100'+(cursor?'&cursor='+encodeURIComponent(cursor):''))
    items.push(...page.items)
    cursor = page.next_cursor || ''
  } while(cursor)
  return {items}
}
async function load() {
  const version=++revision
  clearTimeout(noticePoll);noticeEpoch++
  const {data:me}=await getCurrentUser()
  if(version!==revision)return
  const caps=me.role==='admin' ? await get('/client/session/capabilities') : undefined
  if(version!==revision)return
  account=me.id;admin=caps?.manage_console===true
  const role=route.name==='AdminDashboard'?'admin':'user'
  if(role==='admin' && !admin){await router.replace('/dashboard');return}
  if (route.query.binding && !finishingBinding) {
    finishingBinding = true
    const complete=route.query.binding==='complete'
    try {
      if(complete) await api.post('/client/account/bindings/complete')
      notice(complete?words('登录方式已绑定。','Sign-in method linked.'):words('已取消绑定。','Link cancelled.'))
    } catch {notice(words('未能绑定该账号，请重新操作。','Could not link this account. Try again.'))}
    finally {
      await router.replace({path:'/dashboard',query:{tab:'account'}})
      finishingBinding=false
    }
  }
  const [details, alerts]=await Promise.all([get('/client/account/profile'),get('/client/account/balance-alert')])
  if(version!==revision)return
  const snapshot:Record<string,unknown>={role,isAdmin:admin,tab:route.query.tab,person:{
    email:me.email, username:details.nickname, avatar:details.avatar, bindings:details.bindings, alerts,
    status:me.status, created:me.created_at
  }}
  if(role==='admin'){
    const [ops,view]=await Promise.all([get('/admin/onebridge/operations'),portalGet('/admin/portal')])
    if(version!==revision)return
    Object.assign(snapshot,{ops,managementView:view.template});products=[]
  }else{
    const [profile,summary,activity,devices,referral,orders,denominations]=await Promise.all([get('/client/profile'),get('/client/billing/summary'),get('/client/billing/activity'),readKeys(),get('/client/referrals/invite').catch(()=>undefined),get('/client/billing/orders'),get('/client/billing/denominations')])
    const [commission,redemptions]=await Promise.all([get('/client/referrals/balance'),get('/client/codes/history')])
    if(version!==revision)return
    Object.assign(snapshot,{redemptions,profile,summary,activity,devices,orders,denominations,commission,liveCatalog:true,referral:referral && {aff_count:referral.aff_count,aff_code:referral.aff_code}})
    products=profile.topup_products || []
  }
  if(version===revision){channel?.postMessage({snapshot});if(role==='user')void watchNotices(account)}
}
const orderKey=()=>'onebridge:checkout:'+account
type Intent = {
  operation: string
  product: string
  method: string
  couponHash?: string
  expectedFen?: number
  id?: string
}
function pending(): Intent | undefined {
  try { return JSON.parse(localStorage.getItem(orderKey()) || 'null') || undefined }
  catch { return undefined }
}
async function couponFingerprint(code: string) {
  if (!code) return undefined
  const bytes = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(code)))
  return Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
}
async function poll(id:string) {
  clearTimeout(timer)
  const version=revision, owner=account
  const d=await get('/client/topups/'+encodeURIComponent(id))
  if(version!==revision || owner!==account)return
  if(['credited','expired','cancelled','partially_refunded','refunded'].includes(d.state)){
    localStorage.removeItem(orderKey());notice(d.state);await load();return
  }
  timer=setTimeout(()=>void poll(id).catch(()=>notice(words('暂时无法查询订单，请重新打开控制台。','Order status unavailable. Reopen the console to retry.'))),2500)
}
async function checkout(product: string, method: string, coupon?: string, expectedFen?: number) {
  if (paying || !account || !products.some(p => p.product_id === product && p.methods.includes(method))) return
  paying = true
  try {
    const code = (coupon || '').trim().toUpperCase()
    const couponHash = await couponFingerprint(code)
    const key = orderKey()
    const previous = pending()
    if (previous && (previous.product !== product || previous.method !== method || previous.couponHash !== couponHash)) {
      if (previous.id) await poll(previous.id)
      notice(words('请先查询上一笔充值订单。', 'Check your previous top-up order first.'))
      return
    }
    const intent: Intent = previous || {operation: crypto.randomUUID(), product, method, couponHash, expectedFen}
    localStorage.setItem(key, JSON.stringify(intent))
    try {
      const {data} = await api.post('/client/topups', {
        product_id: intent.product, method: intent.method, coupon_code: code || undefined,
        expected_fen: intent.expectedFen,
      }, {headers: {'Idempotency-Key': intent.operation}})
      intent.id = data.order.order_id
      localStorage.setItem(key, JSON.stringify(intent))
      if (data.qr_payload) {
        channel?.postMessage({qr: await QRCode.toDataURL(data.qr_payload), status: words('等待付款', 'Awaiting payment')})
      }
    } catch (error) {
      const failure = error as {reason?: string; metadata?: {order_id?: string}}
      if (failure.metadata?.order_id) {
        intent.id = failure.metadata.order_id
        localStorage.setItem(key, JSON.stringify(intent))
        await poll(intent.id)
      } else if (['coupon_unavailable', 'quote_changed', 'quote_required', 'channel_unavailable', 'unsupported_payment_method'].includes(failure.reason || '')) {
        localStorage.removeItem(key)
      }
      throw error
    }
    if (intent.id) await poll(intent.id)
  } finally {
    paying = false
  }
}
function loaded(){
  channel?.close()
  const {port1,port2}=new MessageChannel()
  channel=port1
  port1.onmessage=async({data})=>{
    try{
      switch(data.name){
        case 'ready': await load();if(pending()?.id)await poll(pending()!.id!);break
        case 'user': await router.push('/dashboard');break
        case 'admin': if(admin)await router.push('/admin/dashboard');break
        case 'account': await router.push({path:'/dashboard',query:{tab:'account'}});break
        case 'saveProfile':
          await api.patch('/client/account/profile',data.fields)
          await load();notice(words('资料已保存。','Profile saved.'));break
        case 'saveAlert':
          await api.put('/client/account/balance-alert',data.fields)
          await load();notice(words('低余额提醒设置已保存。','Balance alert settings saved.'));break
        case 'linkProvider':
        case 'unlinkProvider': {
          const provider=data.fields?.provider
          if(!account || !['github','google'].includes(provider))return
          if(data.name==='linkProvider'){
            const {data:link}=await api.post('/client/account/bindings/'+provider+'/start')
            const target=new URL(link.authorize_url)
            if(target.protocol==='https:')location.assign(target.href)
          }else{
            await api.delete('/client/account/bindings/'+provider)
            await endWebSession().catch(()=>{})
            location.replace('/login?redirect='+encodeURIComponent('/dashboard?tab=account'))
          }
          break
        }
        case 'logout': await endWebSession();location.replace('https://onebridge.site/?signed_out=1');break
        case 'password': {
          // The account sets or changes its password after a code sent to its mailbox.
          const args=data.fields
          if(!account || account!==auth.user?.id)return
          try{
            let value
            if(args.action==='code')value=(await api.post('/client/account/password/code',{})).data
            else if(args.action==='set'){
              // Every session of the account ended with the old password. The reply signs this page back in.
              const {data:session}=await api.put('/client/account/password',{challenge_id:args.challenge,code:args.code,new_password:args.password})
              auth.setAuthFromResponse(session)
            }else return
            channel?.postMessage({passwordReply:args.call,ok:true,value})
          }catch(error){
            const failure=error as {reason?: string; retry_after_seconds?: number}
            channel?.postMessage({passwordReply:args.call,ok:false,reason:failure.reason,wait:failure.retry_after_seconds})
          }
          break
        }
        case 'referralTransfer': {
          if (!account) return
          const key='onebridge:referral:'+account
          const operation=localStorage.getItem(key) || crypto.randomUUID()
          localStorage.setItem(key,operation)
          await api.post('/client/referrals/transfer',{}, {headers:{'Idempotency-Key':operation}})
          localStorage.removeItem(key)
          await load();notice(words('返佣已转入可用余额。','Commission transferred to your available balance.'));break
        }
        case 'invoice': {
          const id=encodeURIComponent(String(data.fields.id))
          await api.post('/client/topups/'+id+'/invoice')
          await load();break
        }
        case 'invoiceFile': {
          const id=encodeURIComponent(String(data.fields.id))
          const {data:pdf}=await api.get('/client/topups/'+id+'/invoice/document',{responseType:'blob'})
          const url=URL.createObjectURL(pdf)
          if(data.fields.download){const link=document.createElement('a');link.href=url;link.download='OneBridge-invoice.pdf';link.click()}
          else channel?.postMessage({invoicePdf:url})
          setTimeout(()=>URL.revokeObjectURL(url),120000)
          break
        }
        case 'manage': {
          if(!admin || route.name!=='AdminDashboard')return
          const args=data.fields, id=String(args.session||'')
          const endpoint='/admin/'
          const path=endpoint+'support/sessions/'+encodeURIComponent(id)
          const models=endpoint+'models'
          const model=models+'/'+encodeURIComponent(String(args.id || ''))
          let value
          try{
            switch(args.action){
              case 'inbox': value=await portalGet(endpoint+'support/sessions?offset='+Math.max(0,Number(args.offset)||0));break
              case 'messages': value=await portalGet(path+'/messages?after='+Math.max(0,Number(args.after)||0));break
              case 'read': value=await portalPost(path+'/read',{through_id:args.through});break
              case 'reply': value=await portalPost(path+'/messages',{operation_id:args.operation,content:args.content});break
              case 'reopen': value=await portalPost(path+'/reopen',{});break
              case 'close': value=await portalPost(path+'/close',{});break
              case 'announcements': value=await get('/admin/announcements?'+new URLSearchParams({
                page_size:'30',page:String(Math.max(1,Number(args.page)||1)),status:args.status||''
              }));break
              case 'deleteNotice': value=(await api.delete('/admin/announcements/'+encodeURIComponent(args.id))).data;break
              case 'saveNotice': value=args.id?(await api.put('/admin/announcements/'+encodeURIComponent(args.id),args.body)).data:(await api.post('/admin/announcements',args.body)).data;break
              case 'codes': value=await portalPost(endpoint+'commerce/codes/search',args.filter);break
              case 'copyCodes': value=await portalPost(endpoint+'commerce/codes/copy',args.filter);break
              case 'issueCodes': value=(await api.post(endpoint+'commerce/codes',args.body,{baseURL:'/api',headers:{'Idempotency-Key':args.operation}})).data;break
              case 'voidCode': value=await portalPost(endpoint+'commerce/codes/'+encodeURIComponent(args.kind)+'/'+encodeURIComponent(args.id)+'/void',{});break
              case 'topupOffers': value=await portalGet(endpoint+'commerce/topup-offers');break
              case 'saveTopupBonus': value=(await api.put(endpoint+'commerce/topup-offers',{offers:args.offers},{baseURL:'/api'})).data;break
              case 'signupGift': value=await portalGet(endpoint+'commerce/signup-gift');break
              case 'saveSignupGift': value=(await api.put(endpoint+'commerce/signup-gift',args.change,{baseURL:'/api'})).data;break
              case 'models': value=await portalGet(models);break
              case 'modelOptions': value=await portalGet(endpoint+'model-route-options');break
              case 'createModel': value=await portalPost(models,args.body);break
              case 'editModel': value=(await api.put(model,args.body,{baseURL:'/api'})).data;break
              case 'publishModels': value=await portalPost(models+'/publish',{expected_version:args.version});break
              case 'withdrawModel': value=await portalPost(model+'/unpublish?expected_version='+Number(args.version),{});break
              case 'deleteModel': value=(await api.delete(model,{baseURL:'/api',params:{expected_version:args.version}})).data;break
              default:return
            }
            if(admin && route.name==='AdminDashboard' && account===auth.user?.id)
              channel?.postMessage({rpc:args.call,ok:true,value})
          }catch(error){
            const {reason} = error as {reason?: string}
            channel?.postMessage({rpc:args.call,ok:false,reason})
          }
          break
        }
        case 'commerce': {
          const args=data.fields
          try {
            let value
            switch(args.action){
              case 'readNotice': await api.post('/client/notifications/'+encodeURIComponent(args.id)+'/read');value=await get('/client/notifications');break
              case 'readAll': await api.post('/client/notifications/read-all',{});value=await get('/client/notifications');break
              case 'clearNotices': await api.delete('/client/notifications');value=await get('/client/notifications');break
              case 'redeem': value=(await api.post('/client/codes/redeem',{code:args.code})).data;await load();break
              case 'quote': value=(await api.post('/client/topups/quote',{product_id:args.product,coupon_code:args.code})).data;break
              case 'history': value=await get('/client/codes/history?before='+encodeURIComponent(args.before));break
              case 'refund': value=(await api.post('/client/topups/'+encodeURIComponent(args.order)+'/refund-requests',{amount_cny_fen:String(args.fen)},{headers:{'Idempotency-Key':args.operation}})).data;break
              default:return
            }
            channel?.postMessage({commerceReply:args.call,ok:true,value})
          }catch{channel?.postMessage({commerceReply:args.call,ok:false})}
          break
        }
        case 'channels': if(admin)await router.push('/admin/accounts');break
        case 'review': if(admin)await router.push('/admin/onebridge');break
        case 'download': location.assign('https://onebridge.site/downloads');break
        case 'site': location.assign('https://onebridge.site/');break
        case 'billing': await router.push({path:'/dashboard',query:{tab:'ledger'}});break
        case 'rotateAPIKey':
        case 'createAPIKey':
          if(issuingFor.value!==null)return
          rotation.value=undefined
          if(data.name==='rotateAPIKey'){
            if (typeof data.fields?.id!=='string'||typeof data.fields?.label!=='string')return
            rotation.value={id:data.fields.id,label:data.fields.label}
          }
          if (route.name === 'Dashboard' && account > 0 && account === auth.user?.id) issuingFor.value = account
          break
        case 'deviceHelp':notice(words('请在 OneBridge 桌面客户端中绑定或轮换设备。','Bind or rotate your device in OneBridge Desktop.'));break
        case 'export': {
          const {data:csv}=await api.get('/client/billing/usage.csv',{responseType:'blob'})
          const url=URL.createObjectURL(csv), a=document.createElement('a')
          a.href=url;a.download='OneBridge-usage.csv';a.click();setTimeout(()=>URL.revokeObjectURL(url),1000)
          break
        }
        case 'trial':await api.post('/client/auth/trial',{campaign_id:'welcome'},{headers:{'Idempotency-Key':crypto.randomUUID()}});await load();break
        case 'revoke':if(typeof data.fields?.id==='string'){await api.delete('/client/devices/'+encodeURIComponent(data.fields.id));await load()}break
        case 'checkout':await checkout(data.fields.product,data.fields.method,data.fields.coupon,data.fields.expectedFen);break
      }
    }catch{notice(words('操作未完成，请刷新后重试。','The operation did not finish. Refresh and try again.'))}
  }
  port1.start();frame.value?.contentWindow?.postMessage('onebridge-console',location.origin,[port2])
}
// Another signed-in device may have changed the profile. Refresh just
// identity fields on return, without interrupting checkout or a form.
async function refreshIdentity() {
  if (!account || account !== auth.user?.id || document.hidden) return
  const version = revision
  try {
    const { nickname, avatar } = await get('/client/account/profile')
    if (version === revision && account === auth.user?.id) {
      channel?.postMessage({ identity: { username: nickname, avatar } })
    }
  } catch {
    // Keep the last successful view when returning offline.
  }
}
onMounted(() => window.addEventListener('focus', refreshIdentity))
onBeforeUnmount(() => window.removeEventListener('focus', refreshIdentity))
watch(()=>route.name,()=>{clearTimeout(timer);void load().catch(()=>notice(words('加载失败','Unable to load')))})
watch([()=>route.fullPath,()=>auth.user?.id],()=>{issuingFor.value=null})
onBeforeUnmount(()=>{revision++;noticeEpoch++;clearTimeout(noticePoll);clearTimeout(timer);channel?.close()})
</script>
<template>
  <iframe ref="frame" class="block h-screen w-full border-0" title="OneBridge" src="/site-assets/console/index.html" @load="loaded" />
  <DeviceKeyDialog
    v-if="issuingFor !== null && issuingFor === auth.user?.id"
    :owner="issuingFor"
    :rotate="rotation"
    :english="english()"
    @close="issuingFor = null"
    @created="load().catch(() => notice(words('请刷新设备列表。','Please refresh the device list.')))"
  />
</template>
