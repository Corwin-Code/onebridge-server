<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import api from '@/api/client'
import type { LoginResponse } from '@/api/auth'
import { resolveAffiliateReferralCode } from '@/utils/oauthAffiliate'

const props = defineProps<{disabled:boolean; invitationRequired:boolean}>()
const emit = defineEmits<{authenticated:[LoginResponse]}>()
const route=useRoute(), {locale}=useI18n()
const words=(zh:string,en:string)=>locale.value.startsWith('zh')?zh:en
const email=ref(''), code=ref(''), invitation=ref(''), challenge=ref(''), busy=ref(false), error=ref('')
const cooldown=ref(0)
const canVerify=computed(()=>challenge.value && /^[0-9]{6}$/.test(code.value))
let timer:ReturnType<typeof setInterval>|undefined
function countdown(seconds:number) {
  clearInterval(timer)
  const end=Date.now()+seconds*1000
  const tick=()=>{cooldown.value=Math.max(0,Math.ceil((end-Date.now())/1000));if(!cooldown.value)clearInterval(timer)}
  tick();timer=setInterval(tick,500)
}
watch(email,()=>{challenge.value='';code.value='';error.value=''})
onBeforeUnmount(()=>clearInterval(timer))
async function submit(send:boolean) {
  if(props.disabled || busy.value || (send && cooldown.value)) return
  const address=email.value.trim()
  busy.value=true;error.value=''
  try {
    if(send) {
      const {data}=await api.post('/client/auth/email/send',{email:address})
      if(address!==email.value.trim())return
      challenge.value=data.challenge_id;code.value='';countdown(data.resend_after_seconds)
    } else {
      if(!canVerify.value)return
      const {data}=await api.post<LoginResponse>('/client/auth/email/verify',{
        email:address,challenge_id:challenge.value,code:code.value,
        invitation_code:invitation.value.trim() || undefined,
        aff_code:resolveAffiliateReferralCode(route.query.ref,route.query.aff,route.query.aff_code) || undefined
      })
      emit('authenticated',data)
    }
  } catch(e) {
    const problem=e as {status?:number;message?:string;retryAfterSeconds?:number}
    if(problem.status===429){countdown(problem.retryAfterSeconds || 60);error.value=words('请求过于频繁，请稍后重试。','Too many requests. Please try again later.')}
    else if(problem.status===401){code.value='';error.value=words('验证码无效或已过期。','The code is invalid or has expired.')}
    else error.value=problem.message || words('暂时无法完成，请重试。','Please try again.')
  } finally {busy.value=false}
}
</script>
<template>
  <form class="space-y-4" @submit.prevent="submit(!challenge)">
    <label class="block"><span class="input-label">{{ words('邮箱','Email') }}</span><input v-model.trim="email" type="email" required autocomplete="email" class="input w-full" :disabled="busy"></label>
    <template v-if="challenge">
      <label class="block"><span class="input-label">{{ words('六位邮箱验证码','Six-digit email code') }}</span><input v-model="code" class="input w-full" inputmode="numeric" autocomplete="one-time-code" maxlength="6" pattern="[0-9]{6}" required></label>
      <label v-if="invitationRequired" class="block"><span class="input-label">{{ words('邀请码（首次注册时填写）','Invitation code for new accounts') }}</span><input v-model="invitation" class="input w-full" maxlength="128"></label>
    </template>
    <p v-if="error" role="alert" class="text-sm text-red-600">{{error}}</p>
    <button type="submit" class="btn btn-primary w-full" :disabled="disabled || busy || (challenge ? !canVerify : cooldown>0)">
      {{ challenge ? words('验证并继续','Verify and continue') : words('发送验证码','Send code') }}
    </button>
    <button v-if="challenge" type="button" class="btn btn-secondary w-full" :disabled="disabled || busy || cooldown>0" @click="submit(true)">{{words('重新发送','Resend code')}} {{cooldown || ''}}</button>
  </form>
</template>
