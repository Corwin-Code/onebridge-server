<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import api from '@/api/client'
import { AuthLayout } from '@/components/layout'
import { useAuthStore } from '@/stores/auth'

// OneBridge Desktop signs in through the browser: it opens a ticket here, the
// person signs in to the site if they have not, and this page asks the
// signed-in account whether the desktop may sign in as it. The answer goes
// back to the desktop on its own address.
const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const { locale } = useI18n()
const words = (zh: string, en: string) => locale.value.startsWith('zh') ? zh : en

const desktopAddress = 'onebridge://auth/callback?'
const request = computed(() => {
  const value = route.query.request
  return typeof value === 'string' && /^[A-Za-z0-9_-]{43}$/.test(value) ? value : ''
})
type Stage = 'asking' | 'sending' | 'allowed' | 'refused' | 'gone' | 'elsewhere' | 'failed'
const stage = ref<Stage>(request.value ? 'asking' : 'gone')
const callback = ref('')

async function answer(allow: boolean) {
  if (stage.value !== 'asking' && stage.value !== 'failed') return
  stage.value = 'sending'
  try {
    const { data } = await api.post<{ callback_url: string }>('/client/auth/browser/approve', { request: request.value, allow })
    // Nothing but the desktop's own address is followed from here.
    if (typeof data?.callback_url !== 'string' || !data.callback_url.startsWith(desktopAddress)) throw new Error('unexpected address')
    callback.value = data.callback_url
    stage.value = allow ? 'allowed' : 'refused'
    window.location.assign(data.callback_url)
  } catch (e) {
    const problem = e as { status?: number; reason?: string }
    stage.value = problem.status === 410 || problem.status === 400
      ? 'gone'
      : problem.reason === 'approval_browser_mismatch' ? 'elsewhere' : 'failed'
  }
}

async function useAnotherAccount() {
  if (stage.value === 'sending') return
  const back = route.fullPath
  await authStore.logout()
  await router.replace({ path: '/login', query: { redirect: back } })
}
</script>

<template>
  <AuthLayout>
    <div class="space-y-6" :aria-busy="stage === 'sending'">
      <div class="text-center">
        <h2 class="text-2xl font-bold text-gray-900 dark:text-white">
          {{ words('允许 OneBridge 桌面端登录？', 'Allow OneBridge Desktop to sign in?') }}
        </h2>
      </div>

      <template v-if="stage === 'asking' || stage === 'sending' || stage === 'failed'">
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-4 text-sm dark:border-dark-700 dark:bg-dark-900">
          <p class="text-gray-500 dark:text-dark-400">{{ words('桌面端将以这个账号登录', 'The desktop app will sign in as') }}</p>
          <p data-testid="account" class="mt-1 break-all text-base font-semibold text-gray-900 dark:text-white">{{ authStore.user?.email }}</p>
        </div>
        <p class="text-sm text-amber-800 dark:text-amber-300">
          {{ words(
            '只有在你刚刚从这台电脑的 OneBridge 桌面端点了“在浏览器中登录”时才允许。如果这个页面是别人发给你的链接，请点拒绝。',
            'Allow this only if you just chose “Sign in with browser” in OneBridge Desktop on this computer. If someone sent you this link, refuse.'
          ) }}
        </p>
        <p v-if="stage === 'failed'" role="alert" class="text-sm text-red-600">
          {{ words('暂时无法完成，请重试。', 'That did not go through. Please try again.') }}
        </p>
        <div class="flex gap-3">
          <button data-testid="refuse" type="button" class="btn btn-secondary flex-1" :disabled="stage === 'sending'" @click="answer(false)">
            {{ words('拒绝', 'Refuse') }}
          </button>
          <button data-testid="allow" type="button" class="btn btn-primary flex-1" :disabled="stage === 'sending'" @click="answer(true)">
            {{ stage === 'sending' ? words('正在处理…', 'Working…') : words('允许', 'Allow') }}
          </button>
        </div>
        <p class="text-center text-sm">
          <button data-testid="switch" type="button" class="text-gray-600 hover:underline dark:text-dark-300" :disabled="stage === 'sending'" @click="useAnotherAccount">
            {{ words('换一个账号登录', 'Use another account') }}
          </button>
        </p>
      </template>

      <div v-else-if="stage === 'allowed'" role="status" class="space-y-3 text-center text-sm text-gray-700 dark:text-dark-200">
        <p>{{ words('已允许，正在回到 OneBridge 桌面端。', 'Allowed. Returning to OneBridge Desktop.') }}</p>
        <p>
          {{ words('没有自动打开？', 'Did it not open?') }}
          <a data-testid="open" class="font-medium text-primary-600 hover:underline dark:text-primary-400" :href="callback">{{ words('打开 OneBridge 桌面端', 'Open OneBridge Desktop') }}</a>
        </p>
        <p class="text-gray-500 dark:text-dark-400">{{ words('登录完成后可以关闭这个页面。', 'You can close this page once you are signed in.') }}</p>
      </div>

      <p v-else-if="stage === 'refused'" role="status" class="text-center text-sm text-gray-700 dark:text-dark-200">
        {{ words('已拒绝，桌面端不会登录。可以关闭这个页面了。', 'Refused. The desktop app was not signed in. You can close this page.') }}
      </p>

      <p v-else-if="stage === 'elsewhere'" role="alert" class="text-center text-sm text-gray-700 dark:text-dark-200">
        {{ words(
          '这次登录不是从这个浏览器发起的，不能在这里确认。请回到 OneBridge 桌面端，重新点“在浏览器中登录”。',
          'This sign-in was not started from this browser, so it cannot be confirmed here. Go back to OneBridge Desktop and choose “Sign in with browser” again.'
        ) }}
      </p>

      <p v-else role="alert" class="text-center text-sm text-gray-700 dark:text-dark-200">
        {{ words(
          '这次登录请求已失效。请回到 OneBridge 桌面端，重新点“在浏览器中登录”。',
          'This sign-in request is no longer valid. Go back to OneBridge Desktop and choose “Sign in with browser” again.'
        ) }}
      </p>
    </div>
  </AuthLayout>
</template>
