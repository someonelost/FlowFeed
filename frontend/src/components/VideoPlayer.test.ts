import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import VideoPlayer from './VideoPlayer.vue'
import { useAuthStore } from '../stores/auth'
import type { Card } from '../types'

const card: Card = {
  video: { id: 1, author_id: 8, title: '验收视频', description: '', media_path: '/media/8/video.webm', cover_path: '', status: 'published', published_at: 1, created_at: 1 },
  author: { id: 8, username: 'author', display_name: '作者', bio: '', role: 'user', created_at: 1 },
  counts: { likes: 0, comments: 0, favorites: 0, views: 0 }, reaction: { liked: false, favorited: false, following: false },
}
let now = 100
const requests: Array<{ path: string; body: Record<string, unknown> }> = []
beforeEach(() => {
  setActivePinia(createPinia()); useAuthStore().setUser({ ...card.author, id: 7 })
  now = 100; requests.length = 0
  vi.spyOn(performance, 'now').mockImplementation(() => now)
  const playing = new WeakSet<HTMLMediaElement>()
  vi.spyOn(HTMLMediaElement.prototype, 'paused', 'get').mockImplementation(function (this: HTMLMediaElement) { return !playing.has(this) })
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockImplementation(async function (this: HTMLMediaElement) { playing.add(this) })
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(function (this: HTMLMediaElement) { playing.delete(this) })
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {})
  vi.stubGlobal('fetch', vi.fn(async (path: string, options: RequestInit) => {
    requests.push({ path, body: JSON.parse(String(options.body)) })
    return new Response('{"accepted":true}', { status: 202, headers: { 'Content-Type': 'application/json' } })
  }))
})
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

describe('playback intent', () => {
  function setHidden(hidden: boolean) {
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(hidden)
    document.dispatchEvent(new Event('visibilitychange'))
  }

  it.each(['hidden', 'inactive'])('counts the last foreground interval when becoming %s before timeupdate', async state => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true, recommended: true } })
    await wrapper.get('video').trigger('playing')
    now += 2100
    if (state === 'hidden') setHidden(true)
    else await wrapper.setProps({ active: false })
    now += 25000
    wrapper.unmount()
    expect(requests.filter(r => r.body.kind === 'view')).toHaveLength(1)
    expect(requests.find(r => r.body.kind === 'recommendation')?.body).toMatchObject({ duration_ms: 2100, viewed: true })
  })

  it('reports anonymous watch time only after a recommendation played', async () => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true, recommended: true } })
    await wrapper.get('video').trigger('playing')
    now += 2500
    await wrapper.get('video').trigger('timeupdate')
    await wrapper.setProps({ card: { ...card, reaction: { ...card.reaction, liked: true } } })
    wrapper.unmount()
    expect(requests.filter(r => r.body.kind === 'recommendation').map(r => r.body))
      .toEqual([{ kind: 'recommendation', duration_ms: 2500, viewed: true, interacted: true }])
  })

  it('offers replay only after ending and clears the end action on playback', async () => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true } })
    const video = wrapper.get('video')
    await video.trigger('playing')
    await video.trigger('ended')
    expect(wrapper.get('.center-play').attributes('aria-label')).toBe('重新播放')
    await wrapper.get('.center-play').trigger('click')
    await video.trigger('playing')
    expect(wrapper.emitted('finished')).toEqual([[true], [false]])
    wrapper.unmount()
    expect(requests.some(r => r.body.kind === 'recommendation')).toBe(false)
  })

  it.each(['native', 'shortcut', 'ended'])('does not restart after %s pause', async action => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true } })
    const video = wrapper.get('video')
    await video.trigger('playing')
    if (action === 'shortcut') wrapper.vm.toggle()
    else video.element.pause()
    await video.trigger(action === 'ended' ? 'ended' : 'pause')
    await wrapper.setProps({ active: false })
    await wrapper.setProps({ active: true })
    setHidden(true)
    setHidden(false)
    expect(video.element.play).toHaveBeenCalledTimes(1)
    await wrapper.get('.center-play').trigger('click')
    expect(video.element.paused).toBe(false)
    wrapper.unmount()
  })

  it('resumes only once after both interruptions and excludes the entire pause from watch time', async () => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true } })
    const video = wrapper.get('video')
    await video.trigger('playing')
    now = 1200
    setHidden(true)
    await wrapper.setProps({ active: false })
    now = 31000
    await video.trigger('pause')
    setHidden(false)
    expect(video.element.play).toHaveBeenCalledTimes(1)
    expect(requests.find(item => item.body.kind === 'watch')?.body.duration_ms).toBe(1100)
    await wrapper.setProps({ active: true })
    await video.trigger('playing')
    setHidden(false)
    expect(video.element.play).toHaveBeenCalledTimes(2)
    expect(requests.filter(item => item.body.kind === 'impression')).toHaveLength(1)
    expect(requests.some(item => item.body.kind === 'view')).toBe(false)
    wrapper.unmount()
  })

  it('waits for first visibility and requires an explicit retry after a media error', async () => {
    setHidden(true)
    const wrapper = mount(VideoPlayer, { props: { card, active: false, muted: true } })
    const video = wrapper.get('video')
    await wrapper.setProps({ active: true })
    expect(video.element.play).not.toHaveBeenCalled()
    setHidden(false)
    await video.trigger('error')
    setHidden(true)
    setHidden(false)
    expect(video.element.play).toHaveBeenCalledTimes(1)
    await wrapper.get('.player-error button').trigger('click')
    expect(video.element.load).toHaveBeenCalledTimes(1)
    expect(video.element.play).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })
})

describe('real playback measurement', () => {
  it('a seek alone never records a view; actual visible playing time does', async () => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true } })
    const media = wrapper.get('video').element
    Object.defineProperty(media, 'duration', { value: 10 })
    media.currentTime = 8
    await wrapper.get('video').trigger('timeupdate')
    expect(requests.some(item => item.body.kind === 'view')).toBe(false)
    await wrapper.get('video').trigger('playing')
    now = 1000; await wrapper.get('video').trigger('timeupdate')
    expect(requests.some(item => item.body.kind === 'view')).toBe(false)
    now = 2200; await wrapper.get('video').trigger('timeupdate')
    expect(requests.filter(item => item.body.kind === 'view')).toHaveLength(1)
    now = 3300; await wrapper.get('video').trigger('timeupdate')
    expect(requests.filter(item => item.body.kind === 'view')).toHaveLength(1)
    wrapper.unmount(); await flushPromises()
  })

  it('network stalled with buffered playback is not a rebuffer or lost watch time', async () => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true } })
    const video = wrapper.get('video')
    Object.defineProperty(video.element, 'duration', { value: 10 })
    Object.defineProperty(video.element, 'readyState', { value: 4 })
    await video.trigger('playing'); now = 1100; await video.trigger('stalled')
    now = 5100; await video.trigger('pause'); await flushPromises()
    expect(requests.some(item => item.body.kind === 'stall')).toBe(false)
    expect(requests.find(item => item.body.kind === 'watch')?.body.duration_ms).toBe(5000)
    wrapper.unmount()
  })

  it('actual waiting does not count as watched time and reports its own duration', async () => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true } })
    const video = wrapper.get('video'); Object.defineProperty(video.element, 'duration', { value: 10 })
    await video.trigger('playing'); now = 1100; await video.trigger('waiting')
    now = 10100; await video.trigger('timeupdate')
    expect(requests.some(item => item.body.kind === 'view')).toBe(false)
    now = 11100; await video.trigger('playing'); await flushPromises()
    expect(requests.find(item => item.body.kind === 'stall')?.body.duration_ms).toBe(10000)
    now = 12200; await video.trigger('timeupdate')
    expect(requests.filter(item => item.body.kind === 'view')).toHaveLength(1)
    wrapper.unmount()
  })

  it('native volume changes synchronize the preference and teardown releases media', async () => {
    const wrapper = mount(VideoPlayer, { props: { card, active: true, muted: true } })
    const media = wrapper.get('video').element
    media.muted = false; await wrapper.get('video').trigger('volumechange')
    expect(wrapper.emitted('muted')?.at(-1)).toEqual([false])
    wrapper.unmount()
    expect(media.hasAttribute('src')).toBe(false)
    expect(HTMLMediaElement.prototype.pause).toHaveBeenCalled()
    expect(HTMLMediaElement.prototype.load).toHaveBeenCalled()
  })
})
