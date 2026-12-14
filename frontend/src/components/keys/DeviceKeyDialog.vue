<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import api from '@/api/client'
import { useAuthStore } from '@/stores/auth'

const props = defineProps<{ owner: number; english: boolean; rotate?: { id: string; label: string } }>()
const emit = defineEmits<{ close: []; created: [] }>()
const auth = useAuthStore()
const dialog = ref<HTMLDialogElement>()
const field = ref<HTMLInputElement>()
const phase = ref<'confirm' | 'issuing' | 'issued' | 'copied' | 'conflict'>('confirm')
const secret = ref('')
const message = ref('')
const copying = ref(false)
const words = (zh: string, en: string) => props.english ? en : zh
const purpose=ref('')
const pendingSlot = 'onebridge:api-key:pending:' + props.owner + (props.rotate ? ':' + props.rotate.id : '')
type Intent = { label: string; operation: string }
let pending: Intent | undefined
let active = true

function current() {
  return active && auth.user?.id === props.owner
}

function getIntent(): Intent {
  if (pending) return pending
  try {
    const saved = JSON.parse(sessionStorage.getItem(pendingSlot) || 'null')
    const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i
    if (typeof saved?.label === 'string' && saved.label === purpose.value.trim() && typeof saved?.operation === 'string' &&
        uuid.test(saved.operation)) {
      pending = { label: saved.label, operation: saved.operation }
      return pending
    }
  } catch { /* An open dialog can still retry the same operation in memory. */ }
  pending = { label: purpose.value.trim(), operation: crypto.randomUUID() }
  try { sessionStorage.setItem(pendingSlot, JSON.stringify(pending)) } catch { /* memory fallback */ }
  return pending
}

function forgetIntent() {
  pending = undefined
  try { sessionStorage.removeItem(pendingSlot) } catch { /* memory fallback */ }
}

function erase() {
  secret.value = ''
  if (field.value) field.value.value = ''
}

function close() {
  active = false
  erase()
  dialog.value?.close()
  emit('close')
}

async function issue() {
  if (!current() || phase.value !== 'confirm' || !purpose.value.trim()) return
  phase.value = 'issuing'
  message.value = ''
  try {
    const intent = getIntent()
    const { data } = await api.post<{ device_api_key: string }>(
      props.rotate ? '/client/api-keys/'+encodeURIComponent(props.rotate.id)+'/rotate' : '/client/api-keys',
      props.rotate ? {} : { label:intent.label },
      { headers: { 'Idempotency-Key': intent.operation } })
    if (!current()) return
    if (typeof data.device_api_key !== 'string' || !data.device_api_key) throw new Error('Missing key')
    forgetIntent()
    secret.value = data.device_api_key
    phase.value = 'issued'
    emit('created')
  } catch (error) {
    if (!current()) return
    if ((error as { status?: number })?.status === 409) {
      forgetIntent()
      phase.value = 'conflict'
      message.value = words('这次签发已无法取回。请关闭窗口，检查设备列表后再决定是否新建。', 'This key can no longer be retrieved. Close this window and check your device list before creating another.')
      emit('created')
    } else {
      phase.value = 'confirm'
      message.value = words('签发未完成。请重试同一次请求。', 'Issuance was not confirmed. Retry the same request.')
    }
  }
}

function copied() {
  erase()
  message.value = ''
  phase.value = 'copied'
}

async function copy() {
  if (!current() || !secret.value || copying.value) return
  copying.value = true
  try {
    await navigator.clipboard.writeText(secret.value)
    if (current()) copied()
  } catch {
    if (!current()) return
    field.value?.focus()
    field.value?.select()
    message.value = words('密钥已选中。请按 ⌘C 或 Ctrl+C 复制。', 'The key is selected. Press ⌘C or Ctrl+C to copy it.')
  } finally {
    copying.value = false
  }
}

function manualCopy(event: ClipboardEvent) {
  if (!current() || !event.clipboardData || !secret.value) return
  event.preventDefault()
  event.clipboardData.setData('text/plain', secret.value)
  copied()
}

onMounted(() => {
  try {purpose.value=JSON.parse(sessionStorage.getItem(pendingSlot)||'null')?.label||''} catch { /* no unfinished issuance */ }
  if (props.rotate) purpose.value=props.rotate.label
  dialog.value?.showModal()
  window.addEventListener('pagehide', close)
})
onBeforeUnmount(() => {
  active = false
  erase()
  window.removeEventListener('pagehide', close)
})
</script>

<template>
  <dialog ref="dialog" aria-labelledby="device-key-title" class="m-auto w-[calc(100%-2rem)] max-w-md rounded-2xl border-none bg-white p-0 text-[#141413] shadow-2xl backdrop:bg-black/35 backdrop:backdrop-blur-[2px]" @cancel.prevent="close">
    <div class="bg-white rounded-2xl border border-[#E8E6DF] shadow-2xl w-full max-w-md overflow-hidden">
      <div class="px-6 py-4 border-b border-[#F0EFE9] flex items-center justify-between">
        <h3 id="device-key-title" class="text-base font-semibold text-[#141413]">{{ rotate ? words('轮换 API 密钥', 'Rotate API key') : words('新建 API 密钥', 'New API key') }}</h3>
        <button type="button" @click="close" class="w-8 h-8 rounded-lg hover:bg-[#F4F3EE] text-[#6E6D68] hover:text-[#141413] flex items-center justify-center transition-colors" :aria-label="words('关闭', 'Close')">
          <svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>
        </button>
      </div>
      <form @submit.prevent="issue" class="p-6 space-y-4">
        <div v-if="phase !== 'copied'" class="p-3.5 rounded-xl bg-[#FEF8F5] border border-[#F5DFD6] text-xs text-[#9A492C] leading-relaxed">
          <template v-if="rotate">{{ words('轮换后旧密钥立即失效，请及时更新工具配置。新密钥仅完整展示一次。', 'Rotating deactivates the old key immediately. Update your tools and save the new key now.') }}</template>
          <template v-else-if="english">Works with <strong>Claude Code, Codex and WorkBuddy</strong>. The full key is shown only once. Copy and save it immediately.</template>
          <template v-else>通用密钥兼容 <strong>Claude Code、Codex 与 WorkBuddy</strong>。密钥创建后仅完整展示一次，请立即复制保存。</template>
        </div>
        <div v-if="phase === 'confirm' || phase === 'issuing'">
          <label for="new-key-name-input" class="block text-xs font-medium text-[#4A4945] mb-1.5">{{ words('设备或用途名称','Device or purpose') }}</label>
          <input id="new-key-name-input" type="text" :placeholder="words('例如：MacBook Pro · 个人主力开发','For example, MacBook Pro · Development')" v-model="purpose" maxlength="80" :readonly="!!rotate || phase==='issuing' || !!pending" class="ob-input" required />
        </div>
    <p v-if="phase === 'copied'" role="status" class="mt-3 text-sm">{{ words('已复制。可将密钥填入工具的 API Key 设置。', 'Copied. Paste the key into the API Key setting of your tool.') }}</p>
    <input v-if="phase === 'issued'" ref="field" :aria-label="words('独立密钥', 'Dedicated key')" :value="secret" readonly autocomplete="off" spellcheck="false" class="mt-4 w-full rounded-xl border border-[#E8E6DF] bg-white p-3 font-mono text-sm" @copy="manualCopy">
    <p v-if="message" role="status" class="mt-3 text-sm">{{ message }}</p>
        <div class="pt-2 flex items-center justify-end gap-2.5">
          <button type="button" @click="close" class="px-4 py-2 rounded-xl border border-[#E5E3DC] bg-white hover:bg-[#FAF9F5] text-xs font-medium text-[#5A5954] transition-colors">{{ phase==='confirm' ? words('取消','Cancel') : words('关闭','Close') }}</button>
          <button v-if="phase==='confirm'||phase==='issuing'" type="submit" @click.prevent="issue" :disabled="phase==='issuing'||!purpose.trim()" class="px-4 py-2 rounded-xl bg-[#0F766E] hover:bg-[#0D9488] text-white text-xs font-medium transition-colors">{{ rotate ? words('确认轮换','Rotate') : words('创建密钥','Create key') }}</button>
      <button v-if="phase === 'issued'" type="button" :disabled="copying" class="rounded-xl bg-[#0F766E] px-4 py-2 text-sm font-semibold text-white" @click="copy">{{ words('复制密钥', 'Copy key') }}</button>
        </div>
      </form>
    </div>
  </dialog>
</template>

<style scoped>
dialog { font-family: Inter, -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif }
    .ob-input {
      width: 100%;
      border-radius: 0.75rem;
      border: 1px solid #DFDDD4;
      background-color: #FFFFFF;
      padding: 0.625rem 0.875rem;
      font-size: 0.875rem;
      color: #141413;
      transition: border-color 0.15s ease, box-shadow 0.15s ease;
    }
    .ob-input::placeholder {
      color: #9C9A92;
    }
    .ob-input:focus {
      outline: none;
      border-color: #0F766E;
      box-shadow: 0 0 0 3px rgba(15, 118, 110, 0.14);
    }
</style>
