import { beforeEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
import { useActivityStore } from '../stores/activity'
import NotificationsView from './NotificationsView.vue'
import type { Notification } from '../types'

vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
const notification: Notification = { id: 10, user_id: 7, actor_id: 8, video_id: 42, kind: 'like', read: false, created_at: 1, actor: { id: 8, username: 'author', display_name: '创作者' } }
let pinia: ReturnType<typeof createPinia>
beforeEach(() => {
  pinia = createPinia(); setActivePinia(pinia)
  useAuthStore().setUser({ id: 7, username: 'owner', display_name: '本人', bio: '', role: 'user', created_at: 1 })
  vi.mocked(api).mockReset()
})
const page = (read: boolean) => ({ items: [{ ...notification, read }], through_id: 10, unread_count: read ? 0 : 1, has_more: false, next_before_id: 0 })
const render = () => mount(NotificationsView, { global: { plugins: [pinia], stubs: { RouterLink: true } } })

it('retries a failed refresh from the head even if older pages are available', async () => {
  const paths: string[] = []
  vi.mocked(api).mockImplementation(async path => {
    paths.push(path)
    if (paths.length === 2) throw new Error('刷新失败')
    return { ...page(false), has_more: true, next_before_id: 10 } as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('.page-heading button').trigger('click'); await flushPromises()
  await wrapper.findAll('button').find(button => button.text() === '重试')!.trigger('click'); await flushPromises()
  expect(paths[2]).toBe(paths[1])
  wrapper.unmount()
})

it('retries the original mark-all fence after new notifications arrive', async () => {
  let latest = 10
  const writes: unknown[] = []
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (path.endsWith('/read')) {
      writes.push(options?.body)
      if (writes.length === 1) throw new Error('标记失败')
      return {} as never
    }
    return { ...page(false), through_id: latest, items: [{ ...notification, id: latest }] } as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.findAll('button').find(button => button.text() === '全部标为已读')!.trigger('click'); await flushPromises()
  latest = 20; useActivityStore().notificationVersion++; await flushPromises()
  await wrapper.findAll('button').find(button => button.text().includes('重试'))!.trigger('click'); await flushPromises()
  expect(writes).toEqual([{ through_id: 10 }, { through_id: 10 }])
  expect(wrapper.find('.is-unread').exists()).toBe(true)
  wrapper.unmount()
})

it('retries history at the same cursor and never extends the read fence to unseen notifications', async () => {
  const history: string[] = []
  vi.mocked(api).mockImplementation(async path => {
    if (path.includes('before_id=')) {
      history.push(path)
      if (history.length === 1) throw new Error('历史页失败')
      return { ...page(false), through_id: 50, items: [{ ...notification, id: 9 }] } as never
    }
    return { ...page(false), has_more: true, next_before_id: 10 } as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('.load-more').trigger('click'); await flushPromises()
  await wrapper.findAll('button').find(button => button.text() === '重试')!.trigger('click'); await flushPromises()
  expect(history).toEqual(Array(2).fill('/me/notification-center?limit=20&before_id=10'))
  await wrapper.findAll('button').find(button => button.text() === '全部标为已读')!.trigger('click'); await flushPromises()
  expect(api).toHaveBeenCalledWith('/me/notification-center/read', { method: 'POST', body: { through_id: 10 } })
  wrapper.unmount()
})

it('explicitly resets history beyond one refresh window and resumes at the new boundary', async () => {
  const notices = Array.from({ length: 60 }, (_, i) => ({ ...notification, id: 200 - i }))
  vi.mocked(api).mockImplementation(async path => {
    const query = new URLSearchParams(path.split('?')[1])
    const before = Number(query.get('before_id')) || Infinity
    const items = notices.filter(row => row.id < before).slice(0, Number(query.get('limit')))
    return { items, has_more: items.at(-1)?.id !== 141, next_before_id: items.at(-1)?.id, through_id: 200, unread_count: 60 } as never
  })
  const wrapper = render(); await flushPromises()
  for (let i = 0; i < 2; i++) { await wrapper.get('.load-more').trigger('click'); await flushPromises() }
  expect(wrapper.findAll('.notification-row')).toHaveLength(60)
  useActivityStore().notificationVersion++; await flushPromises()
  expect(wrapper.findAll('.notification-row')).toHaveLength(50)
  expect(wrapper.text()).toContain('较早的通知请重新加载')
  await wrapper.get('.load-more').trigger('click'); await flushPromises()
  expect(wrapper.findAll('.notification-row')).toHaveLength(60)
  expect(wrapper.text()).not.toContain('较早的通知请重新加载')
  wrapper.unmount()
})

it('coalesces live updates during pagination and rechecks the older rows for remote reads', async () => {
  const notices = Array.from({ length: 23 }, (_, i) => ({ ...notification, id: 200 - i }))
  let finish!: () => void, reads = 0
  let signal: AbortSignal | null | undefined
  vi.mocked(api).mockImplementation(async (path, options) => {
    reads++
    const query = new URLSearchParams(path.split('?')[1])
    if (query.has('before_id')) {
      signal = options?.signal
      await new Promise<void>(resolve => { finish = resolve })
      return { ...page(false), items: notices.slice(20), through_id: 201 } as never
    }
    const limit = Number(query.get('limit'))
    const items = notices.slice(0, limit).map(item => ({ ...item, read: reads > 2 }))
    return { items, has_more: limit < notices.length, next_before_id: items.at(-1)?.id, through_id: 200, unread_count: reads > 2 ? 0 : 23 } as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('.load-more').trigger('click')
  for (let i = 0; i < 3; i++) { useActivityStore().notificationVersion++; await flushPromises() }
  expect(signal?.aborted).toBe(false)
  expect(reads).toBe(2)
  finish(); await flushPromises()
  expect(reads).toBe(3)
  expect(wrapper.findAll('.notification-row')).toHaveLength(23)
  expect(wrapper.find('.is-unread').exists()).toBe(false)
  wrapper.unmount()
})

it('a list fetched before mark-read cannot restore unread rows afterward', async () => {
  const reads: Array<(value: unknown) => void> = []
  let write!: (value: unknown) => void
  vi.mocked(api).mockImplementation(async path => {
    if (path.startsWith('/me/notification-center?')) return new Promise(yes => reads.push(yes))
    if (path.endsWith('/read')) return new Promise(yes => { write = yes })
    return path.includes('summary') ? { unread_count: 0, through_id: 10 } as never : { items: [], total_unread: 0 } as never
  })
  const wrapper = render(); reads[0]!(page(false)); await flushPromises()
  await wrapper.findAll('button').find(button => button.text() === '刷新')!.trigger('click')
  await wrapper.findAll('button').find(button => button.text() === '全部标为已读')!.trigger('click')
  write({ ok: true }); await flushPromises()
  reads[2]!(page(true)); await flushPromises()
  reads[1]!(page(false)); await flushPromises()
  expect(wrapper.find('.notification-row.is-unread').exists()).toBe(false)
  expect(wrapper.find('.heading-count').exists()).toBe(false)
  wrapper.unmount()
})

it('clears private rows at account change and ignores the old response', async () => {
  const reads: Array<(value: unknown) => void> = []
  vi.mocked(api).mockImplementation(() => new Promise(yes => reads.push(yes)))
  const wrapper = render()
  useAuthStore().setUser(null); await flushPromises()
  reads[0]!(page(false)); await flushPromises()
  expect(wrapper.find('.notification-row').exists()).toBe(false)
  expect(wrapper.text()).not.toContain('创作者')
  wrapper.unmount()
})
