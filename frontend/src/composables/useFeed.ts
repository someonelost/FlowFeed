import { computed, onScopeDispose, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { useRoute } from 'vue-router'
import { api, ApiError, errorMessage, isAbort } from '../api'
import { useInteractionStore } from './useReactions'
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

function validCard(item: Card): boolean {
  return Number.isSafeInteger(item?.video?.id) && item.video.id > 0 &&
    Number.isSafeInteger(item?.author?.id) && item.author.id > 0 && item.author.id === item.video.author_id && !!item.counts &&
    typeof item.reaction?.liked === 'boolean' && typeof item.reaction.favorited === 'boolean' &&
    typeof item.reaction.following === 'boolean'
}

function setFollowing(items: Card[], author: number, following: boolean): void {
  for (const item of items) {
    if (item.author.id === author) item.reaction.following = following
  }
}

interface Bookmark {
  offset: number
  position: number
  path: string
  epoch: number
  created: number
  items: Card[]
  index: number
  cursor: string
  more: boolean
  seconds: number
}

const useHistoryStore = defineStore('feed-history', () => {
  const saved = ref<Bookmark>()
  const auth = useAuthStore()
  watch(() => auth.epoch, () => { saved.value = undefined }, { flush: 'sync' })
  // The feed component is unmounted while the user edits a profile or search result.
  const interactions = useInteractionStore()
  watch(() => interactions.feedChange, change => {
    const mark = saved.value
    if (!mark || !change) return
    if ('author' in change) { setFollowing(mark.items, change.author, change.following); return }
    const at = mark.items.findIndex(item => item.video.id === change.deleted)
    if (at < 0) return
    if (at === mark.index) { saved.value = undefined; return }
    mark.items = mark.items.filter((_, index) => index !== at)
    if (at < mark.index) mark.index--
  }, { flush: 'sync' })
  return { saved }
})

export function useFeed() {
  const route = useRoute()
  const auth = useAuthStore()
  const historyStore = useHistoryStore()
  const interactions = useInteractionStore()
  const offset = ref(0)
  const resume = ref(0)
  const items = ref<Card[]>([])
  const index = ref(0)
  const loading = ref(false)
  const switching = ref(false)
  const error = ref('')
  const expired = ref(false)
  const hasMore = ref(true)
  const current = computed(() => items.value[index.value])
  const mode = computed(() => String(route.name || 'feed'))
  // A direct link has its own public entry point. Collection routes stay scoped.
  const sharedVideo = computed(() => mode.value === 'feed' ? route.query.video : undefined)
  let cursor = '', generation = 0
  let controller: AbortController | undefined
  // A page requested before a follow change may still carry the old state.
  const changedFollows = new Map<number, boolean>()
  const removedIDs = new Map<number, 'deleted' | 'unfavorited'>()

  let pending: Promise<void> | undefined
  function loadMore(): Promise<void> {
    if (pending) return pending
    const task = readPage().finally(() => { if (pending === task) pending = undefined })
    pending = task
    return task
  }

  async function readPage(): Promise<void> {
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
      if (!Array.isArray(page?.items) || typeof page.has_more !== 'boolean' ||
          page.items.some(item => !validCard(item))) {
        throw new Error('作品数据不完整，请刷新后重试。')
      }
      if (page.has_more && (typeof page.next_cursor !== 'string' || !page.next_cursor.trim() || page.next_cursor === cursor)) throw new Error('翻页信息未前进，请刷新后重试。')
      const shared = Number(sharedVideo.value)
      const incoming = page.items.filter(item => item.video.id !== shared && !removedIDs.has(item.video.id))
      for (const item of incoming) {
        const changed = changedFollows.get(item.author.id)
        if (changed !== undefined) item.reaction.following = changed
      }
      items.value = appendUnique(items.value, incoming)
      cursor = page.has_more ? page.next_cursor! : ''
      hasMore.value = page.has_more
      // Only the active/adjacent players are mounted; retain a bounded history.
      const discard = Math.min(Math.max(0, items.value.length - 200), Math.max(0, index.value - 40))
      if (discard) { offset.value += discard; items.value.splice(0, discard); index.value -= discard }
    } catch (cause) {
      if (generation === version && auth.epoch === epoch && !isAbort(cause)) {
        expired.value = cause instanceof ApiError && cause.status === 410 && cause.code === 'expired_cursor'
        error.value = errorMessage(cause)
      }
    } finally {
      if (generation === version) {
        loading.value = false
        changedFollows.clear()
      }
    }
  }

  function save(seconds: number, position: number) {
    if (!current.value || expired.value || !Number.isInteger(position)) return
    if (mode.value === 'following' || mode.value === 'favorites') return
    historyStore.saved = { offset: offset.value, position, path: route.fullPath, epoch: auth.epoch, created: Date.now(),
      items: items.value, index: index.value, cursor, more: hasMore.value, seconds }
  }

  async function reset(restore = false): Promise<void> {
    offset.value = 0
    resume.value = 0
    pending = undefined
    changedFollows.clear()
    removedIDs.clear()
    controller?.abort()
    const version = ++generation, epoch = auth.epoch
    items.value = []; index.value = 0; cursor = ''; hasMore.value = true; loading.value = false; switching.value = false; error.value = ''; expired.value = false
    if ((mode.value === 'following' || mode.value === 'favorites') && !auth.user) { hasMore.value = false; return }
    const bookmark = historyStore.saved
    if (restore && bookmark && bookmark.position === history.state?.position &&
        bookmark.path === route.fullPath && bookmark.epoch === epoch && Date.now() - bookmark.created < 55000) {
      const id = bookmark.items[bookmark.index]?.video.id
      controller = new AbortController()
      loading.value = true
      try {
        const item = await api<Card>('/videos/' + id + '/card', { signal: controller.signal })
        if (version !== generation || epoch !== auth.epoch) return
        if (historyStore.saved === bookmark && validCard(item) && item.video.id === id && item.video.status === 'published') {
          const following = changedFollows.get(item.author.id) ?? item.reaction.following
          bookmark.items[bookmark.index] = item
          setFollowing(bookmark.items, item.author.id, following)
          items.value = bookmark.items; index.value = bookmark.index
          offset.value = bookmark.offset
          cursor = bookmark.cursor; hasMore.value = bookmark.more; resume.value = bookmark.seconds
          return
        }
      } catch { if (version !== generation) return }
      finally {
        if (version === generation) {
          if (historyStore.saved === bookmark) historyStore.saved = undefined
          changedFollows.clear()
          loading.value = false
        }
      }
    }
    const sharedID = Number(sharedVideo.value)
    if (sharedVideo.value !== undefined && (!Number.isSafeInteger(sharedID) || sharedID <= 0)) {
      error.value = '作品链接无效，请检查链接或重新浏览。'; hasMore.value = false; return
    }
    if (sharedID > 0) {
      controller = new AbortController(); loading.value = true
      try {
        const item = await api<Card>('/videos/' + sharedID + '/card', { signal: controller.signal })
        if (generation !== version || auth.epoch !== epoch) return
        if (removedIDs.has(sharedID) || !validCard(item) || item.video.id !== sharedID || item.video.status !== 'published') {
          throw new Error('分享作品数据不匹配，请刷新后重试。')
        }
        item.reaction.following = changedFollows.get(item.author.id) ?? item.reaction.following
        items.value = [item]
      } catch (cause) {
        if (generation !== version || auth.epoch !== epoch) return
        if (!isAbort(cause)) { error.value = errorMessage(cause, '此作品暂时无法打开。'); hasMore.value = false }
        return
      } finally { if (generation === version) loading.value = false }
    }
    if (generation !== version) return
    await loadMore()
    if (generation === version && mode.value === 'favorites') interactions.recheck(undefined, true)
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

  watch([mode, sharedVideo, () => auth.epoch], () => { void reset(true) }, { immediate: true })
  onScopeDispose(() => { generation++; controller?.abort() })
  function retry(): Promise<void> { return expired.value || !hasMore.value ? reset() : loadMore() }
  function followed(authorID: number, active: boolean): void {
    if (!active && mode.value === 'following') { void reset(); return }
    if (loading.value) changedFollows.set(authorID, active)
    setFollowing(items.value, authorID, active)
  }
  watch(() => interactions.feedChange, change => {
    if (!change) return
    if ('author' in change) followed(change.author, change.following)
    else removeVideo(change.deleted, 'deleted')
  }, { flush: 'sync' })

  function removeVideo(id: number, reason: 'deleted' | 'unfavorited'): void {
    removedIDs.set(id, reason)
    if (removedIDs.size > 200) removedIDs.delete(removedIDs.keys().next().value!)
    const removedAt = items.value.findIndex(card => card.video.id === id)
    if (removedAt >= 0) {
      items.value.splice(removedAt, 1)
      index.value = Math.max(0, Math.min(index.value - Number(removedAt < index.value), items.value.length - 1))
    }
    if (removedAt >= 0 && !items.value.length) void loadMore()
  }

  // Keep the playing card mounted even if an earlier removal is reversed.
  watch(() => interactions.favoriteChange, async change => {
    if (!change || mode.value !== 'favorites') return
    const card = change.card, id = card.video.id
    if (removedIDs.get(id) === 'deleted') return
    if (!card.reaction.favorited) { removeVideo(id, 'unfavorited'); return }
    const removed = removedIDs.delete(id)
    if (!removed && !change.confirmed) return
    // The command may outlive a refresh or a trip to another page.
    if (pending && !items.value.length) {
      const version = generation
      await pending
      if (version !== generation || removedIDs.has(id)) return
    }
    if (items.value.some(item => item.video.id === id)) return
    const anchor = current.value
    const at = items.value.findIndex(item => item.video.published_at < card.video.published_at ||
      (item.video.published_at === card.video.published_at && item.video.id < id))
    // Let the cursor supply works outside the loaded window.
    if (!removed && ((at < 0 && hasMore.value) || (at === 0 && offset.value > 0))) return
    items.value.splice(at < 0 ? items.value.length : at, 0, card)
    if (anchor) index.value = items.value.indexOf(anchor)
  }, { flush: 'sync' })

  function resumeChecks() {
    if (!document.hidden) interactions.recheck(current.value?.video.id, mode.value === 'favorites')
  }
  document.addEventListener('visibilitychange', resumeChecks)
  onScopeDispose(() => document.removeEventListener('visibilitychange', resumeChecks))
  watch(() => current.value?.video.id, id => { if (id) void interactions.recheck(id) })

  watch(index, () => { resume.value = 0 }, { flush: 'sync' })
  return { offset, save, resume, items, index, current, mode, loading, switching, error, expired, hasMore, select, advance, reset, loadMore, retry }
}
