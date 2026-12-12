import { beforeEach, expect, it, vi } from 'vitest'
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
let pinia: ReturnType<typeof createPinia>

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setUser(viewer)
  vi.mocked(api).mockReset()
})

it('uses the private card state without fetching the profile for each author', async () => {
  vi.mocked(api).mockResolvedValue({ items: [{ ...card, reaction: { ...card.reaction, following: true } }], has_more: false })
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', name: 'feed', component: FeedView },
    { path: '/users/:id', component: { template: '<div />' } },
  ] })
  await router.push('/')
  await router.isReady()
  const wrapper = mount(FeedView, { global: {
    plugins: [pinia, router],
    stubs: { VideoPlayer: true, CommentsPanel: true },
  } })
  await flushPromises()
  expect(wrapper.find('[aria-label="取消关注作者"]').exists()).toBe(true)
  expect(api).toHaveBeenCalledTimes(1)
  wrapper.unmount()
})
