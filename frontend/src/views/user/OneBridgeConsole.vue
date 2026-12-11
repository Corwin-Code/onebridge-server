<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import QRCode from 'qrcode'
import { endWebSession } from '@/api/webSession'
import api from '@/api/client'
import { getCurrentUser } from '@/api/auth'
import { useAuthStore } from '@/stores/auth'
import DeviceKeyDialog from '@/components/keys/DeviceKeyDialog.vue'

const auth = useAuthStore()
const frame = ref<HTMLIFrameElement>()
const issuingFor = ref<number | null>(null)
const router = useRouter(), route = useRoute()
let channel: MessagePort | undefined, timer: ReturnType<typeof setTimeout> | undefined
let finishingBinding = false
let account = 0, admin = false, revision = 0, paying = false
type Product = { product_id: string; amount_cny_fen: string; methods: string[] }
let products: Product[] = []
const get = async (url:string) => (await api.get(url,{headers:{'OneBridge-Contract':'0.1.0-draft.4'}})).data
const portalGet = async (url:string) => (await api.get(url,{baseURL:'/api'})).data
const portalPost = async (url:string,body:unknown) => (await api.post(url,body,{baseURL:'/api'})).data
const notice = (message:string) => channel?.postMessage({notice:message})
const english = () => localStorage.getItem('onebridge.console.lang') === 'en'
const words = (zh:string,en:string) => english()?en:zh
async function load() {
  const version=++revision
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
    const [ops,tickets,view]=await Promise.all([get('/admin/onebridge/operations'),get('/admin/onebridge/refund-requests'),portalGet('/admin/portal')])
    if(version!==revision)return
    Object.assign(snapshot,{ops,tickets,managementView:view.template});products=[]
  }else{
    const [profile,summary,activity,devices,referral,orders,denominations]=await Promise.all([get('/client/profile'),get('/client/billing/summary'),get('/client/billing/activity'),get('/client/api-keys'),get('/user/aff').catch(()=>undefined),get('/client/billing/orders'),get('/client/billing/denominations')])
    const [commission,catalog]=await Promise.all([get('/client/referrals/balance'),portalGet('/public/pricing')])
    if(version!==revision)return
    Object.assign(snapshot,{profile,summary,activity,devices,orders,denominations,commission,catalog,referral:referral && {aff_count:referral.aff_count,aff_code:referral.aff_code}})
    products=profile.topup_products || []
  }
  if(version===revision)channel?.postMessage({snapshot})
}
const orderKey=()=>'onebridge:checkout:'+account
type Intent={ operation:string; product:string; method:string; id?:string }
function pending():Intent|undefined {
  try{return JSON.parse(localStorage.getItem(orderKey())||'null')||undefined}catch{return undefined}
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
async function checkout(product:string,method:string){
  if(paying || !account || !products.some(p=>p.product_id===product && p.methods.includes(method)))return
  paying=true
  try{
    const intent=pending() || {operation:crypto.randomUUID(),product,method}
    // A retry after a lost reply reuses the original operation and product.
    localStorage.setItem(orderKey(),JSON.stringify(intent))
    const {data}=await api.post('/client/topups',{product_id:intent.product,method:intent.method},{headers:{'Idempotency-Key':intent.operation}})
    intent.id=data.order.order_id;localStorage.setItem(orderKey(),JSON.stringify(intent))
    if(data.qr_payload){channel?.postMessage({qr:await QRCode.toDataURL(data.qr_payload),status:words('等待付款','Awaiting payment')})}
    await poll(intent.id!)
  }finally{paying=false}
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
          await api.put('/client/account/profile',data.fields)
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
          let value
          try{
            switch(args.action){
              case 'inbox': value=await portalGet(endpoint+'support/sessions?offset='+Math.max(0,Number(args.offset)||0));break
              case 'messages': value=await portalGet(path+'/messages?after='+Math.max(0,Number(args.after)||0));break
              case 'read': value=await portalPost(path+'/read',{through_id:args.through});break
              case 'reply': value=await portalPost(path+'/messages',{operation_id:args.operation,content:args.content});break
              case 'close': value=await portalPost(path+'/close',{});break
              case 'prices': value=await portalGet(endpoint+'pricing');break
              case 'publish': value=await portalPost(endpoint+'pricing/publish',args.publication);break
              case 'references': value=await portalGet(endpoint+'pricing/references');break
              case 'publishReferences': value=await portalPost(endpoint+'pricing/references/publish',args.publication);break
              default:return
            }
            channel?.postMessage({rpc:args.call,ok:true,value})
          }catch{channel?.postMessage({rpc:args.call,ok:false})}
          break
        }
        case 'orders': await router.push('/onebridge');break
        case 'channels': if(admin)await router.push('/admin/accounts');break
        case 'review': if(admin)await router.push('/admin/onebridge');break
        case 'download': location.assign('https://onebridge.site/downloads');break
        case 'site': location.assign('https://onebridge.site/');break
        case 'createAPIKey':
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
        case 'checkout':await checkout(data.fields.product,data.fields.method);break
      }
    }catch{notice(words('操作未完成，请刷新后重试。','The operation did not finish. Refresh and try again.'))}
  }
  port1.start();frame.value?.contentWindow?.postMessage('onebridge-console',location.origin,[port2])
}
watch(()=>route.name,()=>{clearTimeout(timer);void load().catch(()=>notice(words('加载失败','Unable to load')))})
watch([()=>route.fullPath,()=>auth.user?.id],()=>{issuingFor.value=null})
onBeforeUnmount(()=>{revision++;clearTimeout(timer);channel?.close()})
</script>
<template>
  <iframe ref="frame" class="block h-screen w-full border-0" title="OneBridge" src="/site-assets/console/index.html" @load="loaded" />
  <DeviceKeyDialog
    v-if="issuingFor !== null && issuingFor === auth.user?.id"
    :owner="issuingFor"
    :english="english()"
    @close="issuingFor = null"
    @created="load().catch(() => notice(words('请刷新设备列表。','Please refresh the device list.')))"
  />
</template>
