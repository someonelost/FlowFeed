import { afterEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
import UploadView from './UploadView.vue'

const push = vi.fn()
vi.mock('vue-router', () => ({ useRouter: () => ({ push }), onBeforeRouteLeave: vi.fn() }))
vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))
vi.mock('../composables/sha256', () => ({ hashBlob: async () => 'digest' }))
afterEach(() => { vi.unstubAllGlobals(); vi.resetAllMocks() })

it.each(['reject', 'resolve'])('prevents resubmission after a confirmed publication and navigation failure (%s)', async mode => {
  const pinia = createPinia(); setActivePinia(pinia)
  const storage = new Map<string, string>()
  vi.stubGlobal('localStorage', { getItem: storage.get.bind(storage), setItem: storage.set.bind(storage), removeItem: storage.delete.bind(storage), length: 0 })
  useAuthStore().setUser({ id: 7, username: 'owner', display_name: '本人', bio: '', role: 'user', created_at: 1 })
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL() { return 'blob:preview' }
    static revokeObjectURL() {}
  })
  vi.mocked(api).mockImplementation(async path => {
    if (path === '/me/uploads') return { items: [] } as never
    if (path === '/uploads') return { status: 'completed', media_path: '/media/clip.webm' } as never
    return { status: 'published', id: 42 } as never
  })
  if (mode === 'reject') push.mockRejectedValue(new Error('导航失败'))
  else push.mockResolvedValue(new Error('导航中止'))
  const wrapper = mount(UploadView, { global: { plugins: [pinia] } })
  const input = wrapper.get('input[type=file]')
  Object.defineProperty(input.element, 'files', { value: [new File(['test'], 'clip.webm', { type: 'video/webm' })] })
  await input.trigger('change')
  await wrapper.get('form').trigger('submit'); await flushPromises()
  expect(push).toHaveBeenCalledWith('/?video=42')
  await wrapper.get('.upload-actions .primary').trigger('click'); await flushPromises()
  expect(push).toHaveBeenCalledTimes(2)
  await wrapper.get('form').trigger('submit'); await flushPromises()
  expect(vi.mocked(api).mock.calls.filter(([path]) => path === '/videos')).toHaveLength(1)
  expect(wrapper.get('[role=alert]').text()).toContain('跳转')
  wrapper.unmount()
})
