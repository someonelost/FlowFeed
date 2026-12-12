<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
import { useUIStore } from '../stores/ui'
import { useFeed } from '../composables/useFeed'
import { FeedNavigation } from '../composables/feedNavigation'
import VideoPlayer from '../components/VideoPlayer.vue'
import InteractionRail from '../components/InteractionRail.vue'
import CommentsPanel from '../components/CommentsPanel.vue'

const auth = useAuthStore(), ui = useUIStore(), feed = useFeed()
const { current, mode, error, expired, index, items, loading, hasMore } = feed
const player = ref<InstanceType<typeof VideoPlayer>>()
const commentsOpen = ref(false), isPlaying = ref(false), following = ref(false)
const muted = ref(true)
const root = ref<HTMLElement>()
const gesture = new FeedNavigation()
let touchX = 0, touchY = 0
let authorRead: AbortController | undefined
const titles: Record<string, string> = { feed: '发现值得停留的瞬间', following: '关注，让精彩继续', hot: '此刻，正在被看见', favorites: '把喜欢的瞬间留住' }
const descriptions: Record<string, string> = { feed: '关注、互动、时间与热度共同参与排序，持续发现新内容。', following: '向下浏览更早的作品；刷新首屏可查看刚送达的动态。', hot: '最近一小时的真实热度，翻页期间保持同一份榜单。', favorites: '你的收藏，随时回来再看。' }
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
function followed(active: boolean): void {
  authorRead?.abort(); authorRead = undefined; following.value = active
  if (!active) feed.unfollowed()
}
function commentCountChanged(delta: number): void {
  if (current.value) current.value.counts.comments = Math.max(0,current.value.counts.comments+delta)
}
watch(() => current.value?.author.id, async authorID => {
  authorRead?.abort(); following.value = false
  if (!authorID || !auth.user || auth.user.id === authorID) return
  const epoch = auth.epoch, controller = new AbortController(); authorRead = controller
  try {
    const profile = await api<{ is_following: boolean }>('/users/' + authorID + '/profile', { signal: controller.signal })
    if (controller === authorRead && !controller.signal.aborted && epoch === auth.epoch && current.value?.author.id === authorID) following.value = profile.is_following
  } catch { /* Following state is refreshed on the next author; playback stays usable. */ }
}, { immediate: true })
watch(() => current.value?.video.id, () => { commentsOpen.value = false; isPlaying.value = false })
watch(muted, value => { try { localStorage.setItem('flowfeed:muted', String(value)) } catch { /* Optional local preference. */ } })
onMounted(() => {
  try { muted.value = localStorage.getItem('flowfeed:muted') !== 'false' } catch { /* Keep muted autoplay. */ }
  document.addEventListener('keydown', keyboard)
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', keyboard); authorRead?.abort()
  for (const video of root.value?.querySelectorAll<HTMLVideoElement>('.preload-video') || []) { video.pause(); video.removeAttribute('src'); video.load() }
})
</script>

<template>
  <section ref="root" class="feed-view">
    <header class="feed-heading"><div><p class="eyebrow">{{ mode === 'hot' ? 'TRENDING NOW' : mode === 'following' ? 'YOUR CREATORS' : mode === 'favorites' ? 'SAVED MOMENTS' : 'CURATED FOR YOU' }}</p><h1>{{ titles[mode] || titles.feed }}</h1><p class="feed-description">{{ descriptions[mode] }}</p></div><button class="button ghost small" :disabled="loading" @click="feed.reset()">↻ 刷新</button></header>
    <div v-if="!current" class="feed-empty" role="status">
      <span class="empty-mark" aria-hidden="true">{{ loading ? '◌' : '▷' }}</span>
      <h2>{{ loading ? '正在准备下一次发现' : error ? '暂时没能加载作品' : hasMore ? '这一页没有可展示的作品' : mode === 'following' ? '从关注第一位创作者开始' : mode === 'favorites' ? '还没有收藏的作品' : '新的故事，从你开始' }}</h2>
      <p>{{ error || (loading ? '正在获取真实内容，请稍候…' : '探索作品、记录生活，让每一次停留都有意义。') }}</p>
      <button v-if="error" class="button primary" :disabled="loading" @click="feed.retry()">{{ expired ? "刷新整份列表" : "重新加载" }}</button>
      <button v-else-if="hasMore && !loading" class="button primary" @click="feed.loadMore()">继续加载</button>
      <RouterLink v-else-if="!loading" class="button primary" :to="mode === 'following' || mode === 'favorites' ? '/' : '/publish'">{{ mode === 'following' || mode === 'favorites' ? '去发现作品' : '发布第一条作品' }}</RouterLink>
    </div>
    <div v-else class="feed-workspace">
      <div class="watch-layout">
        <div class="watch-stage" @wheel="wheel" @touchstart.passive="touchStart" @touchend.passive="touchEnd">
          <VideoPlayer :key="current.video.id" ref="player" :card="current" :active="!ui.authOpen && !commentsOpen" :muted="muted" @playing="isPlaying = $event" @muted="muted = $event" />
          <div class="stage-chip"><span class="live-circle"></span>{{ mode === 'hot' ? '一小时热榜' : mode === 'following' ? '关注动态' : mode === 'favorites' ? '我的收藏' : '正在发现' }}</div>
          <div class="stage-caption"><RouterLink :to="'/users/' + current.author.id">@{{ current.author.display_name || current.author.username }}</RouterLink><h2>{{ current.video.title }}</h2><p v-if="current.video.description">{{ current.video.description }}</p></div>
        </div>
        <InteractionRail :key="current.video.id" :card="current" :following="following" @followed="followed" @unfavorited="feed.unfavorited" @comments="commentsOpen = !commentsOpen" />
        <div class="step-controls"><button :disabled="index === 0" aria-label="上一条视频" @click="feed.advance(-1)">↑</button><button :disabled="loading || (!hasMore && index + 1 >= items.length)" aria-label="下一条视频" @click="feed.advance(1)">↓</button></div>
      </div>
      <CommentsPanel :video-id="current.video.id" :open="commentsOpen" @close="commentsOpen = false" @changed="commentCountChanged" />
    </div>
    <footer v-if="current" class="feed-footer"><div><button class="player-tool" :aria-label="isPlaying ? '暂停当前视频' : '播放当前视频'" @click="player?.toggle()">{{ isPlaying ? 'Ⅱ' : '▷' }}</button><button class="player-tool" :aria-label="muted ? '开启声音' : '静音'" @click="muted = !muted">{{ muted ? '声音关' : '声音开' }}</button><button class="player-tool" aria-label="全屏播放" @click="player?.fullscreen()">全屏 ↗</button></div><p><kbd>↑</kbd><kbd>↓</kbd>切换 <span>·</span> <kbd>空格</kbd>播放 / 暂停</p><span class="feed-position">{{ index + 1 }} / {{ items.length }}{{ hasMore ? '+' : '' }}</span></footer>
    <p v-if="error && current" class="feed-error" role="alert">{{ error }} <button class="text-button" :disabled="loading" @click="feed.retry()">{{ expired ? "刷新整份列表" : "重试下一页" }}</button></p>
    <video v-for="item in adjacent" :key="item!.video.id" class="preload-video" :src="item!.video.media_path" preload="metadata" muted playsinline aria-hidden="true"></video>
  </section>
</template>

<style scoped>
.feed-view { display: flex; flex-direction: column; padding: 25px 32px 18px; height: calc(100dvh - 80px); min-height: 590px; }
.feed-heading { display: flex; justify-content: space-between; gap: 16px; align-items: center; margin-bottom: 22px; flex-shrink: 0; }.feed-heading h1 { font-size: clamp(20px,2.3vw,29px); margin: 8px 0; }.feed-heading .eyebrow { margin: 0; }.feed-description { font-size: 11px; color: var(--muted); margin: 0; line-height: 1.7; }
.feed-workspace { position: relative; display: flex; flex: 1; min-height: 0; gap: 20px; }
.watch-layout { position: relative; display: flex; gap: 18px; justify-content: center; align-items: center; min-width: 0; flex: 1; }
.watch-stage { position: relative; overflow: hidden; height: 100%; max-width: 100%; flex: 1; border: 1px solid #2b2c34; border-radius: 17px; background: #08090b; touch-action: pan-x; }
.stage-chip { pointer-events: none; position: absolute; left: 20px; top: 18px; display: flex; align-items: center; gap: 7px; padding: 5px 9px; border: 1px solid #ffffff22; border-radius: 5px; background: #10111488; font-size: 10px; color: #e0e3eb; backdrop-filter: blur(8px); }.live-circle { width: 5px; height: 5px; border-radius: 50%; background: var(--accent); }
.stage-caption { pointer-events: none; position: absolute; bottom: 56px; left: 0; right: 0; padding: 55px 24px 14px; background: linear-gradient(transparent,#000a); }.stage-caption a { pointer-events: auto; font-size: 14px; font-weight: 650; text-shadow: 0 1px 4px #000; }.stage-caption h2 { margin: 8px 0 4px; font-size: 16px; line-height: 1.5; color: #f0f0f4; }.stage-caption p { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; color: #c4c7d1; margin: 5px 0 0; font-size: 12px; line-height: 1.7; }
.step-controls { display: flex; flex-direction: column; gap: 10px; }.step-controls button { display: grid; place-items: center; width: 35px; height: 35px; border: 1px solid #343842; border-radius: 50%; background: #21242b; font-size: 19px; }
.feed-footer { display: flex; justify-content: space-between; align-items: center; gap: 10px; color: #666f80; font-size: 10px; padding: 15px 0 0; }.feed-footer > div { display: flex; gap: 7px; }.feed-footer p { margin: 0; }.feed-footer kbd { display: inline-block; min-width: 17px; padding: 0 4px; margin-right: 3px; border: 1px solid #333743; border-radius: 3px; color: #a1a9b8; font: inherit; }.feed-footer p > span { margin: 0 8px; }.player-tool { border: 0; padding: 4px 7px; background: none; color: #9ca4b5; font-size: 11px; }.feed-position { margin-right: 8px; }
.feed-empty { display: flex; flex-direction: column; justify-content: center; align-items: center; gap: 8px; flex: 1; min-height: 350px; border: 1px dashed #343842; border-radius: 18px; background: radial-gradient(ellipse at 50% 20%,#292326,#15171c 65%); text-align: center; padding: 30px; }.feed-empty h2 { font-size: 21px; margin: 8px 0; }.feed-empty p { font-size: 13px; color: var(--muted); line-height: 1.8; max-width: 480px; }.empty-mark { font-size: 56px; color: #dc8c72; }.feed-error { color: #ffa990; font-size: 12px; }.preload-video { display: none; }
@media(min-width:1600px) { .watch-stage { max-width: 1000px; } }
@media(max-width:900px) { .feed-view { padding: 22px 18px 14px; }.feed-heading { margin-bottom: 18px; }.watch-layout { gap: 10px; }.step-controls { display: none; }.stage-caption { padding-left: 17px; padding-right: 17px; }.feed-footer p { display: none; } }
@media(max-width:720px) { .feed-view { height: calc(100dvh - 131px); min-height: 450px; padding: 15px 12px 12px; }.feed-heading { margin-bottom: 12px; }.feed-heading h1 { font-size: 18px; }.feed-description { display: none; }.feed-heading .eyebrow { font-size: 8px; letter-spacing: 1.4px; }.watch-layout { gap: 0; }.watch-stage { border-radius: 12px; }.watch-layout :deep(.interaction-rail) { position: absolute; right: 8px; bottom: 80px; width: 48px; gap: 9px; }.watch-layout :deep(.action-icon) { width: 39px; height: 39px; background: #16181c77; backdrop-filter: blur(5px); }.stage-caption { padding-right: 64px; }.stage-caption h2 { font-size: 14px; }.stage-chip { left: 13px; top: 12px; }.feed-footer { padding-top: 8px; }.watch-layout :deep(.creator-avatar) { width: 39px; height: 39px; }.watch-layout :deep(.follow-control) { margin-top: -19px; }.watch-layout :deep(.rail-feedback) { right: 45px; } }
</style>
