<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import api from '@/api/client'
import type { LoginResponse } from '@/api/auth'
import { resolveAffiliateReferralCode } from '@/utils/oauthAffiliate'
import CaptchaChallenge from '@/components/CaptchaChallenge.vue'
import EmailOtpInput from './EmailOtpInput.vue'

// The human verification the site has switched on, as its public settings describe it.
export interface HumanVerification {
  turnstileEnabled: boolean
  turnstileSiteKey: string
  tencentEnabled: boolean
  tencentAppId: string
  tencentRegion?: string
  aliyunEnabled?: boolean
  aliyunSceneId?: string
  aliyunPrefix?: string
  aliyunRegion?: string
}

const props = defineProps<{ disabled: boolean; invitationRequired: boolean; human?: HumanVerification }>()
const emit = defineEmits<{ authenticated: [LoginResponse] }>()
const route = useRoute()
const { locale } = useI18n()
const words = (zh: string, en: string) => locale.value.startsWith('zh') ? zh : en
const email = ref('')
const invitation = ref('')
const challenge = ref('')
const busy = ref<'send' | 'verify' | null>(null)
const error = ref('')
const otp = ref<InstanceType<typeof EmailOtpInput>>()
const cooldown = ref(0)
let timer: ReturnType<typeof setInterval> | undefined

// A code is mailed only to a request that proves a person is asking. Turnstile
// hands its proof over when its widget is done; the other two ask in a dialog
// at the moment the code is requested. A proof is spent by one request.
const gate = ref<InstanceType<typeof CaptchaChallenge> | null>(null)
const proof = ref('')
const turnstile = computed(() => !!props.human?.turnstileEnabled && !!props.human.turnstileSiteKey)
const tencent = computed(() => !turnstile.value && !!props.human?.tencentEnabled && !!props.human.tencentAppId)
const aliyun = computed(() => !turnstile.value && !tencent.value && !!props.human?.aliyunEnabled && !!props.human.aliyunSceneId && !!props.human.aliyunPrefix)
const waitingForProof = computed(() => turnstile.value && !proof.value)

async function presentProof(): Promise<Record<string, string> | null> {
  if (turnstile.value) return proof.value ? { turnstile_token: proof.value } : null
  if (!tencent.value && !aliyun.value) return {}
  const result = await gate.value?.verifyAction()
  if (!result) return null
  return tencent.value
    ? { tencent_captcha_ticket: result.token, tencent_captcha_randstr: result.randstr }
    : { turnstile_token: result.token }
}
function discardProof() {
  proof.value = ''
  gate.value?.reset()
}
// The other sign-in buttons of the page ask through the same dialog.
defineExpose({ verifyAction: async () => (await gate.value?.verifyAction()) ?? null })

function countdown(seconds: number) {
  clearInterval(timer)
  const end = Date.now() + seconds * 1000
  const tick = () => {
    cooldown.value = Math.max(0, Math.ceil((end - Date.now()) / 1000))
    if (!cooldown.value) clearInterval(timer)
  }
  timer = setInterval(tick, 500)
  tick()
}
onBeforeUnmount(() => clearInterval(timer))

function back() {
  challenge.value = ''
  invitation.value = ''
  error.value = ''
}

async function submit(code?: string) {
  if (props.disabled || busy.value || (code ? !challenge.value : cooldown.value > 0)) return
  const address = email.value.trim()
  busy.value = code ? 'verify' : 'send'
  error.value = ''
  let reset = false
  let presented = false
  try {
    if (!code) {
      const verification = await presentProof()
      if (!verification) return
      presented = true
      const { data } = await api.post('/client/auth/email/send', { email: address, ...verification })
      challenge.value = data.challenge_id
      countdown(data.resend_after_seconds)
      reset = true
    } else {
      const { data } = await api.post<LoginResponse>('/client/auth/email/verify', {
        email: address,
        challenge_id: challenge.value,
        code,
        invitation_code: invitation.value.trim() || undefined,
        aff_code: resolveAffiliateReferralCode(route.query.ref, route.query.aff, route.query.aff_code) || undefined
      })
      emit('authenticated', data)
    }
  } catch (e) {
    const problem = e as { status?: number; retryAfterSeconds?: number; reason?: string }
    reset = !!code
    if (problem.status === 429) {
      countdown(problem.retryAfterSeconds || 60)
      error.value = words('请求过于频繁，请稍后重试。', 'Too many requests. Please try again later.')
    } else if (problem.status === 401) {
      error.value = words('验证码无效或已过期，请重试。', 'The code is invalid or has expired. Please try again.')
    } else if (problem.reason === 'verification_failed') {
      error.value = words('人机验证未通过，请重试。', 'The verification did not pass. Please try again.')
    } else if (problem.reason === 'browser_verification_required') {
      error.value = words('请刷新页面，完成人机验证后再获取验证码。', 'Reload the page and complete the verification to get a code.')
    } else if (problem.reason?.includes('INVITATION')) {
      error.value = words('请检查邀请码后重新获取验证码。', 'Check your invitation code and request a new code.')
    } else {
      error.value = code
        ? words('验证未完成，请重新输入或获取新验证码。', 'Verification failed. Re-enter the code or request a new one.')
        : words('暂时无法发送验证码，请稍后重试。', 'Could not send the code. Please try again later.')
    }
  } finally {
    busy.value = null
    if (reset) otp.value?.reset()
    if (presented) discardProof()
  }
}
</script>

<template>
  <form class="space-y-4" :aria-busy="!!busy" @submit.prevent="!challenge && submit()">
    <label class="block">
      <span class="input-label">{{ words('邮箱', 'Email') }}</span>
      <input v-model.trim="email" type="email" required autocomplete="email" class="input" :readonly="!!challenge" :disabled="!!busy">
    </label>
    <template v-if="challenge">
      <label v-if="invitationRequired" class="block">
        <span class="input-label">{{ words('邀请码（首次注册时填写）', 'Invitation code for new accounts') }}</span>
        <input v-model="invitation" class="input" maxlength="128" :disabled="!!busy">
      </label>
      <div>
        <span class="input-label">{{ words('六位邮箱验证码', 'Six-digit email code') }}</span>
        <EmailOtpInput
          ref="otp"
          :label="words('邮箱验证码', 'Email code')"
          :disabled="disabled || !!busy"
          :invalid="!!error"
          @edit="error = ''"
          @complete="submit"
        />
        <p v-if="!error" role="status" class="mt-3 flex items-center justify-center gap-2 text-xs text-[#0F766E]">
          <span v-if="busy" aria-hidden="true" class="h-3.5 w-3.5 animate-spin rounded-full border-2 border-current border-t-transparent"></span>
          {{ busy === 'verify' ? words('正在验证…', 'Verifying…') : busy === 'send' ? words('正在发送…', 'Sending…') : words('输入完整后自动验证', 'Verification starts automatically') }}
        </p>
      </div>
    </template>
    <CaptchaChallenge
      v-if="human"
      ref="gate"
      v-bind="human"
      @verify="(token: string) => { proof = token }"
      @expire="proof = ''"
      @error="proof = ''"
    />
    <p v-if="error" role="alert" class="text-sm text-red-600">{{ error }}</p>
    <div v-if="challenge" class="flex items-center justify-between text-sm">
      <button type="button" class="py-2 text-gray-600 hover:underline" :disabled="!!busy" @click="back">
        {{ words('返回', 'Back') }}
      </button>
      <button type="button" class="py-2 font-medium text-[#0F766E] disabled:text-gray-500" :disabled="disabled || !!busy || cooldown > 0 || waitingForProof" @click="submit()">
        {{ words('重新发送', 'Resend code') }}<span v-if="cooldown"> ({{ cooldown }}s)</span>
      </button>
    </div>
    <button v-else type="submit" class="btn btn-primary w-full" :disabled="disabled || !!busy || cooldown > 0 || waitingForProof">
      {{ busy ? words('正在发送…', 'Sending…') : words('发送验证码', 'Send code') }}<span v-if="cooldown"> ({{ cooldown }}s)</span>
    </button>
  </form>
</template>
