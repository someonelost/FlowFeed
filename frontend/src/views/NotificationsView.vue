<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, errorMessage, isAbort } from '../api'
import { dateTime } from '../format'
import { useAuthStore } from '../stores/auth'
import { useActivityStore } from '../stores/activity'
import type { Notification, NotificationPage } from '../types'

const auth = useAuthStore(), activity = useActivityStore(), router = useRouter()
const items = ref<Notification[]>([]), busy = ref(false), marking = ref(false), error = ref('')
const before = ref(0), through = ref(0), hasMore = ref(false), unread = ref(0)
const historyReset = ref(false), appending = ref(false)
const markFailure = ref<{ message: string; retry: () => void }>()
let refreshPending = false, retryFromHead = true
const kinds: Record<string, string> = { follow: '关注了你', like: '赞了你的作品', favorite: '收藏了你的作品', comment: '评论了你的作品' }
let sequence = 0, controller: AbortController | null = null, mounted = true
const current = (epoch: number, version: number) => mounted && auth.epoch === epoch && sequence === version && Boolean(auth.user)

async function load(reset = false, afterMark = false): Promise<void> {
  if (!auth.user) return
  if (busy.value && !afterMark) {
    if (reset) refreshPending = true
    return
  }
  const epoch = auth.epoch, version = ++sequence
  refreshPending = false; appending.value = !reset
  controller?.abort(); controller = new AbortController()
  busy.value = true; error.value = ''
  try {
    // Re-read older row flags too. Another tab may have marked them as read.
    const query = new URLSearchParams({ limit: reset && items.value.length > 20 ? '50' : '20' })
    if (!reset && before.value) query.set('before_id', String(before.value))
    const page = await api<NotificationPage>('/me/notification-center?' + query, { signal: controller.signal })
    if (!current(epoch, version)) return
    if (reset) {
      const oldest = items.value.at(-1)
      if (items.value.length > 20 && oldest && !page.items.some(item => item.id === oldest.id)) historyReset.value = page.has_more
      items.value = page.items
      // History responses can include a newer summary than the displayed head.
      through.value = Math.min(page.through_id, page.items[0]?.id || 0)
    } else {
      const seen = new Set(items.value.map(item => item.id))
      items.value.push(...page.items.filter(item => !seen.has(item.id)))
      historyReset.value = false
    }
    before.value = page.next_before_id || 0; hasMore.value = page.has_more; unread.value = page.unread_count
  } catch (cause) {
    if (current(epoch, version) && !isAbort(cause)) {
      retryFromHead = reset
      error.value = errorMessage(cause, '通知加载失败，请重试。')
    }
  } finally {
    if (current(epoch, version)) {
      busy.value = false; appending.value = false
      if (refreshPending) void load(true)
    }
  }
}
async function mark(item?: Notification, fence = through.value, navigate = false): Promise<boolean> {
  if (!auth.user || marking.value || appending.value || item?.read) return Boolean(item?.read)
  const epoch = auth.epoch
  if (!item && !fence) return false
  marking.value = true; markFailure.value = undefined
  try {
    await api('/me/notification-center/read', { method: 'POST', body: item ? { ids: [item.id] } : { through_id: fence } })
    if (!mounted || auth.epoch !== epoch) return false
    for (const entry of items.value) if (item ? entry.id === item.id : entry.id <= fence) entry.read = true
    await Promise.all([load(true, true), activity.refresh()])
    return true
  } catch (cause) {
    if (mounted && auth.epoch === epoch) {
      markFailure.value = { message: errorMessage(cause, '标记已读失败，请重试。'), retry: () => navigate && item ? open(item) : mark(item, fence) }
    }
    return false
  }
  finally { if (auth.epoch === epoch) marking.value = false }
}
async function open(item: Notification): Promise<void> {
  const epoch = auth.epoch
  if (!item.read && !(await mark(item, through.value, true))) return
  if (auth.epoch !== epoch || !mounted) return
  await router.push(item.video_id ? { name: 'feed', query: { video: item.video_id } } : '/users/' + item.actor_id)
}
watch(() => auth.epoch, () => {
  sequence++; controller?.abort(); refreshPending = false; appending.value = false
  historyReset.value = false; error.value = ''; markFailure.value = undefined
  items.value = []; before.value = 0; through.value = 0; unread.value = 0; hasMore.value = false; busy.value = false; marking.value = false
  void load(true)
}, { immediate: true })
watch(() => activity.notificationVersion, () => { void load(true) })
onBeforeUnmount(() => { mounted = false; sequence++; controller?.abort() })
</script>

<template>
  <section class="page-panel notification-page">
    <div class="page-heading">
      <div>
        <h1>消息通知<span v-if="unread" class="heading-count">{{ unread }} 条未读</span>
        </h1>
        <p class="muted">每一次互动，都是一次新的连接。</p>
      </div>
      <div class="inline-actions">
        <button class="button ghost small" :disabled="busy" @click="load(true)">刷新</button>
        <button class="button ghost small" :disabled="marking || appending || !unread || !through" @click="mark()">全部标为已读</button>
      </div>
    </div>
    <div class="notification-list">
      <article v-for="item in items" :key="item.id" class="notification-row" :class="{ 'is-unread': !item.read }">
        <RouterLink class="avatar avatar-small" :to="'/users/' + item.actor_id">{{ (item.actor.display_name || item.actor.username || '用').slice(0, 1) }}</RouterLink>
        <div class="notification-body">
          <p>
            <RouterLink class="person-name" :to="'/users/' + item.actor_id">{{ item.actor.display_name || item.actor.username || '用户 ' + item.actor_id }}</RouterLink>
            <span>{{ kinds[item.kind] || '与你有了新互动' }}</span>
          </p>
          <time class="muted" :datetime="new Date(item.created_at).toISOString()">{{ dateTime(item.created_at) }}</time>
          <div class="inline-actions">
            <button class="text-button" :disabled="marking || appending" @click="open(item)">{{ item.video_id ? '查看作品 →' : '查看主页 →' }}</button>
            <button v-if="!item.read" class="text-button muted" :disabled="marking || appending" @click="mark(item)">标为已读</button>
          </div>
        </div>
        <span v-if="!item.read" class="unread-dot" aria-label="未读">
        </span>
      </article>
    </div>
    <div v-if="!busy && !error && !items.length" class="empty-state surface">
      <h2>这里暂时很安静</h2>
      <p class="muted">有人关注或与你互动后，通知会显示在这里。</p>
      <RouterLink class="button ghost" to="/">去发现新的创作者</RouterLink>
    </div>
    <p v-if="busy" class="status-text" role="status">正在加载通知…</p>
    <p v-if="error" class="error-text" role="alert">{{ error }}</p>
    <button v-if="error" class="button ghost" :disabled="busy || marking" @click="load(retryFromHead)">重试</button>
    <template v-if="markFailure">
      <p class="error-text" role="alert">{{ markFailure.message }}</p>
      <button class="button ghost" :disabled="marking || appending" @click="markFailure.retry()">重试标为已读</button>
    </template>
    <p v-if="historyReset && hasMore" class="muted">已刷新最近通知，较早的通知请重新加载。</p>
    <button v-if="hasMore" class="button ghost load-more" :disabled="busy || marking" @click="load()">{{ busy ? '正在加载…' : '加载更多通知' }}</button>
    <p class="realtime-state muted">
      <span class="live-dot" :class="{ offline: !activity.connected }">
        </span>{{ activity.connected ? '实时连接已就绪' : '连接恢复中，通知列表会定期更新' }}</p>
  </section>
</template>
