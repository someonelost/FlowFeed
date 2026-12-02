import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { useAuthStore } from './stores/auth'
import { useActivityStore } from './stores/activity'
import App from './App.vue'

beforeEach(() => {
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  vi.stubGlobal('EventSource', class { close() {} addEventListener() {} })
})
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); document.body.replaceChildren() })
async function render(loggedIn: boolean) {
  const pinia = createPinia(); setActivePinia(pinia)
  useAuthStore().setUser(loggedIn ? { id: 7, username: 'owner', display_name: '本人', bio: '', role: 'user', created_at: 1 } : null)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div>当前页面</div>' } }] })
  await router.push('/'); await router.isReady()
  const wrapper = mount(App, { attachTo: document.body, global: { plugins: [pinia, router] } })
  await flushPromises()
  return wrapper
}

it('guests have a login entry without notification or private-message navigation', async () => {
  const wrapper = await render(false)
  expect(wrapper.find('nav[aria-label="个人导航"]').exists()).toBe(false)
  expect(wrapper.find('a[href="/notifications"]').exists()).toBe(false)
  expect(wrapper.find('a[href="/messages"]').exists()).toBe(false)
  expect(wrapper.text()).toContain('登录 / 注册')
  expect(wrapper.find('#global-search').attributes('placeholder')).toBe('搜索作品')
  expect(wrapper.find('#global-search').attributes('maxlength')).toBe('80')
  wrapper.unmount()
})

it('account menu supports arrows, Home/End and Escape with focus restoration', async () => {
  const wrapper = await render(true)
  const trigger = wrapper.find<HTMLButtonElement>('[aria-controls="account-menu"]')
  await trigger.trigger('keydown', { key: 'ArrowDown' }); await flushPromises()
  const options = wrapper.findAll('#account-menu [role="menuitem"]')
  expect(document.activeElement).toBe(options[0]!.element)
  await options[0]!.trigger('keydown', { key: 'End' })
  expect(document.activeElement).toBe(options.at(-1)!.element)
  await options.at(-1)!.trigger('keydown', { key: 'Escape' })
  expect(wrapper.find('#account-menu').exists()).toBe(false)
  expect(document.activeElement).toBe(trigger.element)
  wrapper.unmount()
})

it('account menu keeps private messages and unread counts reachable without the sidebar', async () => {
  const wrapper = await render(true)
  const activity = useActivityStore()
  activity.notificationsUnread = 2; activity.messagesUnread = 120
  await wrapper.find('[aria-controls="account-menu"]').trigger('click')
  await flushPromises()
  expect(wrapper.find('[aria-controls="account-menu"]').attributes('aria-label')).toBe('用户菜单：本人')
  expect(wrapper.find('#account-menu a[href="/notifications"]').text()).toBe('通知中心2')
  const messages = wrapper.find('#account-menu a[href="/messages"]')
  expect(messages.text()).toBe('私信99+')
  await messages.trigger('click'); await flushPromises()
  expect(wrapper.vm.$route.path).toBe('/messages')
  expect(wrapper.find('#account-menu').exists()).toBe(false)
  wrapper.unmount()
})
