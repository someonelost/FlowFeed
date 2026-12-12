import { computed, onScopeDispose, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api, ApiError, errorMessage, isAbort } from '../api'
import { useAuthStore } from '../stores/auth'
import type { Card, Page } from '../types'

export function appendUnique(existing: Card[], incoming: Card[]): Card[] {
  const seen = new Set(existing.map(item => item.video.id))
  return [...existing, ...incoming.filter(item => {
    if (seen.has(item.video.id) || item.video.status !== 'published') return false
    seen.add(item.video.id)
    return true
  })]
}

export function useFeed() {
  const route = useRoute()
  const auth = useAuthStore()
  const items = ref<Card[]>([])
  const index = ref(0)
  const loading = ref(false)
  const switching = ref(false)
  const error = ref('')
  const expired = ref(false)
  const hasMore = ref(true)
  const current = computed(() => items.value[index.value])
  const mode = computed(() => String(route.name || 'feed'))
  let cursor = '', generation = 0
  let controller: AbortController | undefined
  // A page requested before a follow change may still carry the old state.
  const changedFollows = new Map<number, boolean>()
  const removedFavorites = new Set<number>()

  async function loadMore(): Promise<void> {
    if (loading.value || !hasMore.value || expired.value) return
    const version = generation, epoch = auth.epoch
    loading.value = true
    error.value = ''
    controller = new AbortController()
    try {
      const query = new URLSearchParams({ limit: '12' })
      if (cursor) query.set('cursor', cursor)
      if (mode.value === 'following') query.set('mode', 'following')
      if (mode.value === 'latest') query.set('mode', 'discover')
      const path = mode.value === 'hot' ? '/hot'
        : mode.value === 'favorites' ? '/me/favorites'
        : mode.value === 'following' || mode.value === 'latest' ? '/feed' : '/recommendations'
      const page = await api<Page>(path + '?' + query, { signal: controller.signal })
      if (generation !== version || auth.epoch !== epoch) return
      if (page.has_more && (!page.next_cursor || page.next_cursor === cursor)) throw new Error('翻页信息未前进，请刷新后重试。')
      const incoming = mode.value === 'favorites' ? page.items.filter(item => !removedFavorites.has(item.video.id)) : page.items
      for (const item of incoming) {
        const changed = changedFollows.get(item.author.id)
        if (changed !== undefined) item.reaction.following = changed
      }
      items.value = appendUnique(items.value, incoming)
      cursor = page.next_cursor || ''
      hasMore.value = page.has_more
      // Only the active/adjacent players are mounted; retain a bounded history.
      const discard = Math.min(Math.max(0, items.value.length - 200), Math.max(0, index.value - 40))
      if (discard) { items.value.splice(0, discard); index.value -= discard }
    } catch (cause) {
      if (generation === version && auth.epoch === epoch && !isAbort(cause)) {
        expired.value = cause instanceof ApiError && cause.status === 410 && cause.code === 'expired_cursor'
        error.value = errorMessage(cause)
      }
    } finally {
      if (generation === version) loading.value = false
    }
  }

  async function reset(): Promise<void> {
    changedFollows.clear()
    removedFavorites.clear()
    controller?.abort()
    const version = ++generation, epoch = auth.epoch
    items.value = []; index.value = 0; cursor = ''; hasMore.value = true; loading.value = false; switching.value = false; error.value = ''; expired.value = false
    if ((mode.value === 'following' || mode.value === 'favorites') && !auth.user) { hasMore.value = false; return }
    const sharedID = Number(route.query.video)
    if (route.query.video !== undefined && (!Number.isSafeInteger(sharedID) || sharedID <= 0)) {
      error.value = '作品链接无效，请检查链接或重新浏览。'; hasMore.value = false; return
    }
    if (sharedID > 0) {
      controller = new AbortController(); loading.value = true
      try {
        const item = await api<Card>('/videos/' + sharedID + '/card', { signal: controller.signal })
        if (generation !== version || auth.epoch !== epoch) return
        items.value = [item]
      } catch (cause) {
        if (generation !== version || auth.epoch !== epoch) return
        if (!isAbort(cause)) { error.value = errorMessage(cause, '此作品暂时无法打开。'); hasMore.value = false }
        return
      } finally { if (generation === version) loading.value = false }
    }
    if (generation === version) await loadMore()
  }

  function select(position: number): void {
    if (!items.value[position] || switching.value) return
    index.value = position
    if (!error.value && items.value.length - position <= 3 && hasMore.value) void loadMore()
  }

  async function advance(direction: -1 | 1): Promise<void> {
    if (switching.value) return
    if (direction < 0) { index.value = Math.max(0, index.value - 1); return }
    const version = generation
    switching.value = true
    try {
      if (index.value + 1 >= items.value.length && hasMore.value) await loadMore()
      if (generation !== version) return
      if (index.value + 1 < items.value.length) index.value++
      if (!error.value && items.value.length - index.value <= 3 && hasMore.value) void loadMore()
    } finally { if (generation === version) switching.value = false }
  }

  watch([mode, () => route.query.video, () => auth.epoch], () => { void reset() }, { immediate: true })
  onScopeDispose(() => { generation++; controller?.abort() })
  function retry(): Promise<void> { return expired.value || !hasMore.value ? reset() : loadMore() }
  function followed(authorID: number, active: boolean): void {
    if (!active && mode.value === 'following') { void reset(); return }
    changedFollows.set(authorID, active)
    for (const item of items.value) {
      if (item.author.id === authorID) item.reaction.following = active
    }
  }
  function unfavorited(id: number): void {
    if (mode.value !== 'favorites') return
    removedFavorites.add(id)
    const removedAt = items.value.findIndex(card => card.video.id === id)
    if (removedAt >= 0) {
      items.value.splice(removedAt, 1)
      index.value = Math.max(0, Math.min(index.value - Number(removedAt < index.value), items.value.length - 1))
    }
    if (!items.value.length) void loadMore()
  }

  return { items, index, current, mode, loading, switching, error, expired, hasMore, select, advance, reset, loadMore, retry, followed, unfavorited }
}
