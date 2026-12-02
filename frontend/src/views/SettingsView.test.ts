import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { api, ApiError } from '../api'
import { useAuthStore } from '../stores/auth'
import SettingsView from './SettingsView.vue'
import type { User } from '../types'

vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))
const user: User = { id: 7, username: 'owner', display_name: '本人', bio: '', role: 'user', created_at: 1 }
let pinia: ReturnType<typeof createPinia>
beforeEach(() => {
  pinia = createPinia(); setActivePinia(pinia); useAuthStore().setUser(user)
  vi.mocked(api).mockReset().mockImplementation(async () => ({ items: [] }) as never)
})
afterEach(() => vi.restoreAllMocks())
const render = () => mount(SettingsView, { global: { plugins: [pinia], stubs: { RouterLink: true } } })
async function passwords(wrapper: ReturnType<typeof render>): Promise<void> {
  const fields = wrapper.findAll('input[type="password"]')
  await fields[0]!.setValue('OldPassword2026!')
  await fields[1]!.setValue('中文密码')
  await fields[2]!.setValue('中文密码')
}

it('accepts a valid four-Chinese-character password and applies revocation after leaving the page', async () => {
  let finish!: (value: unknown) => void
  vi.mocked(api).mockImplementation(async path => path === '/me/password' ? new Promise(yes => { finish = yes }) : { items: [] } as never)
  const wrapper = render(); await flushPromises(); await passwords(wrapper)
  await wrapper.findAll('form')[1]!.trigger('submit')
  expect(api).toHaveBeenCalledWith('/me/password', expect.objectContaining({ body: { old_password: 'OldPassword2026!', new_password: '中文密码' } }))
  wrapper.unmount(); finish({ ok: true }); await flushPromises()
  expect(useAuthStore().user).toBeNull()
})

it('a late password success cannot sign out a later login of the same user', async () => {
  let finish!: (value: unknown) => void
  vi.mocked(api).mockImplementation(async path => path === '/me/password' ? new Promise(yes => { finish = yes }) : { items: [] } as never)
  const wrapper = render(); await flushPromises(); await passwords(wrapper)
  await wrapper.findAll('form')[1]!.trigger('submit')
  const auth = useAuthStore(); auth.setUser(null); auth.setUser(user)
  finish({ ok: true }); await flushPromises()
  expect(auth.user?.id).toBe(7)
  wrapper.unmount()
})

it('a wrong current password preserves the authenticated user and reports the Chinese error', async () => {
  vi.mocked(api).mockImplementation(async path => {
    if (path === '/me/password') throw new ApiError('当前密码不正确，请重新输入。', 400, 'current_password_invalid')
    return { items: [] } as never
  })
  const wrapper = render(); await flushPromises(); await passwords(wrapper)
  await wrapper.findAll('form')[1]!.trigger('submit'); await flushPromises()
  expect(wrapper.text()).toContain('当前密码不正确，请重新输入。')
  expect(useAuthStore().user?.id).toBe(7)
  expect(wrapper.findAll('input[type="password"]').every(input => (input.element as HTMLInputElement).value === '')).toBe(true)
  wrapper.unmount()
})

it('blocks overlapping refresh and revocation while a session read is pending', async () => {
  const reads: Array<(value: unknown) => void> = []
  vi.mocked(api).mockImplementation(async path => {
    if (path === '/me/sessions') return new Promise(yes => reads.push(yes))
    return { ok: true } as never
  })
  const wrapper = render()
  reads[0]!({ items: [{ id: 'current', current: true, expires_at: 1 }, { id: 'old', current: false, expires_at: 2 }] }); await flushPromises()
  const refresh = wrapper.findAll('button').find(button => button.text() === '刷新')!
  await refresh.trigger('click')
  expect(refresh.attributes('disabled')).toBeDefined()
  expect(wrapper.findAll('button').find(button => button.text() === '退出其他会话')!.attributes('disabled')).toBeDefined()
  await refresh.trigger('click')
  expect(reads).toHaveLength(2)
  reads[1]!({ items: [{ id: 'current', current: true, expires_at: 1 }] }); await flushPromises()
  expect(wrapper.text()).not.toContain('old ·')
  wrapper.unmount()
})
