import { beforeEach, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
import FeedView from './FeedView.vue'
import type { Card, User } from '../types'

vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))

const viewer: User = { id: 7, username: 'viewer', display_name: '本人', bio: '', role: 'user', created_at: 1 }
const card: Card = {
  author: { ...viewer, id: 8, username: 'creator', display_name: '创作者' },
  video: { id: 11, author_id: 8, title: '测试作品', description: '', media_path: '/media/8/test.mp4', cover_path: '', status: 'published', published_at: 1, created_at: 1 },
  counts: { likes: 0, favorites: 0, comments: 0, views: 0 },
  reaction: { liked: false, favorited: false },
}
const InteractionRailStub = defineComponent({
  name: 'InteractionRail',
  props: { card: Object, following: Boolean },
  emits: ['followed', 'comments'],
  template: '<button class="follow-test" @click="$emit(\'followed\', true)">{{ following ? "已关注" : "关注" }}</button>',
})
let pinia: ReturnType<typeof createPinia>

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setUser(viewer)
  vi.mocked(api).mockReset()
})

it('keeps a successful follow when an earlier author read resolves with stale false', async () => {
  let finishProfile!: (value: unknown) => void
  let profileSignal: AbortSignal | undefined
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (path === '/users/8/profile') {
      profileSignal = options?.signal ?? undefined
      // Deliberately ignore abort so the component must reject a late stale response.
      return new Promise(resolve => { finishProfile = resolve })
    }
    if (path.startsWith('/recommendations?')) return { items: [card], has_more: false } as never
    throw new Error('Unexpected API path: ' + path)
  })
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', name: 'feed', component: FeedView },
    { path: '/users/:id', component: { template: '<div />' } },
  ] })
  await router.push('/')
  await router.isReady()
  const wrapper = mount(FeedView, { global: {
    plugins: [pinia, router],
    stubs: { VideoPlayer: true, CommentsPanel: true, InteractionRail: InteractionRailStub },
  } })
  await flushPromises()
  expect(profileSignal).toBeDefined()
  expect(wrapper.find('.follow-test').text()).toBe('关注')

  await wrapper.find('.follow-test').trigger('click')
  expect(profileSignal?.aborted).toBe(true)
  expect(wrapper.find('.follow-test').text()).toBe('已关注')
  finishProfile({ is_following: false })
  await flushPromises()
  expect(wrapper.find('.follow-test').text()).toBe('已关注')
  wrapper.unmount()
})
