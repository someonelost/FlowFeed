<script setup lang="ts">
import Icon from '../components/Icon.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, ApiError, errorMessage, isAbort } from '../api'
import { dateTime } from '../format'
import { useAuthStore } from '../stores/auth'
import { useActivityStore } from '../stores/activity'
import type { Conversation, ConversationPage, DirectMessage, MessagePage, User, UserProfile } from '../types'

const auth = useAuthStore(), activity = useActivityStore(), route = useRoute(), router = useRouter()
const selected = computed(() => Number(route.params.id) || 0)
const conversations = ref<Conversation[]>([]), contactCursor = ref(''), contactsMore = ref(false), contactsBusy = ref(false), contactsError = ref('')
const peer = ref<User | null>(null), messages = ref<DirectMessage[]>([]), before = ref(0), hasMore = ref(false), busy = ref(false), error = ref('')
const historyError = ref('')
let latestPending = false, contactsPending = false, newestFetched = 0
const contactsReset = ref(false)
const draft = ref(''), sendError = ref(''), scroller = ref<HTMLElement>()
const pendingPeers = reactive(new Set<string>())
const sending = computed(() => pendingPeers.has(auth.epoch + ':' + selected.value))
let readTimer: ReturnType<typeof setTimeout> | undefined
function queueRead() {
  clearTimeout(readTimer)
  readTimer = setTimeout(() => {
    if (mounted && peer.value?.id === selected.value && !document.hidden) void markRead(selected.value, conversationGeneration, auth.epoch)
  }, 160)
}
onMounted(() => document.addEventListener('visibilitychange', queueRead))
let contactsSequence = 0, messageSequence = 0, conversationGeneration = 0, mounted = true, lastRead = 0
let contactsController: AbortController | null = null, messageController: AbortController | null = null
const drafts = new Map<number, string>(), intents = new Map<number, { body: string; id: string }>()
let activePeer = 0, activeEpoch = auth.epoch, activeUser = auth.user?.id
const owns = (epoch: number) => mounted && auth.epoch === epoch && Boolean(auth.user)

async function loadContacts(reset = false): Promise<void> {
  if (!auth.user) return
  if (contactsBusy.value) {
    if (reset) contactsPending = true
    return
  }
  const epoch = auth.epoch, version = ++contactsSequence
  contactsController?.abort(); contactsController = new AbortController()
  contactsBusy.value = true; contactsError.value = ''
  try {
    // Recheck unread counts on loaded rows in one bounded snapshot.
    const query = new URLSearchParams({ limit: reset && conversations.value.length > 20 ? '50' : '20' })
    if (!reset && contactCursor.value) query.set('cursor', contactCursor.value)
    const page = await api<ConversationPage>('/me/conversations?' + query, { signal: contactsController.signal })
    if (!owns(epoch) || contactsSequence !== version) return
    if (reset) {
      const peers = new Set(page.items.map(item => item.peer.id))
      if (conversations.value.length > 20 && conversations.value.some(item => !peers.has(item.peer.id))) contactsReset.value = page.has_more
      conversations.value = page.items
    } else {
      const seen = new Set(conversations.value.map(item => item.peer.id))
      conversations.value.push(...page.items.filter(item => !seen.has(item.peer.id)))
      contactsReset.value = false
    }
    contactCursor.value = page.next_cursor || ''; contactsMore.value = page.has_more
  } catch (cause) { if (owns(epoch) && contactsSequence === version && !isAbort(cause)) contactsError.value = errorMessage(cause, '会话列表加载失败，请重试。') }
  finally {
    if (owns(epoch) && contactsSequence === version) {
      contactsBusy.value = false
      if (contactsPending) { contactsPending = false; void loadContacts(true) }
    }
  }
}
async function markRead(target: number, generation: number, epoch: number): Promise<void> {
  const list = scroller.value
  if (!list || document.hidden || !list.clientHeight) return
  const rect = list.getBoundingClientRect()
  let through = 0
  for (const row of list.querySelectorAll<HTMLElement>('[data-received]')) {
    const bounds = row.getBoundingClientRect()
    if (bounds.top >= Math.min(rect.bottom, window.innerHeight)) break
    if (bounds.bottom > Math.max(0, rect.top)) through = Number(row.dataset.received)
  }
  if (!through || through <= lastRead || document.hidden) return
  try {
    await api('/users/' + target + '/messages/read', { method: 'POST', body: { through_id: through } })
    if (!owns(epoch) || generation !== conversationGeneration) return
    lastRead = Math.max(lastRead, through)
    void activity.refresh()
  } catch (cause) { if (owns(epoch) && generation === conversationGeneration && !isAbort(cause)) error.value = errorMessage(cause, '消息已读状态暂时未能更新，可以刷新重试。') }
}
async function loadMessages(mode: 'initial' | 'older' | 'latest' = 'initial'): Promise<void> {
  const target = selected.value
  if (!auth.user || !target) return
  if (busy.value) {
    if (mode === 'latest') latestPending = true
    return
  }
  const epoch = auth.epoch, generation = conversationGeneration, version = ++messageSequence
  messageController?.abort(); messageController = new AbortController()
  busy.value = true
  if (mode === 'older') historyError.value = ''
  else error.value = ''
  const list = scroller.value
  const oldHeight = list?.scrollHeight || 0
  const atBottom = !list || list.scrollHeight - list.scrollTop - list.clientHeight < 100
  try {
    const query = new URLSearchParams({ limit: '30' })
    if (mode === 'older' && before.value) query.set('before_id', String(before.value))
    const page = await api<MessagePage>('/users/' + target + '/messages?' + query, { signal: messageController.signal })
    if (!owns(epoch) || generation !== conversationGeneration || version !== messageSequence) return
    // Only GET results prove continuity. A send receipt can skip an entire page.
    const gap = mode === 'latest' && !page.items.some(item => item.id === newestFetched)
    const reset = mode === 'initial' || gap
    const top = Math.max(0, ...page.items.map(item => item.id))
    // A POST can finish after the server took this snapshot but before we receive it.
    const retained = reset ? messages.value.filter(item => item.id > top) : messages.value
    const merged = new Map(retained.map(item => [item.id, item]))
    for (const item of page.items) merged.set(item.id, item)
    messages.value = [...merged.values()].sort((a, b) => a.id - b.id)
    if (mode !== 'older') newestFetched = top
    if (mode === 'older' || reset) {
      before.value = page.next_before_id || 0; hasMore.value = page.has_more
      historyError.value = ''
    }
    await nextTick()
    if (!owns(epoch) || generation !== conversationGeneration) return
    if (scroller.value) {
      if (mode === 'older') scroller.value.scrollTop += scroller.value.scrollHeight - oldHeight
      else if (mode === 'initial' || gap || atBottom) scroller.value.scrollTop = scroller.value.scrollHeight
    }
    queueRead()
  } catch (cause) {
    if (owns(epoch) && generation === conversationGeneration && version === messageSequence && !isAbort(cause)) {
      if (mode === 'older') historyError.value = errorMessage(cause, '历史消息加载失败，请重试。')
      else error.value = errorMessage(cause, '消息加载失败，请重试。')
    }
  } finally {
    if (owns(epoch) && generation === conversationGeneration && version === messageSequence) {
      busy.value = false
      if (latestPending) { latestPending = false; void loadMessages('latest') }
    }
  }
}
async function showConversation(): Promise<void> {
  clearTimeout(readTimer)
  if (activePeer && activeEpoch === auth.epoch) drafts.set(activePeer, draft.value)
  if (activeEpoch !== auth.epoch) { drafts.clear(); intents.clear(); conversations.value = [] }
  const switched = activeUser !== undefined && activeUser !== auth.user?.id
  if (auth.user) activeUser = auth.user.id
  activeEpoch = auth.epoch; activePeer = switched ? 0 : selected.value
  const target = selected.value, epoch = auth.epoch, generation = ++conversationGeneration
  latestPending = false; newestFetched = 0; historyError.value = ''
  messageSequence++; messageController?.abort(); messages.value = []; peer.value = null; before.value = 0; hasMore.value = false; lastRead = 0; busy.value = false
  draft.value = drafts.get(target) || ''; sendError.value = ''; error.value = ''
  if (!target || !auth.user) return
  if (switched) { void router.replace('/messages'); return }
  if (!Number.isSafeInteger(target) || target < 1 || target === auth.user?.id) { error.value = '请选择一位其他用户开始对话。'; return }
  messageController = new AbortController()
  try {
    const profile = await api<UserProfile>('/users/' + target + '/profile', { signal: messageController.signal })
    if (!owns(epoch) || generation !== conversationGeneration) return
    peer.value = profile.user; await loadMessages('initial')
  } catch (cause) { if (owns(epoch) && generation === conversationGeneration && !isAbort(cause)) error.value = errorMessage(cause, '对方资料暂时无法读取，请重试。') }
}
async function send(): Promise<void> {
  const target = selected.value, body = draft.value.trim()
  if (!auth.requireUser() || !target || sending.value || !body) return
  const epoch = auth.epoch, generation = conversationGeneration, pendingKey = auth.epoch + ':' + target
  pendingPeers.add(pendingKey); sendError.value = ''
  let intent = intents.get(target)
  if (!intent || intent.body !== body) { intent = { body, id: crypto.randomUUID() }; intents.set(target, intent) }
  try {
    const message = await api<DirectMessage>('/users/' + target + '/messages', { method: 'POST', body: { body, request_id: intent.id } })
    if (!owns(epoch)) return
    intents.delete(target); drafts.delete(target)
    if (selected.value !== target) return
    if (draft.value.trim() === body) draft.value = ''
    if (!messages.value.some(item => item.id === message.id)) {
      const index = messages.value.findIndex(item => item.id > message.id)
      messages.value.splice(index < 0 ? messages.value.length : index, 0, message)
    }
    await nextTick()
    if (scroller.value) scroller.value.scrollTop = scroller.value.scrollHeight
    await loadContacts(true)
  } catch (cause) {
    if (owns(epoch) && generation === conversationGeneration) sendError.value = cause instanceof ApiError && cause.status === 403 ? '双方互相关注后才能发送私信。可以先到对方主页关注。' : errorMessage(cause, '发送结果暂未确认，可在本页重试；相同请求不会重复发送。')
  } finally { pendingPeers.delete(pendingKey) }
}
function open(id: number): void { void router.push('/messages/' + id) }
watch([selected, () => auth.epoch], showConversation, { immediate: true })
watch(() => auth.epoch, () => {
  contactsSequence++; contactsController?.abort(); contactsPending = false
  contactsBusy.value = false; contactsMore.value = false; contactsReset.value = false; contactCursor.value = ''; contactsError.value = ''
  void loadContacts(true)
}, { immediate: true })
watch(() => activity.messageVersion, () => { void loadContacts(true); if (peer.value?.id === selected.value) void loadMessages('latest') })
onBeforeUnmount(() => { clearTimeout(readTimer); document.removeEventListener('visibilitychange', queueRead); mounted = false; contactsSequence++; messageSequence++; conversationGeneration++; contactsController?.abort(); messageController?.abort(); drafts.clear(); intents.clear(); draft.value = '' })
</script>

<template>
  <section class="page-panel messages-page">
    <div class="page-heading">
      <div>
        <h1>私信</h1>
        <p class="muted">互相关注，开启一段对话。</p>
      </div>
      <span class="muted">
        <span class="live-dot" :class="{ offline: !activity.connected }">
        </span>{{ activity.connected ? '实时连接' : '正在恢复连接' }}</span>
    </div>
    <div class="messenger surface" :class="{ 'has-conversation': selected }">
      <aside class="conversation-list" aria-label="私信会话">
        <div class="conversation-heading">
          <strong>最近会话</strong>
          <button class="text-button" :disabled="contactsBusy" @click="loadContacts(true)">刷新</button>
        </div>
        <button v-for="item in conversations" :key="item.peer.id" class="conversation-item" :class="{ selected: selected === item.peer.id }" @click="open(item.peer.id)">
          <span class="avatar avatar-small">{{ (item.peer.display_name || item.peer.username).slice(0, 1) }}</span>
          <span class="conversation-preview">
            <strong>{{ item.peer.display_name || item.peer.username }}</strong>
            <span>{{ item.last_message.body }}</span>
          </span>
          <span v-if="item.unread_count" class="badge">{{ Math.min(99, item.unread_count) }}</span>
        </button>
        <p v-if="!contactsBusy && !conversations.length" class="muted conversation-empty">还没有对话。从创作者主页点击“私信”开始。</p>
        <p v-if="contactsError" class="error-text conversation-empty">{{ contactsError }}</p>
        <p v-if="contactsReset && contactsMore" class="muted conversation-empty">已刷新最近会话，较早的会话请重新加载。</p>
        <button v-if="contactsMore" class="button ghost small load-more" :disabled="contactsBusy" @click="loadContacts()">更多会话</button>
      </aside>
      <div v-if="!selected" class="message-placeholder">
        <Icon class="message-placeholder-icon" name="Mail" />
        <h2>让灵感继续交流</h2>
        <p class="muted">选择一个会话，或到创作者主页发起私信。</p>
        <RouterLink class="button ghost" to="/">去发现</RouterLink>
      </div>
      <div v-else class="message-thread">
        <div class="thread-header">
          <RouterLink class="text-button thread-back" to="/messages">← 会话</RouterLink>
          <RouterLink v-if="peer" class="person-name" :to="'/users/' + peer.id">{{ peer.display_name || peer.username }} <span class="muted">@{{ peer.username }}</span>
          </RouterLink>
          <span v-else class="muted">正在读取对方资料…</span>
        </div>
        <div ref="scroller" @scroll.passive="queueRead" class="message-history" role="log" aria-label="聊天消息">
          <template v-if="historyError">
            <p class="error-text" role="alert">{{ historyError }}</p>
            <button class="button ghost small" :disabled="busy" @click="loadMessages('older')">重试加载更早消息</button>
          </template>
          <button v-else-if="hasMore" class="text-button older-messages" :disabled="busy" @click="loadMessages('older')">{{ busy ? '正在加载…' : '加载更早消息' }}</button>
          <p v-if="!busy && !error && !messages.length" class="muted empty-state">还没有消息，打个招呼吧。</p>
          <article v-for="item in messages" :data-received="item.sender_id === selected ? item.id : undefined" :key="item.id" class="message-bubble-row" :class="{ outgoing: item.sender_id === auth.user?.id }">
            <div class="message-bubble">{{ item.body }}</div>
            <time :datetime="new Date(item.created_at).toISOString()">{{ dateTime(item.created_at) }}</time>
          </article>
          <p v-if="busy" class="status-text" role="status">正在读取消息…</p>
          <p v-if="error" class="error-text" role="alert">{{ error }}</p>
          <button v-if="error" class="button ghost small" :disabled="busy" @click="peer ? loadMessages('latest') : showConversation()">重试</button>
        </div>
        <form class="message-compose" @submit.prevent="send">
          <label class="sr-only" for="message-draft">消息内容</label>
          <textarea id="message-draft" v-model="draft" rows="2" maxlength="2000" placeholder="写一条消息…" :disabled="sending || !peer" @keydown.ctrl.enter.prevent="send" @keydown.meta.enter.prevent="send">
          </textarea>
          <p class="muted">互相关注后可发送 · Ctrl / ⌘ + Enter 发送</p>
          <p v-if="sendError" class="error-text" role="alert">{{ sendError }}</p>
          <button class="button primary" :disabled="sending || !peer || !draft.trim()">{{ sending ? '正在发送…' : '发送' }}</button>
        </form>
      </div>
    </div>
  </section>
</template>
