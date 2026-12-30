import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import EmailCodeForm from '../EmailCodeForm.vue'

const { post, gate } = vi.hoisted(() => ({ post: vi.fn(), gate: { reset: vi.fn(), verifyAction: vi.fn() } }))
vi.mock('@/api/client', () => ({ default: { post } }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ locale: { value: 'zh' } }) }))
vi.mock('@/components/CaptchaChallenge.vue', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    default: defineComponent({
      name: 'CaptchaChallenge',
      emits: ['verify', 'expire', 'error'],
      setup(_, { expose }) {
        expose(gate)
        return () => h('div', { 'data-testid': 'gate' })
      }
    })
  }
})

const email = 'user@example.test'
const send = '/client/auth/email/send'
const sent = { data: { challenge_id: 'test', resend_after_seconds: 60 } }
const off = { turnstileEnabled: false, turnstileSiteKey: '', tencentEnabled: false, tencentAppId: '' }
const mounted: ReturnType<typeof mount>[] = []
async function create(human?: Record<string, unknown>) {
  const form = mount(EmailCodeForm, { attachTo: document.body, props: { disabled: false, invitationRequired: false, human: human as never } })
  mounted.push(form)
  await form.get('input[type=email]').setValue(email)
  return form
}
const widget = (form: Awaited<ReturnType<typeof create>>) => form.getComponent({ name: 'CaptchaChallenge' })

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
  vi.clearAllMocks()
  post.mockReset()
})
afterEach(() => {
  mounted.splice(0).forEach(form => form.unmount())
  vi.useRealTimers()
})

describe('email code sign-in on a site that asks for human verification', () => {
  it('shows nothing and sends the address alone when the site asks for none', async () => {
    post.mockResolvedValueOnce(sent)
    const form = await create()
    expect(form.find('[data-testid=gate]').exists()).toBe(false)
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenCalledWith(send, { email })
  })

  it('waits for the widget, presents its proof once and asks for a new one to resend', async () => {
    const form = await create({ ...off, turnstileEnabled: true, turnstileSiteKey: 'site' })
    expect(form.get('button[type=submit]').attributes('disabled')).toBeDefined()
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(post).not.toHaveBeenCalled()

    widget(form).vm.$emit('verify', 'proof-1', '')
    await flushPromises()
    expect(form.get('button[type=submit]').attributes('disabled')).toBeUndefined()
    post.mockResolvedValueOnce(sent)
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith(send, { email, turnstile_token: 'proof-1' })
    expect(gate.reset).toHaveBeenCalledTimes(1)

    // The cooldown is over, and the spent proof still sends nothing.
    await vi.advanceTimersByTimeAsync(60000)
    const resend = form.get('button:last-child')
    expect(resend.attributes('disabled')).toBeDefined()
    widget(form).vm.$emit('verify', 'proof-2', '')
    await flushPromises()
    post.mockResolvedValueOnce(sent)
    await resend.trigger('click')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith(send, { email, turnstile_token: 'proof-2' })
    expect(post).toHaveBeenCalledTimes(2)
    // Checking the code presents no proof.
    post.mockResolvedValueOnce({ data: { ok: true } })
    await form.findAll('input[autocomplete="one-time-code"]')[0].setValue('123456')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/client/auth/email/verify', expect.not.objectContaining({ turnstile_token: expect.anything() }))
    expect(gate.reset).toHaveBeenCalledTimes(2)
  })

  it('says so when the proof is turned down, and when it has expired asks again', async () => {
    const form = await create({ ...off, turnstileEnabled: true, turnstileSiteKey: 'site' })
    widget(form).vm.$emit('verify', 'proof-1', '')
    await flushPromises()
    post.mockRejectedValueOnce({ status: 403, reason: 'verification_failed' })
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(form.get('[role=alert]').text()).toContain('人机验证未通过')
    expect(gate.reset).toHaveBeenCalledTimes(1)
    expect(form.get('button[type=submit]').attributes('disabled')).toBeDefined()
    widget(form).vm.$emit('verify', 'proof-2', '')
    await flushPromises()
    expect(form.get('button[type=submit]').attributes('disabled')).toBeUndefined()
    widget(form).vm.$emit('expire')
    await flushPromises()
    expect(form.get('button[type=submit]').attributes('disabled')).toBeDefined()
    // The site switched verification on after this page was loaded.
    post.mockRejectedValueOnce({ status: 403, reason: 'browser_verification_required' })
    const stale = await create()
    await stale.get('form').trigger('submit')
    await flushPromises()
    expect(stale.get('[role=alert]').text()).toContain('请刷新页面')
  })

  it('asks in a dialog when the code is requested, and sends nothing when the dialog is closed', async () => {
    const form = await create({ ...off, tencentEnabled: true, tencentAppId: 'app' })
    expect(form.get('button[type=submit]').attributes('disabled')).toBeUndefined()
    gate.verifyAction.mockResolvedValueOnce(null)
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(post).not.toHaveBeenCalled()
    expect(gate.reset).not.toHaveBeenCalled()
    gate.verifyAction.mockResolvedValueOnce({ token: 'ticket', randstr: '@rand' })
    post.mockResolvedValueOnce(sent)
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith(send, { email, tencent_captcha_ticket: 'ticket', tencent_captcha_randstr: '@rand' })
    expect(gate.reset).toHaveBeenCalledTimes(1)

    const other = await create({ ...off, aliyunEnabled: true, aliyunSceneId: 'scene', aliyunPrefix: 'prefix' })
    gate.verifyAction.mockResolvedValueOnce({ token: 'param', randstr: '' })
    post.mockResolvedValueOnce(sent)
    await other.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith(send, { email, turnstile_token: 'param' })
  })

  it('lends its dialog to the other sign-in buttons of the page', async () => {
    const form = await create({ ...off, tencentEnabled: true, tencentAppId: 'app' })
    gate.verifyAction.mockResolvedValueOnce({ token: 'ticket', randstr: '@rand' })
    expect(await (form.vm as unknown as { verifyAction: () => Promise<unknown> }).verifyAction()).toEqual({ token: 'ticket', randstr: '@rand' })
    const plain = await create()
    expect(await (plain.vm as unknown as { verifyAction: () => Promise<unknown> }).verifyAction()).toBeNull()
  })
})
