import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import WebRegisterView from '../WebRegisterView.vue'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/api/client', () => ({ default: { get } }))
vi.mock('../LoginView.vue', () => ({
  default: { props: ['emailEntry'], template: '<div data-testid="code">{{ emailEntry.invitation }}</div>' }
}))

const methods = { password: true, oauth_providers: [], invitation_required_for_registration: false }
beforeEach(() => get.mockReset())

describe('choosing how the site signs a visitor in', () => {
  it('asks under the current contract', async () => {
    get.mockResolvedValueOnce({ data: { ...methods, email_code: true } })
    const page = mount(WebRegisterView)
    await flushPromises()
    expect(get).toHaveBeenCalledWith('/client/auth/methods', { headers: { 'OneBridge-Contract': '0.1.0-draft.6' } })
    expect(page.find('[data-testid=code]').exists()).toBe(true)
  })

  it('offers the email code when it is mailed to a request that passed human verification', async () => {
    get.mockResolvedValueOnce({ data: { ...methods, email_code: false, verified_email_code: true, invitation_required_for_registration: true } })
    const page = mount(WebRegisterView)
    await flushPromises()
    expect(page.get('[data-testid=code]').text()).toBe('true')
  })

  it('falls back to the other providers when no code can be mailed at all', async () => {
    get.mockResolvedValueOnce({ data: { ...methods, email_code: false, verified_email_code: false, oauth_providers: ['github'] } })
    const page = mount(WebRegisterView)
    await flushPromises()
    expect(page.find('[data-testid=code]').exists()).toBe(false)
    expect(page.get('a').attributes('href')).toBe('/api/v1/auth/oauth/github/start')
  })
})
