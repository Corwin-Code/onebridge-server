import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import DesktopSignInView from '../DesktopSignInView.vue'

const { post, replace, logout, assign, route } = vi.hoisted(() => ({
  post: vi.fn(), replace: vi.fn(), logout: vi.fn(), assign: vi.fn(),
  route: { fullPath: '', query: {} as Record<string, unknown> }
}))
vi.mock('@/api/client', () => ({ default: { post } }))
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ replace }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ locale: { value: 'zh' } }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { email: 'owner@example.test' }, logout }) }))
vi.mock('@/components/layout', () => ({ AuthLayout: { template: '<main><slot /></main>' } }))

const request = 'r'.repeat(43)
const approve = '/client/auth/browser/approve'
const allowed = 'onebridge://auth/callback?code=' + 'c'.repeat(43) + '&state=' + 's'.repeat(43)
const originalLocation = window.location
const mounted: ReturnType<typeof mount>[] = []
function render(query: Record<string, unknown> = { request }) {
  route.query = query
  route.fullPath = '/auth/desktop?request=' + request
  const page = mount(DesktopSignInView)
  mounted.push(page)
  return page
}

beforeEach(() => {
  vi.clearAllMocks()
  Object.defineProperty(window, 'location', { configurable: true, value: { ...originalLocation, assign } })
})
afterEach(() => {
  mounted.splice(0).forEach(page => page.unmount())
  Object.defineProperty(window, 'location', { configurable: true, value: originalLocation })
})

describe('approving a desktop sign-in in the browser', () => {
  it('names the account and sends the desktop its one-time code when allowed', async () => {
    let finish!: () => void
    post.mockImplementationOnce(() => new Promise(resolve => {
      finish = () => resolve({ data: { callback_url: allowed } })
    }))
    const page = render()
    expect(page.get('[data-testid=account]').text()).toBe('owner@example.test')
    expect(post).not.toHaveBeenCalled()
    // An answer is sent once, however often it is clicked.
    await page.get('[data-testid=allow]').trigger('click')
    expect(page.get('[data-testid=allow]').attributes('disabled')).toBeDefined()
    await page.get('[data-testid=allow]').trigger('click')
    await page.get('[data-testid=refuse]').trigger('click')
    finish()
    await flushPromises()
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith(approve, { request, allow: true })
    expect(assign).toHaveBeenCalledWith(allowed)
    expect(page.find('[data-testid=allow]').exists()).toBe(false)
    expect(page.get('[data-testid=open]').attributes('href')).toBe(allowed)
    expect(page.get('[role=status]').text()).toContain('已允许')
  })

  it('tells the desktop when the account refuses', async () => {
    const refused = 'onebridge://auth/callback?error=access_denied&state=' + 's'.repeat(43)
    post.mockResolvedValueOnce({ data: { callback_url: refused } })
    const page = render()
    await page.get('[data-testid=refuse]').trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledWith(approve, { request, allow: false })
    expect(assign).toHaveBeenCalledWith(refused)
    expect(page.get('[role=status]').text()).toContain('已拒绝')
    expect(page.find('[data-testid=open]').exists()).toBe(false)
  })

  it('follows nothing but the address of the desktop', async () => {
    for (const address of ['https://example.test/auth/callback?code=x', 'onebridge://other/callback?code=x', 'javascript:alert(1)', undefined]) {
      post.mockResolvedValueOnce({ data: { callback_url: address } })
      const page = render()
      await page.get('[data-testid=allow]').trigger('click')
      await flushPromises()
      expect(page.get('[role=alert]').text()).toContain('暂时无法完成')
      expect(page.find('[data-testid=allow]').exists()).toBe(true)
    }
    expect(assign).not.toHaveBeenCalled()
  })

  it('says why a request can no longer be answered here', async () => {
    for (const [problem, words] of [
      [{ status: 410, reason: 'request_expired' }, '已失效'],
      [{ status: 403, reason: 'approval_browser_mismatch' }, '不是从这个浏览器发起的']
    ] as const) {
      post.mockRejectedValueOnce(problem)
      const page = render()
      await page.get('[data-testid=allow]').trigger('click')
      await flushPromises()
      expect(page.get('[role=alert]').text()).toContain(words)
      expect(page.find('[data-testid=allow]').exists()).toBe(false)
    }
    // A failure that may pass leaves the question on the page.
    post.mockRejectedValueOnce({ status: 503 }).mockResolvedValueOnce({ data: { callback_url: allowed } })
    const page = render()
    await page.get('[data-testid=allow]').trigger('click')
    await flushPromises()
    expect(page.get('[role=alert]').text()).toContain('请重试')
    await page.get('[data-testid=allow]').trigger('click')
    await flushPromises()
    expect(assign).toHaveBeenCalledWith(allowed)
  })

  it('asks nothing without a request to answer', () => {
    for (const query of [{}, { request: 'short' }, { request: [request, request] }, { request: request + '/' }]) {
      const page = render(query)
      expect(page.get('[role=alert]').text()).toContain('已失效')
      expect(page.find('[data-testid=allow]').exists()).toBe(false)
    }
    expect(post).not.toHaveBeenCalled()
  })

  it('comes back to the same request after signing in as another account', async () => {
    logout.mockResolvedValueOnce(undefined)
    const page = render()
    await page.get('[data-testid=switch]').trigger('click')
    await flushPromises()
    expect(logout).toHaveBeenCalledTimes(1)
    expect(replace).toHaveBeenCalledWith({ path: '/login', query: { redirect: '/auth/desktop?request=' + request } })
    expect(post).not.toHaveBeenCalled()
  })
})
