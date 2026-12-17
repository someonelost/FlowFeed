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
  reaction: { liked: false, favorited: false, following: false },
}
let pinia: ReturnType<typeof createPinia>

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setUser(viewer)
  vi.mocked(api).mockReset()
})

async function renderFeed(path = '/') {
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', name: 'feed', component: FeedView },
    { path: '/favorites', name: 'favorites', component: FeedView },
    { path: '/latest', name: 'latest', component: FeedView },
    { path: '/users/:id', component: { template: '<div />' } },
  ] })
  await router.push(path)
  await router.isReady()
  const wrapper = mount({ template: '<RouterView />' }, { global: {
    plugins: [pinia, router],
    stubs: { VideoPlayer: true, CommentsPanel: true },
  } })
  await flushPromises()
  return wrapper
}

it('keeps the last recommendation unobstructed until playback ends', async () => {
  vi.mocked(api).mockResolvedValueOnce({ items: [card], has_more: false })
  const wrapper = await renderFeed()
  try {
    const player = wrapper.getComponent({ name: 'VideoPlayer' })
    expect(wrapper.find('.end-mark').exists()).toBe(false)
    player.vm.$emit('finished', true)
    await flushPromises()
    expect(wrapper.get('.end-mark a').attributes('href')).toBe('/latest')
    player.vm.$emit('finished', false)
    await flushPromises()
    expect(wrapper.find('.end-mark').exists()).toBe(false)
  } finally { wrapper.unmount() }
})

it('excludes only the shared video from recommendation telemetry', async () => {
  const next = { ...card, video: { ...card.video, id: 77, title: '下一条推荐' } }
  vi.mocked(api).mockResolvedValueOnce(card).mockResolvedValueOnce({ items: [card, next], has_more: false })
  const wrapper = await renderFeed('/?video=11')
  try {
    const recommended = () => wrapper.get('video-player-stub').attributes('recommended')
    expect(recommended()).toBe('false')
    expect(vi.mocked(api).mock.calls[1][0]).toContain('/recommendations')
    await wrapper.get('.tools-menu button:nth-of-type(2)').trigger('click')
    expect(wrapper.get('h1').text()).toBe(next.video.title)
    expect(recommended()).toBe('true')
    await wrapper.get('.tools-menu button:first-of-type').trigger('click')
    expect(recommended()).toBe('false')
  } finally { wrapper.unmount() }
})

it('offers chronological browsing without silently recycling exhausted recommendations', async () => {
  vi.mocked(api).mockResolvedValue({ items: [], has_more: false })
  const wrapper = await renderFeed()
  expect(wrapper.get('.feed-empty').text()).toContain('近期看过')
  expect(wrapper.get('.feed-empty a').attributes('href')).toBe('/latest')
  expect(api).toHaveBeenCalledTimes(1)
  wrapper.unmount()
})

it('uses the private card state without fetching the profile for each author', async () => {
  vi.mocked(api).mockResolvedValue({ items: [{ ...card, reaction: { ...card.reaction, following: true } }], has_more: false })
  const wrapper = await renderFeed()
  expect(wrapper.find('[aria-label="取消关注作者"]').exists()).toBe(true)
  expect(api).toHaveBeenCalledTimes(1)
  wrapper.unmount()
})

it.each(['follow', 'favorite'])('keeps a late %s result when moving to the next video', async kind => {
  const items = [11, 12].map(id => ({
    ...card, video: { ...card.video, id, title: String(id) },
    counts: { ...card.counts }, reaction: { ...card.reaction, favorited: true },
  }))
  let finish!: (value: unknown) => void
  vi.mocked(api).mockResolvedValueOnce({ items, has_more: false })
    .mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  const follow = kind === 'follow'
  const wrapper = await renderFeed(follow ? '/' : '/favorites')
  try {
    await wrapper.get(follow ? '.follow-control' : '[aria-label="收藏"]').trigger('click')
    await wrapper.get('.tools-menu button:nth-of-type(2)').trigger('click')
    expect(wrapper.get('h1').text()).toBe('12')
    finish(follow ? {} : { accepted: true, command: { active: false, status: 'applied' } })
    await flushPromises()
    expect(wrapper.get('h1').text()).toBe('12')
    if (follow) expect(wrapper.get('.follow-control').text()).toBe('已关注')
    else expect(wrapper.get('.tools-menu button').attributes('disabled')).toBeDefined()
  } finally { wrapper.unmount() }
})

it('keeps follow requests and errors scoped to the original author', async () => {
  const other = { ...card, author: { ...card.author, id: 9 }, video: { ...card.video, id: 12, author_id: 9 } }
  let fail!: (error: Error) => void
  vi.mocked(api).mockResolvedValueOnce({ items: [card, other], has_more: false })
    .mockImplementationOnce(() => new Promise((_, reject) => { fail = reject }))
  const wrapper = await renderFeed()
  try {
    await wrapper.get('.follow-control').trigger('click')
    await wrapper.get('.tools-menu button:nth-of-type(2)').trigger('click')
    expect(wrapper.get('.follow-control').attributes('disabled')).toBeUndefined()
    fail(new Error('late failure'))
    await flushPromises()
    expect(wrapper.find('.rail-feedback').exists()).toBe(false)
    expect(wrapper.get('.follow-control').text()).toBe('关注')
  } finally { wrapper.unmount() }
})
