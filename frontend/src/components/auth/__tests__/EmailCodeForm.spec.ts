import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import EmailCodeForm from '../EmailCodeForm.vue'

const { post } = vi.hoisted(() => ({ post: vi.fn() }))
vi.mock('@/api/client', () => ({ default: { post } }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: { ref: 'LOCAL123' } }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ locale: { value: 'zh' } }) }))

const email = 'user@example.test'
const selector = 'input[autocomplete="one-time-code"][inputmode="numeric"]'
const create = () => mount(EmailCodeForm, {
  attachTo: document.body,
  props: { disabled: false, invitationRequired: false }
})

describe('email code sign-in', () => {
  let form: ReturnType<typeof create>

  beforeEach(async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
    post.mockReset().mockResolvedValueOnce({ data: { challenge_id: 'test', resend_after_seconds: 60 } })
    form = create()
    await form.get('input[type=email]').setValue(email)
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/client/auth/email/send', { email })
  })

  afterEach(() => {
    form.unmount()
    vi.useRealTimers()
  })

  it('moves focus, deletes, preserves leading zeroes and submits only once while pending', async () => {
    const cells = form.findAll<HTMLInputElement>(selector)
    expect(cells).toHaveLength(6)
    expect(document.activeElement).toBe(cells[0].element)
    await cells[0].setValue('x')
    expect(cells[0].element.value).toBe('')
    await cells[0].setValue('0')
    expect(document.activeElement).toBe(cells[1].element)
    await cells[1].trigger('keydown', { key: 'Backspace' })
    expect(document.activeElement).toBe(cells[0].element)
    expect(cells[0].element.value).toBe('')
    let finish!: () => void
    post.mockImplementationOnce(() => new Promise(resolve => {
      finish = () => resolve({ data: { requires_2fa: true } })
    }))
    for (const [i, digit] of [...'012345'].entries()) {
      expect(post).toHaveBeenCalledTimes(1)
      expect(document.activeElement).toBe(cells[i].element)
      await cells[i].setValue(digit)
    }
    expect(post).toHaveBeenLastCalledWith('/client/auth/email/verify', expect.objectContaining({
      email, code: '012345', challenge_id: 'test', aff_code: 'LOCAL123'
    }))
    expect(form.get('[role=status]').text()).toContain('正在验证')
    expect(cells.every(c => c.element.disabled)).toBe(true)
    await form.get('form').trigger('submit')
    await cells[5].trigger('input')
    expect(post).toHaveBeenCalledTimes(2)
    finish()
    await flushPromises()
    expect(form.emitted('authenticated')).toEqual([[{ requires_2fa: true }]])
  })

  it('filters pasted text in any cell and clears and refocuses on rejection', async () => {
    post.mockRejectedValueOnce({ status: 401 })
    const cells = form.findAll<HTMLInputElement>(selector)
    await cells[2].trigger('paste', { clipboardData: { getData: () => '验证码 01-2 345' } })
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/client/auth/email/verify', expect.objectContaining({ code: '012345' }))
    expect(form.get('[role=alert]').text()).toContain('验证码无效或已过期')
    expect(cells.every(c => c.element.value === '')).toBe(true)
    expect(document.activeElement).toBe(cells[0].element)
    expect(form.get('button:last-child').attributes('disabled')).toBeDefined()
    await form.get('button').trigger('click')
    expect(form.findAll(selector)).toHaveLength(0)
    expect(form.get('button[type=submit]').attributes('disabled')).toBeDefined()
  })

  it('resends after cooldown, clears stale input and accepts full browser autofill', async () => {
    await form.setProps({ invitationRequired: true })
    await form.get('input[maxlength="128"]').setValue('invite')
    const cells = form.findAll<HTMLInputElement>(selector)
    await cells[0].setValue('3')
    post.mockResolvedValueOnce({ data: { challenge_id: 'new', resend_after_seconds: 60 } })
    await vi.advanceTimersByTimeAsync(60000)
    await form.get('button:last-child').trigger('click')
    await flushPromises()
    expect(cells[0].element.value).toBe('')
    post.mockResolvedValueOnce({ data: { ok: true } })
    await cells[0].setValue('567890')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/client/auth/email/verify', expect.objectContaining({
      code: '567890', challenge_id: 'new', invitation_code: 'invite'
    }))
    expect(form.emitted('authenticated')).toHaveLength(1)
  })
})
