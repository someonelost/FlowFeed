import { beforeEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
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
