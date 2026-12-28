import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import OneBridgeView from '../OneBridgeView.vue'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), delete: vi.fn() }))
const account = reactive({ user: null as { id: number } | null, isAuthenticated: false })
const route = reactive({ name: 'OneBridge' })
vi.mock('@/api/client', () => ({ default: api }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => account }))
vi.mock('vue-router', () => ({ useRoute: () => route }))

const summary = { available_units: '10000000000', held_units: '0', recent_usage: [] }
const render = () =>
  mount(OneBridgeView, {
    global: {
      stubs: {
        RouterLink: true,
        TotpStepUpDialog: {
          props: ['controller'],
          template:
            '<button v-if="controller.visible.value" data-verify @click="controller.onVerified()">verify</button>'
        }
      }
    }
  })
beforeEach(() => {
  vi.resetAllMocks()
  route.name = 'OneBridge'
  account.user = null
  account.isAuthenticated = false
  api.get.mockImplementation(async (path: string) => ({
    data:
      path === '/public/models' || path === '/client/devices' ? { items: [] } : summary
  }))
})

describe('OneBridge console', () => {
  it('lists what the model catalog charges, for each tool a model is offered to', async () => {
    const band = { input_price_cny: '2.00', cache_read_price_cny: '0.20', output_price_cny: '8.00' }
    api.get.mockResolvedValue({
      data: {
        items: [
          { model_id: 'flat', display_name: 'Flat', tools: ['claude_code', 'codex_cli'], ...band },
          {
            model_id: 'banded',
            display_name: 'Banded',
            tools: ['workbuddy'],
            ...band,
            price_bands: [
              { max_context_tokens_inclusive: 200000, ...band },
              { ...band, max_context_tokens_inclusive: null, input_price_cny: '4.00' }
            ]
          }
        ]
      }
    })
    const view = render()
    await flushPromises()
    const [flat, banded] = view.findAll('section')[0].findAll('div')
    expect(flat.text()).toContain('Flat · Claude Code、Codex（CLI / 桌面端通用）')
    expect(flat.findAll('p').map((p) => p.text())).toEqual([
      '上下文上限 不限 · 每百万 token 输入 ¥2.00，输出 ¥8.00，缓存读取 ¥0.20'
    ])
    expect(banded.text()).toContain('Banded · WorkBuddy')
    expect(banded.findAll('p').map((p) => p.text())).toEqual([
      '上下文上限 200000 · 每百万 token 输入 ¥2.00，输出 ¥8.00，缓存读取 ¥0.20',
      '上下文上限 不限 · 每百万 token 输入 ¥4.00，输出 ¥8.00，缓存读取 ¥0.20'
    ])
    view.unmount()
  })
  it('retries the same refund review after the administrator verifies the session', async () => {
    route.name = 'OneBridgeAdminWallet'
    account.user = { id: 2 }
    account.isAuthenticated = true
    api.get.mockImplementation(async (path: string) => ({
      data:
        path === '/public/models'
          ? { items: [] }
          : [
              {
                refund_request_id: 'ticket',
                order_id: 'order',
                amount_cny_fen: '45',
                state: 'requested'
              }
            ]
    }))
    api.post
      .mockRejectedValueOnce({ reason: 'STEP_UP_REQUIRED' })
      .mockResolvedValueOnce({ data: null })
    const view = render()
    await flushPromises()
    await view
      .findAll('button')
      .find((button) => button.text() === '同意退款')!
      .trigger('click')
    await flushPromises()
    expect(api.post).toHaveBeenCalledTimes(1)
    await view.get('[data-verify]').trigger('click')
    await flushPromises()
    expect(api.post.mock.calls[1]).toEqual([
      '/admin/onebridge/refund-requests/ticket',
      { decision: 'approve' }
    ])
    view.unmount()
  })
  it('offers public prices and downloads without fetching a private wallet', async () => {
    const view = render()
    await flushPromises()
    expect(api.get.mock.calls.map((c) => c[0])).toEqual(['/public/models'])
    expect(view.get('a[href="https://onebridge.site/downloads"]').exists()).toBe(true)
    view.unmount()
  })

  it('ignores a wallet response arriving after logout', async () => {
    account.user = { id: 1 }
    account.isAuthenticated = true
    let deliver!: () => void
    api.get.mockImplementation(async (path: string) => {
      if (path === '/client/billing/summary')
        return new Promise((resolve) => {
          deliver = () => resolve({ data: summary })
        })
      return { data: { items: [] } }
    })
    const view = render()
    await flushPromises()
    account.user = null
    account.isAuthenticated = false
    await flushPromises()
    deliver()
    await flushPromises()
    expect(view.text()).not.toContain('¥100.00')
    expect(view.text()).not.toContain('设备与订单')
    view.unmount()
  })

  it('retains the operation key across an uncertain partial-refund submission', async () => {
    account.user = { id: 1 }
    account.isAuthenticated = true
    const view = render()
    await flushPromises()
    expect(view.text()).toContain('¥100.00')
    const [lookup, refund] = view.findAll('form')
    await lookup.get('input').setValue('fixture-order')
    await refund.get('input').setValue('1.09')
    api.post
      .mockRejectedValueOnce(new Error('lost acknowledgment'))
      .mockResolvedValueOnce({ data: { refund_request_id: 'fixture' } })
    await refund.trigger('submit')
    await flushPromises()
    await refund.trigger('submit')
    await flushPromises()
    const [first, second] = api.post.mock.calls
    expect(first[0]).toBe('/client/topups/fixture-order/refund-requests')
    expect(first[1]).toEqual({ amount_cny_fen: '109' })
    expect(first[2].headers['Idempotency-Key']).toBeTruthy()
    expect(second).toEqual(first)
    expect(view.text()).toContain('退款申请已登记 fixture')
    view.unmount()
  })
})
