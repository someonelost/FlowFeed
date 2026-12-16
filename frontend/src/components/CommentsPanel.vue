<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import Icon from './Icon.vue'
import { RouterLink } from 'vue-router'
import { api, errorMessage, isAbort } from '../api'
import { useAuthStore } from '../stores/auth'
import type { Comment, CommentPage, User } from '../types'

const props = defineProps<{ videoId: number; open: boolean }>()
const emit = defineEmits<{ close: []; changed: [delta: number] }>()
const auth = useAuthStore()
const items = ref<Comment[]>([]), authors = ref<Record<number, User>>({})
const draft = ref(''), error = ref(''), loading = ref(false), posting = ref(false), hasMore = ref(false)
const writeError = ref('')
const failedDelete = ref<Comment>()
const closeButton = ref<HTMLButtonElement>()
const deleting = ref<number[]>([])
let cursor = '', generation = 0, target = 0
let pending: { video: number; epoch: number; body: string; id: string } | undefined
let reading: AbortController | undefined, writing: AbortController | undefined
function cancel(): void { generation++; reading?.abort(); writing?.abort(); loading.value = false; posting.value = false; deleting.value = [] }
async function load(reset = false): Promise<void> {
  if (!props.open || loading.value) return
  const version = generation, epoch = auth.epoch
  if (reset) { cursor = ''; items.value = []; authors.value = {} }
  loading.value = true; error.value = ''; reading = new AbortController()
  try {
    const query = new URLSearchParams({ limit: '20' }); if (cursor) query.set('cursor', cursor)
    const page = await api<CommentPage>('/videos/' + props.videoId + '/comments?' + query, { signal: reading.signal })
    if (version !== generation || epoch !== auth.epoch) return
    const seen = new Set(items.value.map(item => item.id))
    items.value.push(...page.items.filter(item => !seen.has(item.id)))
    authors.value = { ...authors.value, ...page.authors }; cursor = page.next_cursor || ''; hasMore.value = page.has_more
  } catch (cause) { if (version === generation && epoch === auth.epoch && !isAbort(cause)) error.value = errorMessage(cause) }
  finally { if (version === generation) loading.value = false }
}
async function submit(): Promise<void> {
  if (!auth.requireUser() || posting.value) return
  const body = draft.value.trim(); if (!body) { error.value = '评论不能只包含空白。'; return }
  const version = generation, epoch = auth.epoch
  if (!pending || pending.video !== props.videoId || pending.epoch !== epoch || pending.body !== body) {
    pending = { video: props.videoId, epoch, body, id: crypto.randomUUID() }
  }
  posting.value = true; writeError.value = ''; writing = new AbortController()
  try {
    const comment = await api<Comment>('/videos/' + props.videoId + '/comments', { method: 'POST', body: { body, request_id: pending.id }, signal: writing.signal })
    if (version !== generation || epoch !== auth.epoch) return
    if (auth.user) authors.value[auth.user.id] = auth.user
    pending = undefined; draft.value = ''
    if (!items.value.some(item => item.id === comment.id)) { items.value.unshift(comment); emit('changed', 1) }
  } catch (cause) { if (version === generation && epoch === auth.epoch && !isAbort(cause)) writeError.value = errorMessage(cause) }
  finally { if (version === generation) posting.value = false }
}
async function remove(comment: Comment): Promise<void> {
  if (deleting.value.includes(comment.id) || !confirm('确定删除这条评论？')) return
  const version = generation, epoch = auth.epoch
  failedDelete.value = undefined
  deleting.value.push(comment.id)
  try {
    await api('/comments/' + comment.id, { method: 'DELETE' })
    if (version !== generation || epoch !== auth.epoch) return
    if (items.value.some(item => item.id === comment.id)) { items.value = items.value.filter(item => item.id !== comment.id); emit('changed', -1) }
  } catch (cause) { if (version === generation) failedDelete.value = comment }
  finally { if (version === generation) deleting.value = deleting.value.filter(id => id !== comment.id) }
}
watch([() => props.videoId, () => props.open, () => auth.epoch], async () => {
  cancel()
  writeError.value = ''; failedDelete.value = undefined
  if (!props.open) return
  if (target !== props.videoId) draft.value = ''
  target = props.videoId; hasMore.value = false
  void load(true); await nextTick(); closeButton.value?.focus()
}, { immediate: true })
onBeforeUnmount(cancel)
</script>

<template>
  <aside v-if="open" class="comments-panel" aria-labelledby="comments-heading" data-scroll-region @keydown.esc.stop="emit('close')">
    <header><h2 id="comments-heading">评论</h2><button ref="closeButton" class="icon-button" aria-label="关闭评论" @click="emit('close')"><Icon name="X" /></button></header>
    <div class="comments-list">
      <p v-if="loading && !items.length" class="status-text" role="status">正在加载评论…</p>
      <div v-else-if="!items.length && !error" class="comment-empty"><Icon name="MessageCircle" /><h3>留下第一条评论</h3><p>分享感受，也让交流从这里开始。</p></div>
      <article v-for="comment in items" :key="comment.id" class="comment-row">
        <RouterLink :to="'/users/' + comment.author_id" class="comment-avatar">{{ (authors[comment.author_id]?.display_name || '用').slice(0, 1) }}</RouterLink>
        <div><RouterLink :to="'/users/' + comment.author_id" class="comment-author">{{ authors[comment.author_id]?.display_name || '用户 ' + comment.author_id }}</RouterLink><p>{{ comment.body }}</p><footer><time :datetime="new Date(comment.created_at).toISOString()">{{ new Date(comment.created_at).toLocaleString('zh-CN') }}</time><button v-if="auth.user?.id === comment.author_id" class="text-button" :disabled="deleting.includes(comment.id)" @click="remove(comment)">删除</button></footer></div>
      </article>
      <button v-if="hasMore" class="button ghost small comment-more" :disabled="loading" @click="load()">{{ loading ? '正在加载…' : '更多评论' }}</button>
      <p v-if="failedDelete" class="error-text" role="alert">删除失败 <button class="text-button" @click="remove(failedDelete)">重试删除</button></p>
      <p v-if="writeError" class="error-text" role="alert">{{ writeError }} <button class="text-button" @click="submit">重试发布</button></p>
      <p v-if="error" class="error-text" role="alert">{{ error }} <button class="text-button" :disabled="loading" @click="load()">重试加载</button></p>
    </div>
    <form class="comment-form" @submit.prevent="submit"><label class="sr-only" for="comment-draft">评论内容</label><textarea id="comment-draft" v-model="draft" maxlength="1000" rows="2" placeholder="写下评论…" :disabled="posting"></textarea><div><small>{{ [...draft].length }} / 1000</small><button class="button primary small" :disabled="posting || !draft.trim()"><Icon name="Send" />{{ posting ? '正在发布…' : '发布评论' }}</button></div></form>
  </aside>
</template>

<style scoped>
.comments-panel { display: flex; flex-direction: column; width: min(360px, 32vw); flex-shrink: 0; border-left: 1px solid var(--line); animation: reveal .25s ease-out; overflow: hidden; background: var(--surface); }
header { display: flex; justify-content: space-between; align-items: center; padding: 20px; border-bottom: 1px solid var(--line); }
header h2 { margin: 0; font-size: 20px; }
.comments-list { flex: 1; min-height: 0; overflow-y: auto; padding: 0 20px 15px; overscroll-behavior: contain; }
.comment-empty { padding: 60px 4px; text-align: center; color: var(--muted); font-size: 12px; }.comment-empty > svg { font-size: 40px; }.comment-empty h3 { color: #d2d6df; font-size: 15px; }
.comment-row { display: grid; grid-template-columns: 32px minmax(0,1fr); gap: 10px; margin-top: 22px; }
.comment-avatar { display: grid; place-items: center; width: 32px; height: 32px; border-radius: 50%; background: var(--accent-soft); color: var(--accent); font-size: 12px; }
.comment-author { color: #9fa8b8; font-size: 12px; }.comment-row p { margin: 7px 0 8px; white-space: pre-wrap; font-size: 13px; line-height: 1.7; }
.comment-row footer { display: flex; gap: 12px; flex-wrap: wrap; color: var(--muted); font-size: 12px; }
.comment-form { padding: 16px; border-top: 1px solid var(--line); }.comment-form textarea { padding: 11px; font-size: 12px; }.comment-form > div { display: flex; justify-content: space-between; align-items: center; margin-top: 10px; }.comment-form small { color: var(--muted); font-size: 11px; }
.comment-more { margin: 20px auto 0; display: flex; }
@keyframes reveal { from { transform: translateX(32px); opacity: .3; } }
@media(max-width: 920px), (max-height: 600px) {
  .comments-panel { position: absolute; z-index: 12; inset: auto 0 0 auto; width: min(450px,100%); height: min(100%, max(390px, 64dvh)); box-shadow: 0 -18px 72px #0008; border-top: 1px solid var(--line); border-radius: 8px 8px 0 0; }
  header { padding: 10px 16px; }
  .comment-form { padding: 10px 16px; }
  @keyframes reveal { from { transform: translateY(32px); opacity: .3; } }
}
.comments-panel { background: #101a22fa; border-color: var(--rim); }
.comments-panel header button { width: 44px; height: 44px; }
.comment-row p { font-size: 14px; line-height: 1.75; }
@media (max-width: 920px) { .comment-form textarea { font-size: 16px; } }
</style>
