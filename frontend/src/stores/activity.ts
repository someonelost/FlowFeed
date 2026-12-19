import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api } from '../api'
import type { NotificationSummary } from '../types'
import { useAuthStore } from './auth'

// One connection owns invalidations. Counts always come from owner-scoped APIs,
// never from adding replayed SSE events to a client-side counter.
export const useActivityStore = defineStore('activity', () => {
  const notificationsUnread = ref(0), messagesUnread = ref(0)
  const notificationVersion = ref(0), messageVersion = ref(0), connected = ref(false)
  const auth = useAuthStore()
  let source: EventSource | null = null
  let batch: ReturnType<typeof setTimeout> | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let controller: AbortController | null = null
  let refreshPending = false
  let readSequence = 0, ownerEpoch = -1

  function stop(): void {
    source?.close(); source = null; connected.value = false
    clearTimeout(batch); batch = undefined; refreshPending = false
    clearTimeout(timer); timer = undefined; controller?.abort(); controller = null; readSequence++
  }
  async function refresh(): Promise<void> {
    if (!auth.user) return
    const epoch = auth.epoch, sequence = ++readSequence
    refreshPending = false
    controller?.abort(); controller = new AbortController()
    const signal = controller.signal
    const [notifications, messages] = await Promise.allSettled([
      api<NotificationSummary>('/me/notification-summary', { signal }),
      api<{ unread_count: number }>('/me/message-summary', { signal }),
    ])
    if (auth.epoch !== epoch || sequence !== readSequence || !auth.user) return
    controller = null
    if (notifications.status === 'fulfilled') notificationsUnread.value = notifications.value.unread_count
    if (messages.status === 'fulfilled') messagesUnread.value = messages.value.unread_count
    if (refreshPending) void refresh()
  }
  function invalidate(notifications: boolean, messages: boolean): void {
    if (notifications) notificationVersion.value++
    if (messages) messageVersion.value++
    if (controller) refreshPending = true
    else void refresh()
  }
  function fallback(epoch: number): void {
    clearTimeout(timer)
    if (!auth.user || auth.epoch !== epoch || document.hidden || connected.value) return
    invalidate(true, true)
    timer = setTimeout(() => {
      timer = undefined
      if (source?.readyState === EventSource.CLOSED) start()
      else fallback(epoch)
    }, 30000)
  }
  function start(): void {
    if (source && source.readyState !== EventSource.CLOSED && ownerEpoch === auth.epoch && auth.user && !document.hidden) return
    stop()
    if (ownerEpoch !== auth.epoch) { notificationsUnread.value = 0; messagesUnread.value = 0 }
    ownerEpoch = auth.epoch
    if (!auth.user || document.hidden) return
    const epoch = auth.epoch
    const connection = new EventSource('/api/v1/events', { withCredentials: true })
    source = connection
    const current = () => source === connection && auth.epoch === epoch && Boolean(auth.user)
    connection.onopen = () => { if (current()) { connected.value = true; clearTimeout(timer); timer = undefined } }
    connection.addEventListener('snapshot', () => { if (current()) invalidate(true, true) })
    let notices = false, messages = false
    function schedule(notice: boolean) {
      if (!current()) return
      if (notice) notices = true
      else messages = true
      batch ??= setTimeout(() => {
        batch = undefined
        if (current()) invalidate(notices, messages)
        notices = messages = false
      }, 120)
    }
    connection.addEventListener('notification', () => schedule(true))
    connection.addEventListener('message', () => schedule(false))
    connection.onerror = () => { if (current()) { connected.value = false; if (timer === undefined) fallback(epoch) } }
  }
  return { notificationsUnread, messagesUnread, notificationVersion, messageVersion, connected, start, stop, refresh }
})
