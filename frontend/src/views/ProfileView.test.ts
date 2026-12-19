import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
import ProfileView from './ProfileView.vue'
import type { User, UserProfile } from '../types'

vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ push: vi.fn() }) }))
const route = reactive({ params: { id: '8' } })
const user: User = { id: 7, username: 'owner', display_name: '本人', bio: '', role: 'user', created_at: 1 }
const profile = (id: number): UserProfile => ({ user: { ...user, id, username: 'author' + id, display_name: '作者' + id }, follower_count: 0, following_count: 0, published_count: 0, is_following: false })
let pinia: ReturnType<typeof createPinia>
beforeEach(() => { pinia = createPinia(); setActivePinia(pinia); useAuthStore().setUser(user); route.params.id = '8'; vi.mocked(api).mockReset() })
afterEach(() => vi.restoreAllMocks())
const render = () => mount(ProfileView, { global: { plugins: [pinia], stubs: { RouterLink: true, VideoCard: true } } })

it('retries a failed follow with the same intent instead of loading the next works page', async () => {
  let writes = 0
  vi.mocked(api).mockImplementation(async path => {
    if (path.endsWith('/profile')) return profile(8) as never
    if (path.endsWith('/follow') && ++writes === 1) throw new Error('关注失败')
    return { items: [], has_more: true, next_cursor: 'abc' } as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('.profile-actions .primary').trigger('click'); await flushPromises()
  await wrapper.get('.error-panel button').trigger('click'); await flushPromises()
  expect(vi.mocked(api).mock.calls.slice(-2)).toEqual(Array(2).fill(['/users/8/follow', { method: 'PUT', body: { active: true } }]))
  expect(wrapper.text()).toContain('已关注 · 取消')
  wrapper.unmount()
})

it('a late profile response cannot overwrite the next selected creator', async () => {
  const reads: Array<{ path: string; resolve: (value: unknown) => void }> = []
  vi.mocked(api).mockImplementation((path) => new Promise(yes => reads.push({ path, resolve: yes })))
  const wrapper = render()
  route.params.id = '9'; await flushPromises()
  reads[1]!.resolve(profile(9)); await flushPromises()
  reads[2]!.resolve({ items: [], has_more: false }); await flushPromises()
  reads[0]!.resolve(profile(8)); await flushPromises()
  expect(wrapper.text()).toContain('作者9'); expect(wrapper.text()).not.toContain('作者8')
  wrapper.unmount()
})

it('a follow receipt from an earlier session cannot alter the same account after relogin', async () => {
  let finish!: (value: unknown) => void
  vi.mocked(api).mockImplementation(async path => {
    if (path.endsWith('/profile')) return profile(8) as never
    if (path.endsWith('/follow')) return new Promise(yes => { finish = yes })
    return { items: [], has_more: false } as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.findAll('button').find(button => button.text() === '＋ 关注')!.trigger('click')
  const auth = useAuthStore(); auth.setUser(null); auth.setUser(user); await flushPromises()
  finish({ active: true }); await flushPromises()
  expect(wrapper.findAll('button').some(button => button.text() === '＋ 关注')).toBe(true)
  expect(wrapper.text()).not.toContain('已关注 · 取消')
  wrapper.unmount()
})

it('applies a successful follow after switching to followers on the same profile', async () => {
  let finish!: (value: unknown) => void
  vi.mocked(api).mockImplementation(async path => {
    if (path.endsWith('/profile')) return profile(8) as never
    if (path.endsWith('/follow')) return new Promise(yes => { finish = yes })
    return { items: [], has_more: false } as never
  })
  const wrapper = render(); await flushPromises()
  await wrapper.get('.profile-actions .primary').trigger('click')
  await wrapper.findAll('.tab-list button')[2]!.trigger('click')
  await flushPromises()
  const before = vi.mocked(api).mock.calls.length
  finish({ active: true }); await flushPromises()
  expect(vi.mocked(api).mock.calls.length).toBe(before + 1)
  expect(wrapper.text()).toContain('已关注 · 取消')
  expect(wrapper.findAll('.profile-stats strong')[2]!.text()).toBe('1')
  wrapper.unmount()
})
