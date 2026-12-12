<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import Icon from '../components/Icon.vue'
import { dateTime } from '../format'
import { useUIStore } from '../stores/ui'
import { useFeed } from '../composables/useFeed'
import { FeedNavigation } from '../composables/feedNavigation'
import VideoPlayer from '../components/VideoPlayer.vue'
import InteractionRail from '../components/InteractionRail.vue'
import CommentsPanel from '../components/CommentsPanel.vue'

const ui = useUIStore(), feed = useFeed()
const { current, mode, error, expired, index, items, loading, hasMore } = feed
const player = ref<InstanceType<typeof VideoPlayer>>()
const commentsOpen = ref(false)
const muted = ref(true)
const root = ref<HTMLElement>()
const gesture = new FeedNavigation()
let touchX = 0, touchY = 0
const emptyTitle = computed(() => {
  switch (mode.value) {
    case 'following': return '关注的作者还没有新动态'
    case 'favorites': return '还没有收藏的作品'
    case 'hot': return '最近一小时暂无上榜作品'
    case 'latest': return '还没有公开作品'
    default: return '暂时没有新的推荐'
  }
})
const atEnd = computed(() => !hasMore.value && index.value + 1 >= items.value.length)
const adjacent = computed(() => [items.value[index.value - 1], items.value[index.value + 1]].filter(item => item && item.video.id !== current.value?.video.id))
function wheel(event: WheelEvent): void {
  if (commentsOpen.value || ui.authOpen) return
  if (Math.abs(event.deltaX) > Math.abs(event.deltaY)) return
  event.preventDefault()
  const multiplier = event.deltaMode === 1 ? 18 : event.deltaMode === 2 ? 500 : 1
  const direction = gesture.consume(event.deltaY * multiplier, performance.now())
  if (direction) void feed.advance(direction)
}
function touchStart(event: TouchEvent): void { const point = event.touches[0]; if (point) { touchX = point.clientX; touchY = point.clientY } }
function touchEnd(event: TouchEvent): void {
  const point = event.changedTouches[0]
  if (!point || commentsOpen.value || ui.authOpen) return
  const delta = touchY - point.clientY
  if (Math.abs(delta) >= 65 && Math.abs(delta) > Math.abs(point.clientX - touchX) * 1.5) void feed.advance(delta > 0 ? 1 : -1)
}
function keyboard(event: KeyboardEvent): void {
  const target = event.target as HTMLElement | null
  if (event.ctrlKey || event.altKey || event.metaKey || ui.authOpen || commentsOpen.value || target?.closest('input,textarea,select,[contenteditable=true],button,a')) return
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') { event.preventDefault(); void feed.advance(event.key === 'ArrowDown' ? 1 : -1) }
  else if (event.code === 'Space') { event.preventDefault(); player.value?.toggle() }
  else if (event.key.toLowerCase() === 'm') muted.value = !muted.value
  else if (event.key.toLowerCase() === 'f') player.value?.fullscreen()
}
function commentCountChanged(delta: number): void {
  if (current.value) current.value.counts.comments = Math.max(0,current.value.counts.comments+delta)
}
watch(() => current.value?.video.id, () => { commentsOpen.value = false })
watch(muted, value => { try { localStorage.setItem('flowfeed:muted', String(value)) } catch { /* Optional local preference. */ } })
onMounted(() => {
  try { muted.value = localStorage.getItem('flowfeed:muted') !== 'false' } catch { /* Keep muted autoplay. */ }
  document.addEventListener('keydown', keyboard)
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', keyboard)
  for (const video of root.value?.querySelectorAll<HTMLVideoElement>('.preload-video') || []) { video.pause(); video.removeAttribute('src'); video.load() }
})
</script>

<template>
  <section ref="root" class="feed-view">
    <div v-if="!current" class="feed-empty" role="status">
      <Icon name="Play" />
      <h1>{{ loading ? '正在加载…' : error ? '暂时没能加载作品' : hasMore ? '这一页没有可展示的作品' : emptyTitle }}</h1>
      <p v-if="error">{{ error }}</p>
      <button v-if="error" class="button primary" :disabled="loading" @click="feed.retry()">{{ expired ? '刷新列表' : '重新加载' }}</button>
      <button v-else-if="hasMore && !loading" class="button primary" @click="feed.loadMore()">继续加载</button>
      <RouterLink v-else-if="!loading" class="button primary" :to="mode === 'latest' ? '/publish' : '/latest'">{{ mode === 'latest' ? '发布第一条作品' : '浏览最新作品' }}</RouterLink>
    </div>
    <div v-else class="feed-workspace">
      <div class="watch-layout">
        <div class="watch-stage" @wheel="wheel" @touchstart.passive="touchStart" @touchend.passive="touchEnd">
          <VideoPlayer :key="current.video.id" ref="player" :card="current" :active="!ui.authOpen && !commentsOpen" :muted="muted" @muted="muted = $event" />
        </div>
        <InteractionRail :key="current.video.id" :card="current" :following="!!current.reaction.following" @followed="feed.followed" @unfavorited="feed.unfavorited" @comments="commentsOpen = !commentsOpen" />
        <footer class="stage-caption">
          <div class="video-info">
            <RouterLink :to="'/users/' + current.author.id">@{{ current.author.display_name || current.author.username }}</RouterLink>
            <time :datetime="new Date(current.video.published_at).toISOString()">{{ dateTime(current.video.published_at) }}</time>
            <h1>{{ current.video.title }}</h1>
            <details v-if="current.video.description" :key="current.video.id">
              <summary>{{ current.video.description }}</summary>
            </details>
          </div>
          <div class="step-controls">
            <button aria-label="刷新列表" title="刷新列表" :disabled="loading" @click="feed.reset()"><Icon name="RefreshCw" /></button>
            <button :disabled="index === 0" aria-label="上一条视频" title="上一条视频" @click="feed.advance(-1)"><Icon name="ChevronUp" /></button>
            <span>{{ index + 1 }} / {{ items.length }}{{ hasMore ? '+' : '' }}</span>
            <RouterLink v-if="atEnd && mode === 'feed'" to="/latest">看最新</RouterLink>
            <button v-else :disabled="atEnd || (loading && index + 1 === items.length)" aria-label="下一条视频" title="下一条视频" @click="feed.advance(1)"><Icon name="ChevronDown" /></button>
          </div>
        </footer>
      </div>
      <CommentsPanel :video-id="current.video.id" :open="commentsOpen" @close="commentsOpen = false" @changed="commentCountChanged" />
    </div>
    <p v-if="error && current" class="feed-error" role="alert">{{ error }} <button class="text-button" :disabled="loading" @click="feed.retry()">{{ expired ? '刷新列表' : '重试下一页' }}</button></p>
    <video v-for="item in adjacent" :key="item!.video.id" class="preload-video" :src="item!.video.media_path" preload="metadata" muted playsinline aria-hidden="true"></video>
  </section>
</template>

<style scoped>
.feed-view { display: flex; flex-direction: column; padding: 18px 24px; height: calc(100dvh - 68px); min-height: 400px; }
.feed-workspace { position: relative; display: flex; flex: 1; min-height: 0; gap: 20px; }
.watch-layout { display: grid; grid-template-columns: minmax(0, 1fr) auto; grid-template-rows: minmax(0, 1fr) auto; gap: 16px; min-width: 0; flex: 1; align-items: center; }
.watch-stage { position: relative; overflow: hidden; height: 100%; border-radius: 8px; background: #08090b; touch-action: pan-x; }
.stage-caption { display: flex; gap: 16px; justify-content: space-between; align-items: center; min-width: 0; }
.video-info { min-width: 0; max-height: 110px; overflow-y: auto; font-size: 14px; line-height: 1.55; overflow-wrap: anywhere; }
.video-info a { font-weight: 600; color: #ffab90; }
.video-info time { margin-left: 12px; color: #a4a8b3; font-size: 12px; }
.video-info h1 { font-size: 18px; margin: 4px 0 0; }
.video-info details { font-size: 13px; color: #bdc2ce; margin-top: 3px; }
.video-info summary { cursor: pointer; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.video-info details[open] summary { white-space: pre-wrap; }
.step-controls { display: flex; gap: 8px; align-items: center; white-space: nowrap; color: #bbc0ca; font-size: 13px; }
.step-controls button { display: grid; place-items: center; width: 40px; height: 40px; border: 0; border-radius: 50%; background: #24272d; font-size: 20px; }
.step-controls button:first-child { background: transparent; font-size: 17px; }
.step-controls button:hover:not(:disabled) { background: #353941; }
.step-controls a { color: var(--accent); padding: 10px 0; }
.feed-empty { display: grid; place-content: center; justify-items: center; gap: 15px; flex: 1; text-align: center; }
.feed-empty svg { font-size: 40px; color: var(--accent); }
.feed-empty h1 { font-size: 20px; margin: 0; }
.feed-error, .feed-empty p { color: #ffa990; font-size: 14px; }
.preload-video { display: none; }
@media(max-width: 900px), (max-height: 600px) {
  .watch-layout { grid-template-columns: minmax(0, 1fr); grid-template-rows: minmax(0,1fr) auto auto; gap: 8px; }
  .stage-caption { gap: 4px; }
  .video-info { font-size: 13px; max-height: 106px; }
  .video-info h1 { font-size: 15px; }
  .step-controls { gap: 2px; }
  .step-controls span { display: none; }
  .step-controls button { width: 36px; height: 36px; }
}
@media(max-width:720px) {
  .feed-view { height: calc(100dvh - 131px - env(safe-area-inset-bottom)); padding: 0 0 10px; min-height: 360px; }
  .watch-stage { border-radius: 0; }
  .stage-caption, .feed-error { padding: 0 12px; }
}
</style>
