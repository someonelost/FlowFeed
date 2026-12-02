import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
import CommentsPanel from './CommentsPanel.vue'
import type { CommentPage, User } from '../types'

vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))

const user: User = { id: 7, username: 'owner', display_name: '本人', bio: '', role: 'user', created_at: 1 }
const page = (videoID: number, body: string): CommentPage => ({
  items: [{ id: videoID * 100, video_id: videoID, author_id: user.id, body, created_at: 1 }],
  authors: { [user.id]: user }, has_more: false, next_cursor: '',
})
let pinia: ReturnType<typeof createPinia>

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setUser(user)
  vi.mocked(api).mockReset()
  vi.stubGlobal('confirm', vi.fn(() => true))
})
afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })

async function render(videoId = 1) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push('/')
  await router.isReady()
  return mount(CommentsPanel, { props: { videoId, open: true }, global: { plugins: [pinia, router] } })
}

it('sends one deletion and emits one count decrement for two immediate clicks on the same comment', async () => {
  let finish!: (value: unknown) => void
  vi.mocked(api).mockImplementation(async (_path, options) => {
    if (options?.method === 'DELETE') return new Promise(resolve => { finish = resolve })
    return page(1, '待删除评论') as never
  })
  const wrapper = await render()
  await flushPromises()
  const remove = wrapper.findAll('button').find(button => button.text() === '删除')!

  // Fire within one render tick: a disabled attribute alone cannot prevent the second handler.
  remove.element.click()
  remove.element.click()
  await flushPromises()
  expect(vi.mocked(api).mock.calls.filter(([, options]) => options?.method === 'DELETE')).toHaveLength(1)
  expect(confirm).toHaveBeenCalledTimes(1)
  expect(remove.attributes('disabled')).toBeDefined()

  finish({ ok: true })
  await flushPromises()
  expect(wrapper.text()).not.toContain('待删除评论')
  expect(wrapper.emitted('changed')).toEqual([[-1]])
  wrapper.unmount()
})

it('ignores a late comment page from the previous video even when the transport ignores cancellation', async () => {
  let finishOld!: (value: unknown) => void
  let oldSignal: AbortSignal | undefined
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (path.startsWith('/videos/1/comments')) {
      oldSignal = options?.signal ?? undefined
      return new Promise(resolve => { finishOld = resolve })
    }
    return page(2, '新视频评论') as never
  })
  const wrapper = await render(1)
  await wrapper.setProps({ videoId: 2 })
  await flushPromises()
  expect(oldSignal?.aborted).toBe(true)
  expect(wrapper.text()).toContain('新视频评论')

  finishOld(page(1, '旧视频迟到评论'))
  await flushPromises()
  expect(wrapper.text()).toContain('新视频评论')
  expect(wrapper.text()).not.toContain('旧视频迟到评论')
  expect(wrapper.emitted('changed')).toBeUndefined()
  wrapper.unmount()
})
