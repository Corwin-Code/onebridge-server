<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import api from '@/api/client'
import { displayYuan, yuan } from '@/utils/onebridgeMoney'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { isStepUpCancelled, useStepUp } from '@/composables/useStepUp'

// What the model catalog says an account pays, in yuan per million tokens.
interface Band {
  max_context_tokens_inclusive: number | null
  input_price_cny: string
  cache_read_price_cny: string
  output_price_cny: string
}
interface ModelPrice extends Band {
  model_id: string
  display_name: string
  tools: string[]
  price_bands?: Band[]
}
interface Usage {
  request_id: string
  model: string
  state: string
  charged_units?: string
  tariff_version?: string
  input_tokens?: number
  output_tokens?: number
  cache_read_tokens?: number
  cache_creation_tokens?: number
  ttft_ms?: number
}
interface Wallet {
  available_units: string
  held_units: string
  today_spent_units?: string
  cache_savings_units?: string
  recent_usage: Usage[]
}
interface Binding {
  binding_id: string
  tool: string
  label?: string
  status: string
}
const auth = useAuthStore()
const stepUp = useStepUp()
const route = useRoute()
const admin = computed(() => route.name === 'OneBridgeAdminWallet')
const prices = ref<ModelPrice[]>([])
function toolLabel(tool: string): string {
  if (tool === 'codex_cli') return 'Codex（CLI / 桌面端通用）'
  if (tool === 'claude_code') return 'Claude Code'
  if (tool === 'workbuddy') return 'WorkBuddy'
  return tool
}
// A model with one price for every context length lists no bands of its own.
function bands(m: ModelPrice): Band[] {
  return m.price_bands?.length ? m.price_bands : [{ ...m, max_context_tokens_inclusive: null }]
}
const wallet = ref<Wallet>()
const devices = ref<Binding[]>([])
const error = ref('')
const busy = ref(false)
const order = ref('')
const result = ref('')
const user = ref('')
const refundAmount = ref('')
const submittingRefund = ref(false)
let refundOperation: { intent: string; key: string } | undefined
let loadVersion = 0
const tickets = ref<
  { refund_request_id: string; order_id: string; amount_cny_fen: string; state: string }[]
>([])
async function requestRefund() {
  if (submittingRefund.value) return
  const raw = refundAmount.value.trim()
  if (!/^\d+(\.\d{1,2})?$/.test(raw) || !order.value.trim()) {
    error.value = '请输入订单号和准确到分的金额。'
    return
  }
  const [whole, fraction = ''] = raw.split('.')
  const fen = BigInt(whole) * 100n + BigInt(fraction.padEnd(2, '0'))
  if (fen <= 0n) {
    error.value = '退款金额须大于零。'
    return
  }
  const intent = JSON.stringify([auth.user?.id, order.value.trim(), fen.toString()])
  if (refundOperation?.intent !== intent) refundOperation = { intent, key: crypto.randomUUID() }
  const operation = refundOperation
  submittingRefund.value = true
  error.value = ''
  try {
    const { data } = await api.post(
      '/client/topups/' + encodeURIComponent(order.value.trim()) + '/refund-requests',
      { amount_cny_fen: fen.toString() },
      { headers: { 'Idempotency-Key': operation.key } }
    )
    if (refundOperation === operation) {
      result.value = '退款申请已登记 ' + data.refund_request_id
      refundAmount.value = ''
      refundOperation = undefined
    }
  } catch {
    if (refundOperation === operation) error.value = '无法登记退款，请核对订单或已有申请。'
  } finally {
    submittingRefund.value = false
  }
}
async function reviewTicket(id: string, decision: string) {
  try {
    await stepUp.run(() =>
      api.post('/admin/onebridge/refund-requests/' + encodeURIComponent(id), { decision })
    )
    await load()
  } catch (err) {
    if (isStepUpCancelled(err)) return
    error.value = '审核未完成，请核对管理权限、二次验证和可退余额。'
  }
}

async function load() {
  const version = ++loadVersion
  busy.value = true
  error.value = ''
  wallet.value = undefined
  devices.value = []
  tickets.value = []
  try {
    const catalog = (await api.get<{ items: ModelPrice[] }>('/public/models')).data.items
    if (version !== loadVersion) return
    prices.value = catalog
    if (admin.value) {
      const pending = (await api.get('/admin/onebridge/refund-requests')).data
      if (version !== loadVersion) return
      tickets.value = pending
    }
    if (admin.value && /^\d+$/.test(user.value)) {
      const summary = (await api.get<Wallet>('/admin/onebridge/users/' + user.value + '/summary'))
        .data
      if (version === loadVersion) wallet.value = summary
    } else if (!admin.value && auth.isAuthenticated) {
      const [summary, bindings] = await Promise.all([
        api.get<Wallet>('/client/billing/summary'),
        api.get<{ items: Binding[] }>('/client/devices')
      ])
      if (version !== loadVersion) return
      wallet.value = summary.data
      devices.value = bindings.data.items
    }
  } catch {
    if (version === loadVersion) error.value = '未能读取 OneBridge 数据，可稍后刷新。'
  } finally {
    if (version === loadVersion) busy.value = false
  }
}
async function queryOrder() {
  if (!order.value.trim()) return
  const owner = auth.user?.id
  const queriedOrder = order.value.trim()
  try {
    const { data } = await api.get<{ state: string; amount_cny_fen: string }>(
      '/client/topups/' + encodeURIComponent(order.value.trim())
    )
    if (owner === auth.user?.id && order.value.trim() === queriedOrder)
      result.value = data.state + ' · ' + yuan((BigInt(data.amount_cny_fen) * 1000000n).toString())
  } catch {
    if (owner === auth.user?.id && order.value.trim() === queriedOrder)
      result.value = '无法读取此账户的订单。'
  }
}
async function revoke(id: string) {
  if (!window.confirm('吊销后，此设备的 CLI 将需要重新接管。')) return
  try {
    await api.delete('/client/devices/' + encodeURIComponent(id))
    await load()
  } catch {
    error.value = '未能吊销设备。'
  }
}
async function exportUsage() {
  try {
    const res = await api.get<Blob>('/client/billing/usage.csv', { responseType: 'blob' })
    const u = URL.createObjectURL(res.data)
    const a = document.createElement('a')
    a.href = u
    a.download = 'onebridge-CNY.csv'
    a.click()
    setTimeout(() => URL.revokeObjectURL(u), 1000)
  } catch {
    error.value = '导出失败。'
  }
}
watch(
  [() => route.name, () => auth.user?.id, () => auth.isAuthenticated],
  () => {
    order.value = result.value = refundAmount.value = user.value = ''
    refundOperation = undefined
    void load()
  },
  { immediate: true }
)
</script>
<template>
  <main class="mx-auto max-w-5xl space-y-8 px-6 py-10 text-gray-900 dark:text-gray-100">
    <header class="flex flex-wrap items-center justify-between gap-4">
      <h1 class="text-3xl font-semibold">OneBridge</h1>
      <nav class="flex gap-4 text-sm underline">
        <a href="https://onebridge.site/downloads">桌面客户端下载</a
        ><a href="https://onebridge.site/guide">使用帮助</a
        ><router-link v-if="!auth.isAuthenticated" to="/login">登录</router-link>
      </nav>
    </header>
    <section>
      <h2 class="mb-3 text-xl font-semibold">人民币零售价</h2>
      <p v-if="!prices.length && !busy && !error">精选模型接入中。</p>
      <div v-for="m in prices" :key="m.model_id" class="border-b py-3">
        <h3>{{ m.display_name }} · {{ m.tools.map(toolLabel).join('、') }}</h3>
        <p v-for="b in bands(m)" :key="String(b.max_context_tokens_inclusive)" class="text-sm">
          上下文上限 {{ b.max_context_tokens_inclusive ?? '不限' }} · 每百万 token 输入 ¥{{
            b.input_price_cny
          }}，输出 ¥{{ b.output_price_cny }}，缓存读取 ¥{{ b.cache_read_price_cny }}
        </p>
      </div>
    </section>
    <form v-if="admin" class="flex gap-3" @submit.prevent="load">
      <label
        >用户 ID
        <input v-model="user" required pattern="[0-9]+" class="rounded border px-2" /></label
      ><button>查询钱包</button>
    </form>
    <section v-if="admin" class="space-y-2">
      <h2 class="text-xl font-semibold">待审核退款</h2>
      <p v-if="!tickets.length">暂无待审核申请。</p>
      <div v-for="ticket in tickets" :key="ticket.refund_request_id">
        {{ ticket.order_id }} · {{ yuan((BigInt(ticket.amount_cny_fen) * 1000000n).toString()) }}
        <button class="underline" @click="reviewTicket(ticket.refund_request_id, 'approve')">
          同意退款
        </button>
        <button class="underline" @click="reviewTicket(ticket.refund_request_id, 'decline')">
          拒绝
        </button>
      </div>
    </section>
    <p v-if="error" role="alert">{{ error }}</p>
    <section v-if="wallet" class="space-y-3">
      <h2 class="text-xl font-semibold">额度与账单</h2>
      <dl class="grid grid-cols-2 gap-3 md:grid-cols-3">
        <div
          v-for="[label, value] in [
            ['可用余额', wallet.available_units],
            ['今日消费', wallet.today_spent_units],
            ['今日缓存节省', wallet.cache_savings_units]
          ]"
          :key="label"
        >
          <dt>{{ label }}</dt>
          <dd class="font-mono" :title="displayYuan(value, 'precision')">
            {{ displayYuan(value, label === '可用余额' ? 'balance' : 'micro') }}
          </dd>
        </div>
      </dl>
      <button v-if="!admin" class="underline" @click="exportUsage">导出近 30 天 CSV</button>
      <p v-if="!wallet.recent_usage.length">尚无模型请求。</p>
      <article v-for="u in wallet.recent_usage" :key="u.request_id" class="border-t py-2">
        <strong>{{ u.model }} · {{ displayYuan(u.charged_units) }}</strong>
        <div>
          输入 {{ u.input_tokens ?? '未知' }} · 输出 {{ u.output_tokens ?? '未知' }} · 缓存读 / 写
          {{ u.cache_read_tokens ?? '未知' }} / {{ u.cache_creation_tokens ?? '未知' }} · 首次响应
          {{ u.ttft_ms == null ? '未知' : u.ttft_ms + ' ms' }}
        </div>
        <small>{{ u.request_id }}</small>
      </article>
    </section>
    <section v-if="wallet && !admin" class="space-y-3">
      <h2 class="text-xl font-semibold">设备与订单</h2>
      <div v-for="d in devices" :key="d.binding_id">
        {{ d.label || toolLabel(d.tool) }} · {{ d.status }}
        <button v-if="d.status === 'active'" class="underline" @click="revoke(d.binding_id)">
          吊销
        </button>
      </div>
      <form class="flex gap-2" @submit.prevent="queryOrder">
        <label>订单号 <input v-model="order" required class="rounded border px-2" /></label
        ><button>查单</button>
      </form>
      <form class="flex gap-2" @submit.prevent="requestRefund">
        <label
          >申请退款（元）
          <input
            v-model="refundAmount"
            required
            inputmode="decimal"
            class="rounded border px-2" /></label
        ><button :disabled="submittingRefund">提交退款申请</button>
      </form>
      <output>{{ result }}</output>
    </section>
    <button v-if="auth.isAuthenticated" :disabled="busy" @click="load">刷新</button>
    <TotpStepUpDialog v-if="admin" :controller="stepUp" />
  </main>
</template>
