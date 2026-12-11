<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import api from '@/api/client'
import { useAuthStore } from '@/stores/auth'

const props = defineProps<{ owner: number; english: boolean }>()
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
const pendingSlot = 'onebridge:api-key:pending:' + props.owner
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
    const { data } = await api.post<{ device_api_key: string }>('/client/api-keys',
      { label:intent.label },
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
  <dialog ref="dialog" aria-labelledby="device-key-title" class="m-auto w-11/12 max-w-md rounded-3xl border border-[#E8E6DF] bg-[#FAF9F5] p-6 text-[#141413] shadow-xl backdrop:bg-black/30" @cancel.prevent="close">
    <h2 id="device-key-title" class="text-lg font-bold">{{ words('新建 API 密钥', 'New API key') }}</h2>
    <p v-if="phase === 'copied'" role="status" class="mt-3 text-sm">{{ words('已复制。可将密钥填入工具的 API Key 设置。', 'Copied. Paste the key into the API Key setting of your tool.') }}</p>
    <p v-else-if="phase !== 'conflict'" class="mt-3 text-sm">{{ words('适用于 Claude Code、Codex 与 WorkBuddy。仅在签发时显示，请复制后妥善保管。', 'Use this key with Claude Code, Codex or WorkBuddy. It is shown only when issued. Copy it and keep it safe.') }}</p>
    <label v-if="phase === 'confirm' || phase === 'issuing'" class="mt-4 block text-sm">{{ words('设备或用途名称','Device or purpose') }}
      <input v-model="purpose" required maxlength="80" :readonly="phase==='issuing' || !!pending" class="mt-1 block w-full rounded-xl border border-[#E8E6DF] bg-white p-3">
    </label>
    <input v-if="phase === 'issued'" ref="field" :aria-label="words('独立密钥', 'Dedicated key')" :value="secret" readonly autocomplete="off" spellcheck="false" class="mt-4 w-full rounded-xl border border-[#E8E6DF] bg-white p-3 font-mono text-sm" @copy="manualCopy">
    <p v-if="message" role="status" class="mt-3 text-sm">{{ message }}</p>
    <div class="mt-6 flex justify-end gap-3">
      <button type="button" class="rounded-xl border border-[#E8E6DF] bg-white px-4 py-2 text-sm font-semibold" @click="close">{{ words('关闭', 'Close') }}</button>
      <button v-if="phase === 'confirm' || phase === 'issuing'" type="button" :disabled="phase === 'issuing' || !purpose.trim()" class="rounded-xl bg-[#0F766E] px-4 py-2 text-sm font-semibold text-white disabled:opacity-60" @click="issue">{{ words('创建密钥', 'Create key') }}</button>
      <button v-if="phase === 'issued'" type="button" :disabled="copying" class="rounded-xl bg-[#0F766E] px-4 py-2 text-sm font-semibold text-white" @click="copy">{{ words('复制密钥', 'Copy key') }}</button>
    </div>
  </dialog>
</template>
