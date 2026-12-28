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
    expect(view.text()).toContain('另行开启生图或视频才会分别创建专用密钥')
    expect(view.text()).toContain('与对话共用账户余额')
    expect(view.text()).toContain('撤销设备会停用全部设备密钥')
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
    expect(view.text()).toContain('另行开启生图后才会在本账号创建独立图片密钥')
    expect(view.text()).toContain('与对话共用账户余额')
    expect(view.text()).toContain('已开始的请求仍可能结算')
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
  it('only displays explicitly returned image access per device', async () => {
    query.ticket = ''
    const sample = { name: 'Windows', connected: true, expires_at: '2027-02-01T12:00:00Z' }
    get.mockResolvedValue({ data: [
      { ...sample, id: 1, image_enabled: true, video_enabled: false },
      { ...sample, id: 2, image_enabled: false, video_enabled: true },
      { ...sample, id: 3 },
      { ...sample, id: 4, image_enabled: 'false', video_enabled: 'true' }
    ] })
    const view = mount(LauncherView)
    await flushPromises()
    const rows = view.findAll('article')
    expect(rows[0].text()).toContain('生图已开启')
    expect(rows[1].text()).toContain('生图未开启')
    expect(rows[0].text()).toContain('视频未开启')
    expect(rows[1].text()).toContain('视频已开启')
    expect(rows[2].text()).not.toContain('视频')
    expect(rows[3].text()).not.toContain('视频')
    expect(rows[2].text()).not.toContain('生图')
    expect(rows[3].text()).not.toContain('生图')
    get.mockRejectedValueOnce(new Error('offline'))
    await view.get('section button').trigger('click')
    await flushPromises()
    expect(view.text()).not.toContain('生图已开启')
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
    expect(confirm).toHaveBeenCalledWith(expect.stringContaining('图片和视频密钥将同时停用，未下载的视频可能无法取回，已开始的请求仍可能结算'))
    expect(remove).not.toHaveBeenCalled()
    await view.get('article button').trigger('click')
    expect(remove).toHaveBeenCalledWith('/user/launcher/devices/27')
    confirm.mockRestore()
    view.unmount()
  })
})
