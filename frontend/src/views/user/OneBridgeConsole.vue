<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import QRCode from 'qrcode'
import api from '@/api/client'
import { getCurrentUser } from '@/api/auth'

const frame = ref<HTMLIFrameElement>()
const router = useRouter(), route = useRoute()
let channel: MessagePort | undefined, timer: ReturnType<typeof setTimeout> | undefined
let account = 0, admin = false, revision = 0, paying = false
type Product = { product_id: string; amount_cny_fen: string; methods: string[] }
let products: Product[] = []
const get = async (url:string) => (await api.get(url,{headers:{'OneBridge-Contract':'0.1.0-draft.4'}})).data
const notice = (message:string) => channel?.postMessage({notice:message})
const english = () => localStorage.getItem('onebridge.console.lang') === 'en'
const words = (zh:string,en:string) => english()?en:zh
async function load() {
  const version=++revision
  const {data:me}=await getCurrentUser()
  if(version!==revision)return
  account=me.id;admin=me.role==='admin'
  const role=route.name==='AdminDashboard'?'admin':'user'
  if(role==='admin' && !admin){await router.replace('/dashboard');return}
  const snapshot:Record<string,unknown>={role,isAdmin:admin}
  if(role==='admin'){
    const [ops,tickets]=await Promise.all([get('/admin/onebridge/operations'),get('/admin/onebridge/refund-requests')])
    if(version!==revision)return
    Object.assign(snapshot,{ops,tickets});products=[]
  }else{
    const [profile,summary,activity,devices,referral]=await Promise.all([get('/client/profile'),get('/client/billing/summary'),get('/client/billing/activity'),get('/client/devices'),get('/user/aff').catch(()=>undefined)])
    if(version!==revision)return
    Object.assign(snapshot,{profile,summary,activity,devices,referral:referral && {aff_count:referral.aff_count,aff_code:referral.aff_code}})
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
        case 'orders': await router.push('/onebridge');break
        case 'channels': if(admin)await router.push('/admin/accounts');break
        case 'review': if(admin)await router.push('/admin/onebridge');break
        case 'download': location.assign('https://github.com/Corwin-Code/onebridge-desktop/releases');break
        case 'site': location.assign('https://onebridge.site/');break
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
onBeforeUnmount(()=>{revision++;clearTimeout(timer);channel?.close()})
</script>
<template><iframe ref="frame" class="block h-screen w-full border-0" title="OneBridge" src="/site-assets/console/index.html" @load="loaded" /></template>
