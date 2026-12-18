import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'
import { api } from '../api'
import { useAuthStore } from './auth'
import { useActivityStore } from './activity'
import type { User } from '../types'

vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))
class FakeSource {
  static CLOSED = 2
  static instances: FakeSource[] = []
  readyState = 0
  onopen: (() => void) | null = null
  onerror: (() => void) | null = null
  close = vi.fn()
  listeners = new Map<string, () => void>()
  constructor(public url: string) { FakeSource.instances.push(this) }
  addEventListener(type: string, callback: () => void): void { this.listeners.set(type, callback) }
  emit(type: string): void { this.listeners.get(type)?.() }
}
const user: User = { id: 7, username: 'owner', display_name: '本人', bio: '', role: 'user', created_at: 1 }
beforeEach(() => {
  setActivePinia(createPinia()); useAuthStore().setUser(user)
  FakeSource.instances = []; vi.stubGlobal('EventSource', FakeSource)
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  vi.mocked(api).mockReset().mockImplementation(async path => path.includes('notification') ? { unread_count: 3, through_id: 10 } as never : { unread_count: 2 } as never)
})
afterEach(() => { useActivityStore().stop(); vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.useRealTimers() })

it('uses one cookie-based stream and rereads authoritative counts rather than adding replayed events', async () => {
  const store = useActivityStore(); store.start()
  const source = FakeSource.instances[0]!
  expect(source.url).toBe('/api/v1/events')
  source.onopen?.(); source.emit('snapshot'); await flushPromises()
  expect(store.notificationsUnread).toBe(3); expect(store.messagesUnread).toBe(2)
  source.emit('notification'); source.emit('notification'); await flushPromises()
  expect(store.notificationsUnread).toBe(3)
  store.start()
  expect(source.close).not.toHaveBeenCalled()
  expect(FakeSource.instances).toHaveLength(1)
})

it('stops the old connection and ignores its late events after same-account relogin', async () => {
  const store = useActivityStore(), auth = useAuthStore(); store.start()
  const previous = FakeSource.instances[0]!
  auth.setUser(null); store.start(); auth.setUser(user); store.start()
  const version = store.notificationVersion
  previous.emit('snapshot'); await flushPromises()
  expect(store.notificationVersion).toBe(version)
  expect(api).not.toHaveBeenCalled()
})

it('coalesces live events during slow summaries into one trailing refresh', async () => {
  const reads: Array<(value: unknown) => void> = []
  vi.mocked(api).mockImplementation(() => new Promise(yes => reads.push(yes)))
  const store = useActivityStore(); store.start()
  const source = FakeSource.instances[0]!
  vi.useFakeTimers()
  source.emit('snapshot')
  for (let i = 0; i < 3; i++) {
    source.emit('notification')
    await vi.advanceTimersByTimeAsync(120)
  }
  expect(reads).toHaveLength(2)
  reads[0]!({ unread_count: 1 }); reads[1]!({ unread_count: 2 }); await flushPromises()
  expect(store.notificationsUnread).toBe(1)
  expect(reads).toHaveLength(4)
  reads[2]!({ unread_count: 4 }); reads[3]!({ unread_count: 2 }); await flushPromises()
  expect(store.notificationsUnread).toBe(4)
  expect(reads).toHaveLength(4)
})

it('late summary reads cannot restore stale unread counts after an explicit refresh', async () => {
  const reads: Array<(value: unknown) => void> = []
  vi.mocked(api).mockImplementation(() => new Promise(yes => reads.push(yes)))
  const store = useActivityStore(); store.start()
  const source = FakeSource.instances[0]!
  vi.useFakeTimers()
  source.emit('notification'); source.emit('notification')
  await vi.advanceTimersByTimeAsync(120)
  expect(reads).toHaveLength(2)
  void store.refresh()
  vi.useRealTimers()
  reads[2]!({ unread_count: 0, through_id: 10 }); reads[3]!({ unread_count: 0 }); await flushPromises()
  reads[0]!({ unread_count: 99, through_id: 10 }); reads[1]!({ unread_count: 99 }); await flushPromises()
  expect(store.notificationsUnread).toBe(0); expect(store.messagesUnread).toBe(0)
})

it('only polls while disconnected and stops the fallback when the stream opens', async () => {
  vi.useFakeTimers()
  const store = useActivityStore(); store.start()
  const source = FakeSource.instances[0]!
  source.onerror?.(); await flushPromises()
  expect(api).toHaveBeenCalledTimes(2)
  expect([store.messageVersion, store.notificationVersion]).toEqual([1, 1])
  source.onerror?.(); await flushPromises()
  expect(api).toHaveBeenCalledTimes(2)
  await vi.advanceTimersByTimeAsync(30000)
  expect(api).toHaveBeenCalledTimes(4)
  expect([store.messageVersion, store.notificationVersion]).toEqual([2, 2])
  source.onopen?.()
  await vi.advanceTimersByTimeAsync(60000)
  expect(api).toHaveBeenCalledTimes(4)
  expect([store.messageVersion, store.notificationVersion]).toEqual([2, 2])
})

it('does not create a stream for a hidden page or a guest', () => {
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  const store = useActivityStore(); store.start()
  expect(FakeSource.instances).toHaveLength(0)
  useAuthStore().setUser(null); store.start()
  expect(FakeSource.instances).toHaveLength(0)
})

it('recreates a terminally closed stream after the fallback interval', async () => {
  vi.useFakeTimers()
  const store = useActivityStore(); store.start()
  const previous = FakeSource.instances[0]!
  previous.readyState = FakeSource.CLOSED; previous.onerror?.()
  await vi.advanceTimersByTimeAsync(30000)
  expect(previous.close).toHaveBeenCalledOnce()
  expect(FakeSource.instances).toHaveLength(2)
})
