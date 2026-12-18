import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import LauncherView from '../LauncherView.vue'

const { get, post, remove, query } = vi.hoisted(() => ({
  get: vi.fn(), post: vi.fn(), remove: vi.fn(), query: { ticket: '', desktop: '' }
}))
vi.mock('vue-router', () => ({ useRoute: () => ({ query, fullPath: '/launcher?ticket=' + query.ticket + query.desktop }) }))
vi.mock('@/api/client', () => ({ apiClient: { get, post, delete: remove } }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { id: 5, email: 'user@example.test' } }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<div><slot/></div>' } }))

describe('AI Whale launcher consent', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    query.ticket = 'signed-test'
    query.desktop = ''
    get.mockResolvedValue({ data: [] })
    post.mockResolvedValue({ data: { code: 'AB21-CDEF' } })
  })
  it('requires a separate explicit approval inside the desktop window', async () => {
    query.ticket = 'a'.repeat(64) + '.1800000000.' + 'B'.repeat(43)
    query.desktop = '&desktop=1'
    const view = mount(LauncherView)
    await flushPromises()
    expect(view.find('.launcher-connect').exists()).toBe(true)
    expect(view.text()).toContain('AB21-CDEF')
    expect(view.text()).toContain('30 天')
    expect(view.text()).toContain('user@example.test')
    expect(view.find('a').exists()).toBe(false)
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/user/launcher/preview', { ticket: query.ticket })
    await view.get('.btn-primary').trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/user/launcher/approve', { ticket: query.ticket })
    expect(view.text()).toContain('正在连接')
    expect(get).not.toHaveBeenCalled()
    view.unmount()
  })
  it('only confirms the device and leaves group selection to the launcher', async () => {
    const view = mount(LauncherView)
    await flushPromises()
    expect(view.text()).toContain('AB21-CDEF')
    expect(view.text()).toContain('user@example.test')
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/user/launcher/preview', { ticket: 'signed-test' })
    const approval = view.get('.btn-primary')
    expect(view.find('select').exists()).toBe(false)
    expect(view.find('a[href="/keys"]').exists()).toBe(false)
    expect(get).not.toHaveBeenCalled()
    expect(approval.attributes('disabled')).toBeUndefined()
    await approval.trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/user/launcher/approve', { ticket: 'signed-test' })
    expect(view.text()).toContain('已授权这台电脑')
    expect(view.text()).toContain('返回启动器')
    expect(view.find('.btn-primary').exists()).toBe(false)
    expect(get).not.toHaveBeenCalled()
    expect(view.find('select').exists()).toBe(false)
    view.unmount()
  })
  it('never offers approval on an expired link', async () => {
    post.mockRejectedValueOnce(new Error('expired'))
    const view = mount(LauncherView)
    await flushPromises()
    expect(view.text()).toContain('已过期')
    expect(view.find('.btn-primary').exists()).toBe(false)
    view.unmount()
  })
  it('shows only device management without a ticket and confirms revocation', async () => {
    query.ticket = ''
    get.mockResolvedValue({ data: [{ id: 27, name: 'Windows', expires_at: '2027-02-01T12:00:00Z' }] })
    const view = mount(LauncherView)
    await flushPromises()
    expect(post).not.toHaveBeenCalled()
    const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
    await view.get('article button').trigger('click')
    expect(remove).not.toHaveBeenCalled()
    await view.get('article button').trigger('click')
    expect(remove).toHaveBeenCalledWith('/user/launcher/devices/27')
    confirm.mockRestore()
    view.unmount()
  })
})
