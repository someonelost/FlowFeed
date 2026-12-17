import { expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { api } from '../api'
import SearchView from './SearchView.vue'

vi.mock('../api', async original => ({ ...await original<typeof import('../api')>(), api: vi.fn() }))

it('offers a single retry for a failed continuation and preserves the cursor', async () => {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/search', component: SearchView }] })
  await router.push('/search?q=tag')
  vi.mocked(api).mockResolvedValueOnce({ items: [], has_more: true, next_cursor: 'abc' })
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ items: [], has_more: false })
  const wrapper = mount(SearchView, { global: { plugins: [router, createPinia()] } })
  try {
    await flushPromises()
    await wrapper.get('.load-more').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('button').map(b => b.text())).toEqual(['重试搜索'])
    await wrapper.get('button').trigger('click')
    await flushPromises()
    const calls = vi.mocked(api).mock.calls
    expect(calls[1][0]).toContain('cursor=abc')
    expect(calls[2][0]).toBe(calls[1][0])
    expect(wrapper.find('button').exists()).toBe(false)
  } finally { wrapper.unmount() }
})
