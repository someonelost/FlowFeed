import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import { useFeed } from './useFeed'
import { useAuthStore } from '../stores/auth'
import { makeCard, makeUser } from '../test/fixtures'

interface Pending { path: string; options: RequestInit; resolve: (response: Response) => void; reject: (cause: Error) => void }
const pending: Pending[] = []
let wrapper: VueWrapper | undefined
beforeEach(() => {
  pending.length = 0
  vi.stubGlobal('fetch', vi.fn((path: string, options: RequestInit) => new Promise<Response>((resolve, reject) => pending.push({ path, options, resolve, reject }))))
})
afterEach(() => { wrapper?.unmount(); vi.unstubAllGlobals() })
function respond(index: number, body: unknown, status = 200): void { pending[index]!.resolve(new Response(JSON.stringify(body), { status })) }
async function fixture(path = '/') {
  const pinia = createPinia(); setActivePinia(pinia)
  const auth = useAuthStore(); auth.setUser(makeUser(7))
  const component = { render: () => null }
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', name: 'feed', component }, { path: '/latest', name: 'latest', component }, { path: '/hot', name: 'hot', component }, { path: '/favorites', name: 'favorites', component }, { path: '/following', name: 'following', component }] })
  await router.push(path)
  let feed!: ReturnType<typeof useFeed>
  wrapper = mount(defineComponent({ setup() { feed = useFeed(); return () => h('div') } }), { global: { plugins: [pinia, router] } })
  return { feed, auth, router }
}

it('a late prior mode response cannot replace the currently selected feed', async () => {
  const { feed, router } = await fixture()
  await router.push('/hot')
  expect(pending[0]!.options.signal?.aborted).toBe(true)
  respond(1, { items: [makeCard(2)], has_more: false }); await flushPromises()
  respond(0, { items: [makeCard(1)], has_more: false }); await flushPromises()
  expect(feed.items.value.map(item => item.video.id)).toEqual([2])
  expect(feed.loading.value).toBe(false)
})
it('failed pagination retries the same cursor and appends each video once', async () => {
  const { feed } = await fixture()
  respond(0, { items: [makeCard(1)], has_more: true, next_cursor: 'next-page' }); await flushPromises()
  const first = feed.loadMore(); pending[1]!.reject(new Error('network lost')); await first
  const second = feed.retry()
  expect(pending[2]!.path).toBe(pending[1]!.path)
  respond(2, { items: [makeCard(1), makeCard(2)], has_more: false }); await second
  expect(feed.items.value.map(item => item.video.id)).toEqual([1, 2])
})
it.each(['/', '/hot'])('an expired cursor in %s refreshes the first page', async path => {
  const { feed } = await fixture(path)
  respond(0, { items: [makeCard(1)], has_more: true, next_cursor: 'expired' }); await flushPromises()
  const attempt = feed.loadMore()
  respond(1, { error: { code: 'expired_cursor' } }, 410); await attempt
  expect(feed.expired.value).toBe(true)
  await feed.loadMore()
  expect(pending).toHaveLength(2)
  const retry = feed.retry()
  expect(pending[2]!.path).toBe(pending[0]!.path)
  respond(2, { items: [makeCard(2)], has_more: false }); await retry
  expect(feed.items.value.map(item => item.video.id)).toEqual([2])
})
it('unfollowing discards loaded items and a late response from before the change', async () => {
  const { feed } = await fixture('/following')
  respond(0, { items: [makeCard(1), makeCard(2)], has_more: true, next_cursor: 'previous' }); await flushPromises()
  const inFlight = feed.loadMore()
  feed.followed(1, false)
  expect(feed.items.value).toHaveLength(0)
  expect(pending[1]!.options.signal?.aborted).toBe(true)
  respond(1, { items: [makeCard(3)], has_more: false }); await inFlight
  respond(2, { items: [makeCard(4)], has_more: false }); await flushPromises()
  expect(feed.items.value.map(item => item.video.id)).toEqual([4])
})
it('can follow the cursor of an empty filtered page', async () => {
  const { feed } = await fixture()
  respond(0, { items: [], has_more: true, next_cursor: 'filtered' }); await flushPromises()
  expect(feed.current.value).toBeUndefined()
  expect(feed.hasMore.value).toBe(true)
  const next = feed.loadMore()
  expect(pending[1]!.path).toContain('cursor=filtered')
  respond(1, { items: [makeCard(5)], has_more: false }); await next
  expect(feed.current.value?.video.id).toBe(5)
})
it('a deleted shared video remains a visible error instead of playing unrelated content', async () => {
  const { feed } = await fixture('/?video=999')
  respond(0, { error: { message: '作品已删除。' } }, 404); await flushPromises()
  expect(pending).toHaveLength(1)
  expect(feed.current.value).toBeUndefined()
  expect(feed.error.value).toContain('已删除')
})
it('a private page from an old account cannot be appended to the next account', async () => {
  const { feed, auth } = await fixture('/favorites')
  auth.setUser(makeUser(9)); await flushPromises()
  respond(1, { items: [makeCard(9)], has_more: false }); await flushPromises()
  respond(0, { items: [makeCard(7)], has_more: false }); await flushPromises()
  expect(feed.items.value.map(item => item.video.id)).toEqual([9])
})

it('removes an unfavorited card locally and ignores it in a late page', async () => {
  const { feed } = await fixture('/favorites')
  respond(0, { items: [makeCard(1), makeCard(2)], has_more: true, next_cursor: 'page-two' }); await flushPromises()
  const next = feed.loadMore()
  feed.unfavorited(1)
  expect(feed.current.value?.video.id).toBe(2)
  respond(1, { items: [makeCard(1), makeCard(3)], has_more: false }); await next
  expect(feed.items.value.map(item => item.video.id)).toEqual([2, 3])
})

it('opens latest as a public chronological feed and keeps follow state across a late page', async () => {
  const { feed } = await fixture('/latest')
  expect(pending[0]!.path).toMatch(/\/feed\?.*mode=discover/)
  const first = makeCard(1), next = makeCard(2)
  next.author = first.author
  respond(0, { items: [first], has_more: true, next_cursor: 'page-two' })
  await flushPromises()
  const loading = feed.loadMore()
  feed.followed(first.author.id, true)
  respond(1, { items: [next], has_more: false })
  await loading
  expect(feed.items.value.map(item => item.reaction.following)).toEqual([true, true])
})

it('jumping to a gallery preview prefetches once and preserves the selected video', async () => {
  const { feed } = await fixture()
  respond(0, { items: [1, 2, 3, 4].map(id => makeCard(id)), has_more: true, next_cursor: 'next' })
  await flushPromises()
  feed.select(2)
  expect(feed.current.value?.video.id).toBe(3)
  expect(pending[1]!.path).toContain('cursor=next')
  feed.select(3)
  feed.select(-1)
  expect(pending).toHaveLength(2)
  respond(1, { items: [makeCard(4), makeCard(5)], has_more: false })
  await flushPromises()
  expect(feed.current.value?.video.id).toBe(4)
  await feed.advance(1)
  expect(feed.current.value?.video.id).toBe(5)
})
