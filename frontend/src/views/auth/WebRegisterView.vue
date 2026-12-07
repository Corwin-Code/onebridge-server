<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useAuthStore } from '@/stores/auth'
import api from '@/api/client'
import RegisterView from './RegisterView.vue'
import LoginView from './LoginView.vue'

const auth=useAuthStore()
const method=ref<'code'|'legacy'|'external'|'failed'>()
const invitation=ref(false)
const providers=ref<string[]>([])
async function loadMethods(){
  if(auth.hasPendingAuthSession){method.value='legacy';return}
  try {
    const {data}=await api.get('/client/auth/methods')
    invitation.value=data.invitation_required_for_registration===true
    providers.value=(data.oauth_providers || []).filter((item:string)=>['google','github'].includes(item))
    method.value=data.email_code?'code':'external'
  } catch {method.value='failed'}
}
onMounted(loadMethods)
</script>
<template>
  <LoginView v-if="method==='code'" :email-entry="{invitation}" />
  <RegisterView v-else-if="method==='legacy'" />
  <div v-else-if="method==='external'" class="mx-auto max-w-md space-y-4 p-8">
    <h1 class="text-xl font-semibold">OneBridge</h1>
    <p>邮箱注册暂不可用。 / Email registration is temporarily unavailable.</p>
    <a v-for="provider in providers" :key="provider" class="btn btn-secondary" :href="'/api/v1/auth/oauth/'+provider+'/start'">{{provider==='google'?'Google':'GitHub'}}</a>
    <RouterLink class="btn btn-secondary" to="/login">已有账户登录 / Sign in</RouterLink>
  </div>
  <div v-else-if="method==='failed'" class="p-8 text-center" role="alert"><button type="button" class="btn btn-secondary" @click="loadMethods">重新加载登录方式 / Retry</button></div>
</template>
