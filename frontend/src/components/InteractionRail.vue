<script setup lang="ts">
import { ref, watch } from 'vue'
import Icon from './Icon.vue'
import { dateTime } from '../format'
import { RouterLink } from 'vue-router'
import { api, errorMessage } from '../api'
import { useAuthStore } from '../stores/auth'
import { useUIStore } from '../stores/ui'
import { useReactions } from '../composables/useReactions'
import type { Card } from '../types'

const props = defineProps<{ card: Card; following: boolean }>()
const emit = defineEmits<{ comments: []; followed: [authorID: number, active: boolean]; unfavorited: [id: number] }>()
const auth = useAuthStore(), ui = useUIStore()
const reactions = useReactions(() => props.card, id => emit('unfavorited', id))
const followBusy = ref(false)
const followError = ref(''), shareURL = ref('')
watch(() => props.card.video.id, () => { shareURL.value = ''; followError.value = '' })
async function follow(): Promise<void> {
  if (!auth.requireUser() || followBusy.value) return
  const epoch = auth.epoch, id = props.card.author.id, active = !props.following
  followBusy.value = true; followError.value = ''
  try {
    await api('/users/' + id + '/follow', { method: 'PUT', body: { active } })
    if (auth.epoch === epoch && props.card.author.id === id) emit('followed', id, active)
  } catch (cause) { if (auth.epoch === epoch) followError.value = errorMessage(cause) }
  finally { followBusy.value = false }
}
async function share(): Promise<void> {
  const url = new URL('/', location.origin); url.searchParams.set('video', String(props.card.video.id))
  try { await navigator.clipboard.writeText(url.href); ui.toast('作品链接已复制。') }
  catch { shareURL.value = url.href }
}
</script>

<template>
  <aside class="interaction-rail" aria-label="作品互动">
    <div class="creator">
      <RouterLink class="creator-link" :to="'/users/' + card.author.id" :aria-label="'查看 ' + (card.author.display_name || card.author.username) + ' 的主页'">
        <span class="avatar avatar-small">{{ (card.author.display_name || card.author.username).slice(0, 1) }}</span>
        <strong>{{ card.author.display_name || card.author.username }}</strong>
      </RouterLink>
      <button v-if="auth.user?.id !== card.author.id" class="follow-control" :class="{ selected: following }" :disabled="followBusy" :aria-label="following ? '取消关注作者' : '关注作者'" @click="follow">
        <Icon :name="following ? 'Check' : 'Plus'" />{{ following ? '已关注' : '关注' }}
      </button>
    </div>
    <div class="video-info">
      <h1>{{ card.video.title }}</h1>
      <details v-if="card.video.description">
        <summary>{{ card.video.description }}</summary>
      </details>
      <time :datetime="new Date(card.video.published_at).toISOString()">{{ dateTime(card.video.published_at) }}</time>
    </div>
    <div class="actions">
    <button :class="{ selected: card.reaction.liked }" :disabled="reactions.busy.value.includes('like')" :aria-pressed="card.reaction.liked" aria-label="点赞" title="点赞" @click="reactions.toggle('like')"><span class="action-icon"><Icon name="Heart" /></span><span>{{ card.counts.likes }}</span></button>
    <button aria-label="查看评论" title="查看评论" @click="emit('comments')"><span class="action-icon"><Icon name="MessageCircle" /></span><span>{{ card.counts.comments }}</span></button>
    <button :class="{ selected: card.reaction.favorited }" :disabled="reactions.busy.value.includes('favorite')" :aria-pressed="card.reaction.favorited" aria-label="收藏" title="收藏" @click="reactions.toggle('favorite')"><span class="action-icon"><Icon name="Bookmark" /></span><span>{{ card.counts.favorites }}</span></button>
    <button aria-label="分享作品" title="分享作品" @click="share"><span class="action-icon"><Icon name="Forward" /></span><span>分享</span></button>
    </div>
    <p v-if="reactions.feedback.value || followError" class="rail-feedback" role="status">{{ followError || reactions.feedback.value }}</p>
    <label v-if="shareURL" class="share-fallback">复制链接<input :value="shareURL" readonly @focus="($event.target as HTMLInputElement).select()"></label>
  </aside>
</template>

<style scoped>
.interaction-rail { position: absolute; inset: auto 3.3% 28px; pointer-events: none; z-index: 3; text-shadow: 0 1px 5px #000; }
.interaction-rail > * { pointer-events: auto; }
.creator, .creator-link, .actions, button { display: flex; align-items: center; }
.creator { gap: 16px; margin-bottom: 7px; width: fit-content; max-width: 100%; }
.creator-link { min-width: 0; gap: 10px; }
.creator-link strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
button { color: inherit; background: transparent; border: none; gap: 4px; padding: 0; text-shadow: inherit; }
.follow-control { min-height: 36px; flex-shrink: 0; font-size: 14px; font-weight: 600; color: var(--accent); }
.follow-control.selected { color: #d1dbe2; }
.video-info { max-height: min(18dvh, 124px); overflow: auto; overscroll-behavior: contain; scrollbar-width: thin; }
.video-info, .creator { max-width: min(30%, 460px); }
h1 { font-size: 22px; margin: 0; line-height: 1.42; }
summary { font-size: 14px; line-height: 1.7; cursor: pointer; white-space: nowrap; text-overflow: ellipsis; overflow: hidden; color: #d6e2e8; }
details[open] summary { white-space: pre-wrap; overflow-wrap: anywhere; }
time { font-size: 12px; line-height: 1.8; color: #b0bfc7; }
.actions { position: absolute; right: 0; bottom: 10px; gap: 20px; }
.actions button { flex-direction: column; min-width: 44px; font-size: 13px; font-variant-numeric: tabular-nums; }
.action-icon { display: grid; place-items: center; width: 40px; height: 36px; font-size: 25px; transition: transform .18s; }
.actions button:hover .action-icon { transform: translateY(-3px); }
.actions .selected, button:hover, .creator-link:hover { color: var(--accent); }
.selected svg { fill: currentColor; }
.rail-feedback, .share-fallback { position: absolute; right: 0; bottom: 78px; width: fit-content; max-width: 260px; background: #10191ff5; padding: 12px; border: 1px solid var(--line); border-radius: 6px; font-size: 13px; margin: 0; }
@media(max-width: 920px), (max-height: 600px) {
  .interaction-rail { inset: auto 0 0; padding: 10px 14px; }
  .video-info, .creator { max-width: calc(100% - 72px); }
  .creator { margin-bottom: 3px; }
  h1 { font-size: 18px; }
  time { display: none; }
  .actions { flex-direction: column; bottom: max(90px, 18dvh); right: 8px; gap: 10px; filter: drop-shadow(0 1px 3px #000); }
  .actions button { font-size: 12px; gap: 1px; }
  .rail-feedback, .share-fallback { right: 64px; bottom: 130px; max-width: calc(100% - 78px); }
  .interaction-rail.landscape .actions { position: static; flex-direction: row; justify-content: space-between; margin-top: 8px; }
  .interaction-rail.landscape .actions button { flex-direction: row; }
  .landscape .video-info, .landscape .creator { max-width: 100%; }
  .landscape .action-icon { width: 28px; font-size: 21px; }
}
</style>
