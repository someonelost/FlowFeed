<script setup lang="ts">
import { ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { api, errorMessage } from '../api'
import { useAuthStore } from '../stores/auth'
import { useUIStore } from '../stores/ui'
import { useReactions } from '../composables/useReactions'
import type { Card } from '../types'

const props = defineProps<{ card: Card; following: boolean }>()
const emit = defineEmits<{ comments: []; followed: [active: boolean]; unfavorited: [id: number] }>()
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
    if (auth.epoch === epoch && props.card.author.id === id) emit('followed', active)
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
    <RouterLink class="creator-avatar" :to="'/users/' + card.author.id" :aria-label="'查看 ' + card.author.display_name + ' 的主页'">{{ (card.author.display_name || card.author.username).slice(0, 1) }}</RouterLink>
    <button v-if="auth.user?.id !== card.author.id" class="follow-control" :class="{ selected: following }" :disabled="followBusy" :aria-label="following ? '取消关注作者' : '关注作者'" @click="follow">{{ following ? '✓' : '＋' }}</button>
    <button :class="{ selected: card.reaction.liked }" :disabled="reactions.busy.value.includes('like')" :aria-pressed="card.reaction.liked" aria-label="点赞" @click="reactions.toggle('like')"><span class="action-icon">{{ card.reaction.liked ? '♥' : '♡' }}</span><span>{{ card.counts.likes }}</span></button>
    <button aria-label="查看评论" @click="emit('comments')"><span class="action-icon">☷</span><span>{{ card.counts.comments }}</span></button>
    <button :class="{ selected: card.reaction.favorited }" :disabled="reactions.busy.value.includes('favorite')" :aria-pressed="card.reaction.favorited" aria-label="收藏" @click="reactions.toggle('favorite')"><span class="action-icon">{{ card.reaction.favorited ? '◆' : '◇' }}</span><span>{{ card.counts.favorites }}</span></button>
    <button aria-label="分享作品" @click="share"><span class="action-icon">↗</span><span>分享</span></button>
    <p v-if="reactions.feedback.value || followError" class="rail-feedback" role="status">{{ followError || reactions.feedback.value }}</p>
    <label v-if="shareURL" class="share-fallback">复制链接<input :value="shareURL" readonly @focus="($event.target as HTMLInputElement).select()"></label>
  </aside>
</template>

<style scoped>
.interaction-rail { position: relative; display: flex; flex-direction: column; gap: 14px; align-items: center; padding: 10px 0; width: 62px; }
.creator-avatar { display: grid; place-items: center; width: 48px; height: 48px; border: 2px solid #c9b4aa; border-radius: 50%; background: #4d3c36; color: #ffae93; font-size: 20px; font-weight: 650; }
.interaction-rail button { position: relative; display: flex; align-items: center; flex-direction: column; gap: 3px; width: 56px; padding: 0; border: 0; background: none; color: #cbd0db; font-size: 11px; }
.interaction-rail .follow-control { width: 22px; height: 22px; border-radius: 50%; margin-top: -25px; margin-bottom: 5px; border: 2px solid #17191d; background: var(--accent); color: #171114; font-size: 18px; line-height: 17px; }
.action-icon { display: grid; place-items: center; width: 47px; height: 47px; border-radius: 50%; background: #262930; font-size: 30px; line-height: 1; }
.interaction-rail .selected { color: var(--accent); }
.interaction-rail .follow-control.selected { background: #3c414c; color: #e9ebf2; }
.rail-feedback { position: absolute; z-index: 8; right: 66px; bottom: 0; width: 220px; border: 1px solid var(--line); border-radius: 9px; padding: 10px; background: #24262eed; color: #ffaf95; font-size: 12px; }
.share-fallback { position: absolute; right: 65px; bottom: 0; width: 260px; padding: 14px; background: var(--surface); border: 1px solid var(--line); border-radius: 10px; }
</style>
