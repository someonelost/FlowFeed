import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, type RouteRecordRaw } from 'vue-router'
import App from './App.vue'
import { confirmPageReload } from './routeRecovery'
import { useAuthStore } from './stores/auth'
import { useUIStore } from './stores/ui'

const wrappers: VueWrapper[] = []
const home = { template: '<div>推荐页面</div>' }
const opened = { template: '<div>目标页面已打开</div>' }
const resourceError = () => new TypeError('Failed to fetch dynamically imported module: /assets/OldPage-oldhash.js')
const draftPage = defineComponent({
  setup() {
    const draft = ref(''), filename = ref('')
    function select(event: Event) { filename.value = (event.target as HTMLInputElement).files?.[0]?.name || '' }
    return { draft, filename, select }
  },
  template: '<section><textarea aria-label="未提交内容" v-model="draft"></textarea><input type="file" aria-label="已选择文件" @change="select"><p>{{ filename }}</p></section>',
})

beforeEach(() => {
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  vi.spyOn(window, 'confirm').mockReturnValue(false)
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
  for (const wrapper of wrappers.splice(0)) wrapper.unmount()
  vi.restoreAllMocks(); document.body.replaceChildren()
})

async function render(routes: RouteRecordRaw[], initial = '/') {
  const pinia = createPinia(); setActivePinia(pinia)
  useAuthStore().setUser(null)
  const history = createMemoryHistory(); history.push(initial)
  const router = createRouter({ history, routes: [
    { path: '/', name: 'feed', component: home },
    ...routes,
    { path: '/:pathMatch(.*)*', component: home },
  ] })
  const wrapper = mount(App, { attachTo: document.body, global: { plugins: [pinia, router], stubs: { AuthDialog: true } } })
  wrappers.push(wrapper)
  await flushPromises()
  return { wrapper, router, pinia, ui: useUIStore() }
}

it('shows a persistent Chinese recovery surface when the initial lazy route fails', async () => {
  const loader = vi.fn(async () => { throw resourceError() })
  const { wrapper, ui } = await render([{ path: '/broken', component: loader }], '/broken')
  expect(loader).toHaveBeenCalledOnce()
  expect(wrapper.find('[role="alert"]').text()).toContain('页面资源暂时无法加载')
  expect(wrapper.text()).toContain('重试打开页面')
  expect(wrapper.text()).toContain('保存后刷新页面')
  expect(wrapper.text()).not.toContain('OldPage-oldhash.js')
  expect(ui.navigationFailure).toEqual({ path: '/broken', resource: true })
  expect(window.confirm).not.toHaveBeenCalled()
})

it('preserves the mounted draft and selected File after a failed navigation', async () => {
  const { wrapper, router } = await render([
    { path: '/draft', component: draftPage },
    { path: '/broken', component: async () => { throw resourceError() } },
  ], '/draft')
  const draft = wrapper.find<HTMLTextAreaElement>('[aria-label="未提交内容"]')
  await draft.setValue('尚未发送的私信或评论')
  const input = wrapper.find<HTMLInputElement>('[aria-label="已选择文件"]')
  const file = new File(['synthetic'], 'unfinished.webm', { type: 'video/webm' })
  Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
  await input.trigger('change')
  await router.push('/broken').catch(() => {})
  await flushPromises()
  expect(router.currentRoute.value.path).toBe('/draft')
  expect(wrapper.find('[aria-label="未提交内容"]').element).toBe(draft.element)
  expect(draft.element.value).toBe('尚未发送的私信或评论')
  expect(input.element.files?.[0]).toBe(file)
  expect(wrapper.text()).toContain('unfinished.webm')
  expect(wrapper.find('[role="alert"]').exists()).toBe(true)
})

it('bounds repeated retry clicks and clears the notice after a successful retry', async () => {
  let finish!: (value: typeof opened) => void
  const loader = vi.fn()
    .mockRejectedValueOnce(resourceError())
    .mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  const { wrapper, router, ui } = await render([{ path: '/broken', component: loader }], '/broken')
  const button = wrapper.findAll('button').find(item => item.text() === '重试打开页面')!
  await button.trigger('click'); await flushPromises()
  await button.trigger('click')
  expect(loader).toHaveBeenCalledTimes(2)
  expect(button.attributes('disabled')).toBeDefined()
  expect(wrapper.text()).toContain('正在重试…')
  const refresh = wrapper.findAll('button').find(item => item.text() === '保存后刷新页面')!
  expect(refresh.attributes('disabled')).toBeUndefined()
  await refresh.trigger('click')
  expect(window.confirm).toHaveBeenCalledOnce()
  finish(opened); await flushPromises()
  expect(router.currentRoute.value.path).toBe('/broken')
  expect(wrapper.text()).toContain('目标页面已打开')
  expect(ui.navigationFailure).toBeUndefined()
  expect(wrapper.find('[role="alert"]').exists()).toBe(false)
})

it('keeps a repeated cached import failure visible without silently reloading', async () => {
  const loader = vi.fn(async () => { throw resourceError() })
  const { wrapper } = await render([{ path: '/broken', component: loader }], '/broken')
  await wrapper.findAll('button').find(item => item.text() === '重试打开页面')!.trigger('click')
  await flushPromises()
  expect(loader).toHaveBeenCalledTimes(2)
  expect(wrapper.find('[role="alert"]').text()).toContain('重试不一定能恢复')
  expect(window.confirm).not.toHaveBeenCalled()
})

it('cancels manual refresh while retaining the page and its draft', async () => {
  const { wrapper, router } = await render([
    { path: '/draft', component: draftPage },
    { path: '/broken', component: async () => { throw resourceError() } },
  ], '/draft')
  const draft = wrapper.find<HTMLTextAreaElement>('[aria-label="未提交内容"]')
  await draft.setValue('刷新前仍需保留的输入')
  await router.push('/broken').catch(() => {}); await flushPromises()
  const before = window.location.href
  await wrapper.findAll('button').find(item => item.text() === '保存后刷新页面')!.trigger('click')
  expect(window.confirm).toHaveBeenCalledOnce()
  expect(window.confirm).toHaveBeenCalledWith(expect.stringContaining('中断当前上传'))
  expect(window.location.href).toBe(before)
  expect(draft.element.value).toBe('刷新前仍需保留的输入')
  expect(wrapper.find('[role="alert"]').exists()).toBe(true)
})

it('requires explicit confirmation before a full reload', () => {
  const reload = vi.fn()
  expect(confirmPageReload(() => false, reload)).toBe(false)
  expect(reload).not.toHaveBeenCalled()
  expect(confirmPageReload(() => true, reload)).toBe(true)
  expect(reload).toHaveBeenCalledOnce()
})

it('does not classify an ordinary guard error as a detected frontend update', async () => {
  const { wrapper, router, ui } = await render([{ path: '/broken', component: opened }])
  router.beforeEach(to => { if (to.path === '/broken') throw new Error('private internal guard detail') })
  await router.push('/broken').catch(() => {}); await flushPromises()
  expect(ui.navigationFailure?.resource).toBe(false)
  expect(wrapper.find('[role="alert"]').text()).toContain('页面暂时无法打开')
  expect(wrapper.find('[role="alert"]').text()).not.toContain('页面资源已更新')
  expect(wrapper.text()).not.toContain('private internal guard detail')
})

it('ignores an old lazy failure after a later navigation has succeeded', async () => {
  let reject!: (error: Error) => void
  const loader = vi.fn(() => new Promise((_resolve, fail) => { reject = fail }))
  const { wrapper, router, ui } = await render([
    { path: '/broken', component: loader }, { path: '/opened', component: opened },
  ])
  const oldNavigation = router.push('/broken').catch(() => {})
  await flushPromises()
  await router.push('/opened'); await flushPromises()
  reject(resourceError()); await oldNavigation; await flushPromises()
  expect(router.currentRoute.value.path).toBe('/opened')
  expect(ui.navigationFailure).toBeUndefined()
  expect(wrapper.find('[role="alert"]').exists()).toBe(false)
})

it('releases recovery hooks on unmount and installs one set on remount', async () => {
  const { wrapper, router, pinia, ui } = await render([{ path: '/broken', component: async () => { throw resourceError() } }])
  const fail = vi.spyOn(ui, 'failNavigation')
  wrapper.unmount(); wrappers.splice(wrappers.indexOf(wrapper), 1)
  await router.push('/broken').catch(() => {}); await flushPromises()
  expect(fail).not.toHaveBeenCalled()
  await router.push('/')
  const remounted = mount(App, { attachTo: document.body, global: { plugins: [pinia, router], stubs: { AuthDialog: true } } })
  wrappers.push(remounted); await flushPromises()
  await router.push('/broken').catch(() => {}); await flushPromises()
  expect(fail).toHaveBeenCalledOnce()
})
