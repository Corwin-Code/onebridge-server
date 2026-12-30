<script setup lang="ts">
import { onMounted, ref } from 'vue'
import api from '@/api/client'
import LoginView from './LoginView.vue'

const method=ref<'code'|'external'|'failed'>()
const invitation=ref(false)
const providers=ref<string[]>([])
async function loadMethods(){
  try {
    // The current contract also says whether a code is mailed to a request that proves a person is asking.
    const {data}=await api.get('/client/auth/methods',{headers:{'OneBridge-Contract':'0.1.0-draft.6'}})
    invitation.value=data.invitation_required_for_registration===true
    providers.value=(data.oauth_providers || []).filter((item:string)=>['google','github'].includes(item))
    method.value=data.email_code||data.verified_email_code?'code':'external'
  } catch {method.value='failed'}
}
onMounted(loadMethods)
</script>
<template>
  <LoginView v-if="method==='code'" :email-entry="{invitation}" />
  <div v-else-if="method==='external'" class="mx-auto max-w-md space-y-4 p-8">
    <h1 class="text-xl font-semibold">OneBridge</h1>
    <p>邮箱验证码暂不可用。 / Email verification is temporarily unavailable.</p>
    <a v-for="provider in providers" :key="provider" class="btn btn-secondary" :href="'/api/v1/auth/oauth/'+provider+'/start'">{{provider==='google'?'Google':'GitHub'}}</a>
    <p v-if="!providers.length">请稍后重试。 / Please try again later.</p>
  </div>
  <div v-else-if="method==='failed'" class="p-8 text-center" role="alert"><button type="button" class="btn btn-secondary" @click="loadMethods">重新加载登录方式 / Retry</button></div>
</template>
