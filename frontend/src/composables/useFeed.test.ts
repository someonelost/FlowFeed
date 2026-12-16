import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import { useInteractionStore } from './useReactions'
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

it('revalidates the current work and restores its playback position for the same history entry', async () => {
  const { feed } = await fixture()
  respond(0, { items: [makeCard(1), makeCard(2)], has_more: false })
  await flushPromises()
  const previous = history.state
  history.replaceState({ position: 7 }, '')
  try {
    feed.select(1)
    feed.save(12.5, 7)
    const restore = feed.reset(true)
    expect(pending[1]!.path).toBe('/api/v1/videos/2/card')
    const fresh = makeCard(2)
    fresh.counts.comments = 3
    respond(1, fresh)
    await restore
    expect(feed.index.value).toBe(1)
    expect(feed.current.value?.counts.comments).toBe(3)
    expect(feed.resume.value).toBe(12.5)
    feed.select(0)
    expect(feed.resume.value).toBe(0)
  } finally { history.replaceState(previous, '') }
})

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
  useInteractionStore().feedChange = { author: 1, following: false }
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

it('waits for a pending prefetch at the last card without skipping or refetching', async () => {
  const { feed } = await fixture()
  respond(0, { items: [1, 2, 3, 4].map(id => makeCard(id)), has_more: true, next_cursor: 'two' })
  await flushPromises()
  feed.select(2)
  await feed.advance(1)
  const move = feed.advance(1)
  await flushPromises()
  respond(1, { items: [makeCard(5), makeCard(6)], has_more: false })
  await move
  expect(feed.current.value?.video.id).toBe(5)
  expect(pending).toHaveLength(2)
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

it('keeps deleted works out of favorites when an older confirmation arrives', async () => {
  const { feed } = await fixture('/favorites')
  const card = makeCard(2)
  card.reaction.favorited = true
  respond(0, { items: [card, makeCard(1)], has_more: false })
  await flushPromises()
  const store = useInteractionStore()
  store.feedChange = { deleted: 2 }
  store.favoriteChange = { card, confirmed: true }
  expect(feed.items.value.map(item => item.video.id)).toEqual([1])
})

it('removes an unfavorited card locally and ignores it in a late page', async () => {
  const { feed } = await fixture('/favorites')
  respond(0, { items: [makeCard(1), makeCard(2)], has_more: true, next_cursor: 'page-two' }); await flushPromises()
  const next = feed.loadMore()
  useInteractionStore().favoriteChange = { card: makeCard(1), confirmed: true }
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
  useInteractionStore().feedChange = { author: first.author.id, following: true }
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

it('restores a superseded removal after polling ends without moving the current work', async () => {
  const { feed } = await fixture('/favorites')
  const first = makeCard(3); first.reaction.favorited = true
  respond(0, { items: [first, makeCard(2), makeCard(1)], has_more: false }); await flushPromises()
  vi.useFakeTimers()
  try {
    const operation = useInteractionStore().submit(feed.current.value!, 'favorite')
    feed.select(1)
    respond(1, { accepted: true, command: { id: 'cmd', status: 'pending', active: false } }); await flushPromises()
    for (const delay of [600, 1500, 3500]) {
      await vi.advanceTimersByTimeAsync(delay)
      respond(pending.length - 1, { id: 'cmd', status: 'pending', active: false }); await flushPromises()
    }
    await operation
    expect(feed.items.value.map(c => c.video.id)).toEqual([2, 1])
    document.dispatchEvent(new Event('visibilitychange'))
    expect(pending[5]!.path).toContain('/reaction-commands/cmd')
    respond(5, { id: 'cmd', status: 'superseded', active: false }); await flushPromises()
    respond(6, first); await flushPromises()
    expect(feed.items.value.map(c => c.video.id)).toEqual([3, 2, 1])
    expect(feed.current.value?.video.id).toBe(2)
  } finally { vi.useRealTimers() }
})

it('does not replay the shared work after the history window slides past it', async () => {
  const { feed } = await fixture('/?video=999')
  respond(0, makeCard(999)); await flushPromises()
  for (let page = 0; page < 83; page++) {
    respond(page + 1, { items: Array.from({ length: 12 }, (_, i) => makeCard(page * 12 + i + 1)), has_more: true, next_cursor: String(page + 1) })
    await flushPromises()
    feed.select(feed.items.value.length - 1)
  }
  expect(feed.items.value.length).toBeLessThanOrEqual(200)
  respond(84, { items: [makeCard(999), makeCard(1000)], has_more: false }); await flushPromises()
  expect(feed.items.value.some(c => c.video.id === 999)).toBe(false)
  expect(feed.items.value.at(-1)?.video.id).toBe(1000)
})

it('rejects an incomplete following flag before merging the page', async () => {
  const { feed } = await fixture()
  const card = makeCard()
  respond(0, { items: [{ ...card, reaction: { liked: false, favorited: false } }], has_more: false })
  await flushPromises()
  expect(feed.items.value).toHaveLength(0)
  expect(feed.error.value).toBeTruthy()
})

it('restores a confirmed favorite even if the list was refreshed while the command was pending', async () => {
  const { feed } = await fixture('/favorites')
  const first = makeCard(3)
  first.reaction.favorited = true
  respond(0, { items: [first], has_more: false })
  await flushPromises()
  vi.useFakeTimers()
  try {
    const op = useInteractionStore().submit(feed.current.value!, 'favorite')
    respond(1, { accepted: true, command: { id: 'pending', status: 'pending', active: false } })
    await flushPromises()
    const refresh = feed.reset()
    respond(2, { items: [], has_more: false })
    await refresh
    await vi.advanceTimersByTimeAsync(600)
    respond(3, { id: 'pending', status: 'superseded', active: false })
    await flushPromises()
    respond(4, first)
    await op
    expect(feed.current.value?.video.id).toBe(3)
  } finally { vi.useRealTimers() }
})

it.each(['/favorites', '/following'])('keeps unrelated shared works out of %s', async path => {
  const { feed } = await fixture(path + '?video=42')
  expect(pending[0]!.path).not.toContain('/videos/42/card')
  respond(0, { items: [], has_more: false })
  await flushPromises()
  expect(feed.items.value).toHaveLength(0)
})

it('does not play a shared card when the response belongs to a different work', async () => {
  const { feed } = await fixture('/?video=42')
  respond(0, makeCard(41))
  await flushPromises()
  expect(feed.current.value).toBeUndefined()
  expect(feed.error.value).toBeTruthy()
})

it('rechecks a missing favorite on re-entry without skipping ahead of the cursor', async () => {
  const { feed, router } = await fixture()
  const card = makeCard(1)
  card.reaction.favorited = true
  respond(0, { items: [card], has_more: false })
  await flushPromises()
  const op = useInteractionStore().submit(feed.current.value!, 'favorite')
  respond(1, { accepted: true, command: { id: 'check', status: 'superseded', active: false } })
  await flushPromises()
  pending[2]!.reject(new Error('offline'))
  await op
  await router.push('/favorites')
  respond(3, { items: [makeCard(3)], has_more: true, next_cursor: 'older' })
  await flushPromises()
  expect(pending[4]!.path).toContain('/reaction-commands/check')
  respond(4, { id: 'check', status: 'superseded' })
  await flushPromises()
  respond(5, card)
  await flushPromises()
  expect(feed.items.value.map(item => item.video.id)).toEqual([3])
  const next = feed.loadMore()
  respond(6, { items: [makeCard(2), card], has_more: false })
  await next
  expect(feed.items.value.map(item => item.video.id)).toEqual([3, 2, 1])
  expect(feed.current.value?.video.id).toBe(3)
})

it('does not advance past a malformed page cursor', async () => {
  const { feed } = await fixture('/latest')
  respond(0, { items: [makeCard(2)], has_more: true, next_cursor: 77 })
  await flushPromises()
  expect(feed.error.value).toBeTruthy()
  expect(feed.items.value).toHaveLength(0)
  const retry = feed.retry()
  expect(pending[1]!.path).toBe(pending[0]!.path)
  respond(1, { items: [makeCard(2)], has_more: false })
  await retry
  expect(feed.current.value?.video.id).toBe(2)
})

it('restores the current author relationship on all retained works', async () => {
  const { feed } = await fixture('/latest')
  respond(0, { items: [makeCard(3), makeCard(2), makeCard(1, 10)], has_more: false })
  await flushPromises()
  const previous = history.state
  history.replaceState({ position: 8 }, '')
  try {
    feed.save(3, 8)
    const restore = feed.reset(true)
    const fresh = makeCard(3)
    fresh.reaction.following = true
    respond(1, fresh)
    await restore
    expect(feed.items.value.map(item => item.reaction.following)).toEqual([true, true, false])
  } finally { history.replaceState(previous, '') }
})

it('drops confirmed deletions on both sides of a saved work and preserves playback', async () => {
  const { feed } = await fixture('/latest')
  respond(0, { items: [4, 3, 2, 1].map(id => makeCard(id)), has_more: false })
  await flushPromises()
  const previous = history.state
  history.replaceState({ position: 9 }, '')
  try {
    feed.select(1)
    feed.save(8, 9)
    const store = useInteractionStore()
    store.feedChange = { deleted: 4 }
    const restore = feed.reset(true)
    store.feedChange = { deleted: 2 }
    respond(1, makeCard(3))
    await restore
    expect(feed.items.value.map(item => item.video.id)).toEqual([3, 1])
    expect(feed.current.value?.video.id).toBe(3)
    expect(feed.resume.value).toBe(8)
    expect(feed.index.value).toBe(0)
  } finally { history.replaceState(previous, '') }
})
