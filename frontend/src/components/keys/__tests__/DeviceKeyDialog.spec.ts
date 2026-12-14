import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import DeviceKeyDialog from '../DeviceKeyDialog.vue'

const { post, auth, writeText } = vi.hoisted(() => ({
  post: vi.fn(), auth: { user: { id: 7 } }, writeText: vi.fn()
}))
vi.mock('@/api/client', () => ({ default: { post } }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
enableAutoUnmount(afterEach)

const open = async () => {
  const view=mount(DeviceKeyDialog,{props:{owner:7,english:true}})
  const field=view.find('input')
  if(field.exists() && !field.element.value)await field.setValue('Development laptop')
  return view
}
const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
const response = () => ({ data: { device_api_key: crypto.randomUUID() } })
const submit = async (view: Awaited<ReturnType<typeof open>>) => {
  await view.get('form button:last-child').trigger('click')
  await flushPromises()
}

beforeEach(() => {
  sessionStorage.clear()
  auth.user.id = 7
  post.mockReset()
  writeText.mockReset()
  Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, value: vi.fn() })
  Object.defineProperty(HTMLDialogElement.prototype, 'close', { configurable: true, value: vi.fn() })
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
})
afterEach(() => {
  if (originalClipboard) Object.defineProperty(navigator, 'clipboard', originalClipboard)
  else Reflect.deleteProperty(navigator, 'clipboard')
})

describe('General API key issuance', () => {
  it('rotates only the selected binding and uses a separate retry slot',async()=>{
    const id=crypto.randomUUID()
    post.mockResolvedValueOnce(response())
    const view=mount(DeviceKeyDialog,{props:{owner:7,english:true,rotate:{id,label:'Mac'}}})
    expect(view.get('input').element.readOnly).toBe(true)
    expect(post).not.toHaveBeenCalled()
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/client/api-keys/'+id+'/rotate',{},expect.objectContaining({headers:{'Idempotency-Key':expect.any(String)}}))
    expect(view.emitted('created')).toHaveLength(1)
    expect(sessionStorage.length).toBe(0)
  })

  it('issues only on confirmation, refreshes bindings, and erases the one-time value after copying', async () => {
    const reply = response()
    post.mockResolvedValue(reply)
    writeText.mockResolvedValue(undefined)
    const view = await open()
    expect(post).not.toHaveBeenCalled()
    await submit(view)
    const [path, body, config] = post.mock.calls[0]
    expect(path).toBe('/client/api-keys')
    expect(body).toEqual({label:'Development laptop'})
    expect(config.headers['Idempotency-Key']).toEqual(expect.any(String))
    expect(view.emitted('created')).toHaveLength(1)
    expect(sessionStorage.length).toBe(0)
    expect(view.get('input').element.value).toBe(reply.data.device_api_key)
    await submit(view)
    expect(writeText).toHaveBeenCalledOnce()
    expect(view.find('input').exists()).toBe(false)
    expect(view.text()).toContain('Copied.')
    expect(view.findAll('form button')).toHaveLength(1)
    expect(view.get('button[aria-label="Close"]').exists()).toBe(true)
  })

  it('reuses the same request after a lost response and keeps the key selectable if clipboard access is denied', async () => {
    post.mockRejectedValueOnce({ status: 0 }).mockResolvedValueOnce(response())
    writeText.mockRejectedValue(new Error('denied'))
    const view = await open()
    await submit(view)
    expect(view.text()).toContain('Retry the same request')
    await submit(view)
    expect(post.mock.calls[1]).toEqual(post.mock.calls[0])
    await submit(view)
    expect(view.find('input').exists()).toBe(true)
    expect(view.text()).toContain('Ctrl+C')
    await view.get('button:first-child').trigger('click')
    expect(view.emitted('close')).toHaveLength(1)
    expect(view.get('input').element.value).toBe('')
  })

  it('ignores duplicate clicks and a late result after leaving, then recovers the same unconfirmed operation', async () => {
    let finish!: (r: ReturnType<typeof response>) => void
    post.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const view = await open()
    const button = view.get('form button:last-child')
    await Promise.all([button.trigger('click'), button.trigger('click')])
    expect(post).toHaveBeenCalledOnce()
    window.dispatchEvent(new Event('pagehide'))
    finish(response())
    await flushPromises()
    expect(view.find('input[autocomplete=off]').exists()).toBe(false)
    expect(view.emitted('created')).toBeUndefined()
    view.unmount()
    post.mockResolvedValueOnce(response())
    const retry = await open()
    await submit(retry)
    expect(post.mock.calls[1]).toEqual(post.mock.calls[0])
  })

  it('does not display a response for another account or issue a replacement on conflict', async () => {
    post.mockRejectedValueOnce({ status: 409 })
    const view = await open()
    await submit(view)
    expect(view.text()).toContain('check your device list')
    expect(view.findAll('form button')).toHaveLength(1)
    expect(view.get('button[aria-label="Close"]').exists()).toBe(true)
    expect(post).toHaveBeenCalledOnce()
    const other = await open()
    post.mockImplementationOnce(async () => { auth.user.id = 8; return response() })
    await submit(other)
    expect(other.find('input[readonly][autocomplete=off]').exists()).toBe(false)
    expect(other.emitted('created')).toBeUndefined()
  })
})
