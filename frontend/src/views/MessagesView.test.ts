import { beforeEach, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { api, ApiError } from '../api'
import { useActivityStore } from '../stores/activity'
import { useAuthStore } from '../stores/auth'
import MessagesView from './MessagesView.vue'
import type { DirectMessage } from '../types'

vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))
const replace = vi.fn()
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ push: vi.fn(), replace }) }))
const route = reactive({ params: { id: '8' } })
let pinia: ReturnType<typeof createPinia>
const receipt: DirectMessage = { id: 42, sender_id: 7, recipient_id: 8, body: '你好，分享一段新灵感。', created_at: 1, read: false }
beforeEach(() => {
  pinia = createPinia(); setActivePinia(pinia)
  useAuthStore().setUser({ id: 7, username: 'owner', display_name: '本人', bio: '', role: 'user', created_at: 1 })
  route.params.id = '8'; vi.mocked(api).mockReset(); replace.mockReset()
})
function response(path: string): unknown {
  if (path.endsWith('/profile')) return { user: { id: Number(path.split('/')[2]), username: 'peer', display_name: '对方', bio: '', role: 'user', created_at: 1 } }
  if (path.includes('conversations')) return { items: [], has_more: false, total_unread: 0 }
  return { items: [], has_more: false, next_before_id: 0 }
}
const render = () => mount(MessagesView, { global: { plugins: [pinia], stubs: { RouterLink: true } } })

it('returns to contacts on account switch without opening the previous peer for the new user', async () => {
  vi.mocked(api).mockImplementation(async path => response(path) as never)
  const wrapper = render(); await flushPromises()
  await wrapper.get('textarea').setValue('上一账号草稿')
  vi.mocked(api).mockClear()
  const auth = useAuthStore()
  auth.setUser({ ...auth.user!, id: 12 })
  await flushPromises()
  useActivityStore().messageVersion++; await flushPromises()
  expect(replace).toHaveBeenCalledWith('/messages')
  expect(vi.mocked(api).mock.calls.some(([path]) => path.startsWith('/users/8/'))).toBe(false)
  expect(wrapper.get('textarea').element.value).toBe('')
  wrapper.unmount()
})

it('does not mistake a send receipt for the GET overlap after missing 35 live messages', async () => {
  const missed = Array.from({ length: 35 }, (_, i) => ({ ...receipt, sender_id: 8, recipient_id: 7, id: 100 + i * 11, body: '消息' + i }))
  const sent = { ...receipt, id: 900, body: '新回执' }
  let history = [receipt]
  vi.mocked(api).mockImplementation(async path => {
    if (path.endsWith('/messages')) return sent as never
    if (!path.includes('/messages?')) return response(path) as never
    const before = Number(path.split('before_id=')[1]) || Infinity
    const rows = history.filter(row => row.id < before).reverse()
    return { items: rows.slice(0, 30), has_more: rows.length > 30, next_before_id: rows[29]?.id } as never
  })
  const wrapper = render(); await flushPromises()
  history = [receipt, ...missed, sent]
  await wrapper.get('textarea').setValue(sent.body); await wrapper.get('form').trigger('submit'); await flushPromises()
  useActivityStore().messageVersion++; await flushPromises()
  await wrapper.get('.older-messages').trigger('click'); await flushPromises()
  expect(wrapper.findAll('.message-bubble').map(row => row.text())).toEqual(history.map(item => item.body))
  wrapper.unmount()
})

it('keeps a newer send receipt when an older initial snapshot arrives later', async () => {
  let finish!: (page: unknown) => void
  vi.mocked(api).mockImplementation(async path => {
    if (path.endsWith('/messages')) return receipt as never
    if (path.includes('/messages?')) return new Promise(resolve => { finish = resolve })
    return response(path) as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('textarea').setValue(receipt.body); await wrapper.get('form').trigger('submit'); await flushPromises()
  finish({ items: [{ ...receipt, id: 1, body: '先前' }], has_more: false }); await flushPromises()
  expect(wrapper.findAll('.message-bubble').map(row => row.text())).toEqual(['先前', receipt.body])
  wrapper.unmount()
})

it('finishes conversation pagination before one trailing refresh that updates older unread counts', async () => {
  const contact = (id: number, unread_count = 0) => ({ peer: { id, username: 'peer' + id }, last_message: receipt, unread_count })
  let finish!: () => void, reads = 0
  let signal: AbortSignal | null | undefined
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (!path.includes('conversations')) return response(path) as never
    reads++
    if (path.includes('cursor=')) {
      signal = options?.signal
      await new Promise<void>(resolve => { finish = resolve })
      return { items: [contact(9, 2)], has_more: false } as never
    }
    if (reads === 1) return { items: [contact(8)], has_more: true, next_cursor: '42' } as never
    return { items: [contact(8), contact(9)], has_more: false } as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('.conversation-list .load-more').trigger('click')
  for (let i = 0; i < 3; i++) { useActivityStore().messageVersion++; await flushPromises() }
  expect(signal?.aborted).toBe(false)
  expect(reads).toBe(2)
  finish(); await flushPromises()
  expect(reads).toBe(3)
  expect(wrapper.findAll('.conversation-item')).toHaveLength(2)
  expect(wrapper.find('.badge').exists()).toBe(false)
  wrapper.unmount()
})

it('retries the failed history cursor even after a realtime refresh', async () => {
  const history: string[] = []
  vi.mocked(api).mockImplementation(async path => {
    if (path.includes('before_id=')) {
      history.push(path)
      if (history.length === 1) throw new ApiError('历史加载失败', 500)
      return { items: [{ ...receipt, id: 41 }], has_more: false } as never
    }
    if (path.includes('/messages?')) return { items: [receipt], has_more: true, next_before_id: 42 } as never
    return response(path) as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('.older-messages').trigger('click'); await flushPromises()
  useActivityStore().messageVersion++
  await flushPromises()
  expect(wrapper.get('[role="alert"]').text()).toContain('历史加载失败')
  await wrapper.get('.message-history .button').trigger('click'); await flushPromises()
  expect(history).toEqual(Array(2).fill('/users/8/messages?limit=30&before_id=42'))
  expect(wrapper.findAll('.message-bubble')).toHaveLength(2)
  expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  wrapper.unmount()
})

it('finishes older pages before merging a burst of realtime updates once', async () => {
  let finish!: () => void, reads = 0
  let signal: AbortSignal | null | undefined
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (path.includes('before_id=')) {
      signal = options?.signal
      await new Promise<void>(resolve => { finish = resolve })
      return { items: [{ ...receipt, id: 41, body: '早' }], has_more: false } as never
    }
    if (path.includes('/messages?')) {
      const items = ++reads === 1 ? [receipt] : [{ ...receipt, id: 43, body: '晚' }, receipt]
      return { items, has_more: true, next_before_id: 42 } as never
    }
    return response(path) as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('.older-messages').trigger('click')
  for (let i = 0; i < 3; i++) { useActivityStore().messageVersion++; await flushPromises() }
  expect(signal?.aborted).toBe(false)
  expect(reads).toBe(1)
  finish(); await flushPromises()
  expect(reads).toBe(2)
  expect(wrapper.findAll('.message-bubble').map(row => row.text())).toEqual(['早', receipt.body, '晚'])
  expect(wrapper.find('.older-messages').exists()).toBe(false)
  wrapper.unmount()
})

it('does not cancel an in-flight peer profile on realtime reconnect', async () => {
  let resolveProfile!: () => void
  let signal: AbortSignal | undefined
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (path.endsWith('/profile')) {
      signal = options?.signal ?? undefined
      await new Promise<void>(resolve => { resolveProfile = resolve })
    }
    return response(path) as never
  })
  const wrapper = render()
  useActivityStore().messageVersion++
  await flushPromises()
  expect(signal?.aborted).toBe(false)
  resolveProfile()
  await flushPromises()
  expect(wrapper.get('#message-draft').attributes('disabled')).toBeUndefined()
  expect(vi.mocked(api).mock.calls.filter(([path]) => path.includes('/messages?'))).toHaveLength(1)
  wrapper.unmount()
})

it('retries an uncertain send with the original request identity and inserts the receipt once', async () => {
  let attempts = 0
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (path === '/users/8/messages' && options?.method === 'POST') {
      if (++attempts === 1) throw new ApiError('网络连接失败，请重试。', 0)
      return receipt as never
    }
    return response(path) as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.find('#message-draft').setValue(receipt.body)
  await wrapper.find('form').trigger('submit'); await flushPromises()
  expect((wrapper.find('#message-draft').element as HTMLTextAreaElement).value).toBe(receipt.body)
  await wrapper.find('form').trigger('submit'); await flushPromises()
  const sends = vi.mocked(api).mock.calls.filter(([path, options]) => path === '/users/8/messages' && options?.method === 'POST')
  expect(sends).toHaveLength(2)
  expect(sends[0]![1]?.body).toEqual(sends[1]![1]?.body)
  expect(wrapper.findAll('.message-bubble')).toHaveLength(1)
  expect((wrapper.find('#message-draft').element as HTMLTextAreaElement).value).toBe('')
  wrapper.unmount()
})

it('does not mark messages in a non-visible container as read', async () => {
  vi.mocked(api).mockImplementation(async path => path.includes('/messages?')
    ? { items: [{ ...receipt, sender_id: 8, recipient_id: 7 }], has_more: false } as never
    : response(path) as never)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const wrapper = render()
  try {
    await flushPromises()
    const history = wrapper.get('.message-history')
    const row = wrapper.get('[data-received]')
    await vi.advanceTimersByTimeAsync(200)
    const reads = () => vi.mocked(api).mock.calls.filter(([path]) => path.endsWith('/read'))
    expect(reads()).toHaveLength(0)
    Object.defineProperty(history.element, 'clientHeight', { value: 180 })
    history.element.getBoundingClientRect = () => new DOMRect(0, 0, 300, 180)
    row.element.getBoundingClientRect = () => new DOMRect(0, 190, 300, 40)
    await history.trigger('scroll')
    await vi.advanceTimersByTimeAsync(200)
    expect(reads()).toHaveLength(0)
    row.element.getBoundingClientRect = () => new DOMRect(0, 100, 300, 40)
    await history.trigger('scroll')
    await vi.advanceTimersByTimeAsync(200)
    expect(reads()).toEqual([['/users/8/messages/read', { method: 'POST', body: { through_id: receipt.id } }]])
  } finally {
    wrapper.unmount()
    vi.useRealTimers()
  }
})

it('a previous peer send cannot clear the next conversation draft', async () => {
  let finish!: (value: unknown) => void
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (path === '/users/8/messages' && options?.method === 'POST') return new Promise(yes => { finish = yes })
    return response(path) as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.find('#message-draft').setValue(receipt.body)
  await wrapper.find('form').trigger('submit')
  route.params.id = '9'; await flushPromises()
  expect(wrapper.find('#message-draft').attributes('disabled')).toBeUndefined()
  await wrapper.find('#message-draft').setValue('这是给新对方的草稿')
  finish(receipt); await flushPromises()
  expect((wrapper.find('#message-draft').element as HTMLTextAreaElement).value).toBe('这是给新对方的草稿')
  expect(wrapper.find('.message-bubble').exists()).toBe(false)
  wrapper.unmount()
})

it('explains mutual-follow requirements on a forbidden send without discarding the draft', async () => {
  vi.mocked(api).mockImplementation(async (path, options) => {
    if (path.endsWith('/messages') && options?.method === 'POST') throw new ApiError('无权执行此操作', 403)
    return response(path) as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.find('#message-draft').setValue('这条消息尚不能发送')
  await wrapper.find('form').trigger('submit'); await flushPromises()
  expect(wrapper.text()).toContain('双方互相关注后才能发送私信')
  expect((wrapper.find('#message-draft').element as HTMLTextAreaElement).value).toBe('这条消息尚不能发送')
  wrapper.unmount()
})
