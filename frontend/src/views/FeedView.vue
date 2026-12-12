<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import Icon from '../components/Icon.vue'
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
const clean = ref(false)
const wide = ref(false)
const aspect = ref(9 / 16)
const tint = ref('')
const direction = ref(1)
const desktop = ref(false)
let screen: MediaQueryList | undefined
function resize(): void { desktop.value = !!screen?.matches }
function frame(ratio: number, color: string): void {
  if (!Number.isFinite(ratio) || ratio <= 0) return
  aspect.value = ratio
  wide.value = ratio >= 0.9
  tint.value = color
}
const wings = computed(() => {
  if (!desktop.value || clean.value || commentsOpen.value) return []
  const pos = index.value, count = items.value.length
  const left = pos > 0 ? pos - 1 : 2
  const right = pos + 1 < count ? pos + 1 : pos - 2
  return [left, right].flatMap((at, side) => {
    const card = items.value[at]
    return card && at !== pos ? [{ card, at, side }] : []
  })
})
function parallax(e: PointerEvent): void {
  if (e.pointerType !== 'mouse' || !wings.value.length) return
  const planes = e.currentTarget as HTMLElement
  planes.style.setProperty('--shift-x', (e.clientX / window.innerWidth - .5) * 26 + 'px')
  planes.style.setProperty('--shift-y', (e.clientY / window.innerHeight - .5) * 14 + 'px')
}
function advance(step: -1 | 1): void {
  direction.value = step
  void feed.advance(step)
}
function jump(at: number, side: number): void {
  direction.value = side === 0 ? -1 : 1
  feed.select(at)
}
function wheel(event: WheelEvent): void {
  if (commentsOpen.value || ui.authOpen || event.ctrlKey || (event.target as HTMLElement).closest('.video-info')) return
  if (Math.abs(event.deltaX) > Math.abs(event.deltaY)) return
  event.preventDefault()
  const multiplier = event.deltaMode === 1 ? 18 : event.deltaMode === 2 ? 500 : 1
  const step = gesture.consume(event.deltaY * multiplier, performance.now())
  if (step) advance(step)
}
function touchStart(event: TouchEvent): void { const point = event.touches[0]; if (point) { touchX = point.clientX; touchY = point.clientY } }
function touchEnd(event: TouchEvent): void {
  const point = event.changedTouches[0]
  if (!point || commentsOpen.value || ui.authOpen) return
  const delta = touchY - point.clientY
  if (Math.abs(delta) >= 65 && Math.abs(delta) > Math.abs(point.clientX - touchX) * 1.5) advance(delta > 0 ? 1 : -1)
}
function keyboard(event: KeyboardEvent): void {
  const target = event.target as HTMLElement | null
  if (event.key === 'Escape' && clean.value) { clean.value = false; return }
  if (event.ctrlKey || event.altKey || event.metaKey || ui.authOpen || commentsOpen.value || target?.closest('input,textarea,select,[contenteditable=true],summary,video')) return
  if (target?.closest('button,a') && !(target.closest('.step-controls') && event.key.startsWith('Arrow'))) return
  if (['ArrowDown', 'ArrowRight', 'ArrowUp', 'ArrowLeft'].includes(event.key)) {
    event.preventDefault()
    advance(event.key === 'ArrowDown' || event.key === 'ArrowRight' ? 1 : -1)
  }
  else if (event.code === 'Space') { event.preventDefault(); player.value?.toggle() }
  else if (event.key.toLowerCase() === 'm') muted.value = !muted.value
  else if (event.key.toLowerCase() === 'f') player.value?.fullscreen()
}
function commentCountChanged(delta: number): void {
  if (current.value) current.value.counts.comments = Math.max(0,current.value.counts.comments+delta)
}
watch(() => current.value?.video.id, () => {
  commentsOpen.value = false
  tint.value = ''
  if (!current.value) clean.value = false
})
watch(muted, value => { try { localStorage.setItem('flowfeed:muted', String(value)) } catch { /* Optional local preference. */ } })
onMounted(() => {
  screen = window.matchMedia?.('(min-width: 921px) and (min-height: 601px)')
  screen?.addEventListener('change', resize)
  resize()
  try { muted.value = localStorage.getItem('flowfeed:muted') !== 'false' } catch { /* Keep muted autoplay. */ }
  document.addEventListener('keydown', keyboard)
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', keyboard)
  screen?.removeEventListener('change', resize)
})
</script>

<template>
  <section :class="['feed-view', { wide, clean, discussing: commentsOpen }]" :style="{ '--tint': tint || '#226477', '--aspect': aspect }">
    <div v-if="!current" class="feed-empty" role="status">
      <Icon name="Play" />
      <h1>{{ loading ? '正在加载…' : error ? '暂时没能加载作品' : hasMore ? '这一页没有可展示的作品' : emptyTitle }}</h1>
      <p v-if="error">{{ error }}</p>
      <button v-if="error" class="button primary" :disabled="loading" @click="feed.retry()">{{ expired ? '刷新列表' : '重新加载' }}</button>
      <button v-else-if="hasMore && !loading" class="button primary" @click="feed.loadMore()">继续加载</button>
      <RouterLink v-else-if="!loading" class="button primary" :to="mode === 'latest' ? '/publish' : '/latest'">{{ mode === 'latest' ? '发布第一条作品' : '浏览最新作品' }}</RouterLink>
    </div>
    <div v-else class="feed-workspace">
      <div class="watch-layout" @pointermove="parallax" @wheel="wheel" :inert="commentsOpen && !desktop">
        <div v-if="wings.length" class="planes">
          <button v-for="{ card, at, side } in wings" :key="card.video.id" class="wing" :class="side ? 'right' : 'left'"
            :aria-label="'切换到 ' + card.video.title" @click="jump(at, side)">
            <img v-if="card.video.cover_path" :src="card.video.cover_path" alt="">
            <video v-else :src="card.video.media_path" preload="metadata" muted playsinline tabindex="-1" aria-hidden="true"></video>
            <span><strong>{{ card.video.title }}</strong><small>@{{ card.author.display_name || card.author.username }}</small></span>
          </button>
        </div>
        <div :key="current.video.id" class="watch-stage" :class="{ reverse: direction < 0 }" @touchstart.passive="touchStart" @touchend.passive="touchEnd">
          <VideoPlayer ref="player" :card="current" :active="!ui.authOpen && !commentsOpen" :muted="muted" @muted="muted = $event" @frame="frame" />
        </div>
        <InteractionRail v-show="!clean" :key="current.video.id" :card="current" :class="{ landscape: wide }" :following="!!current.reaction.following"
          @followed="feed.followed" @unfavorited="feed.unfavorited" @comments="commentsOpen = !commentsOpen" />
        <div v-show="!commentsOpen" class="step-controls">
          <button v-if="!clean" aria-label="刷新列表" title="刷新列表" :disabled="loading" @click="feed.reset()"><Icon name="RefreshCw" /></button>
          <button :disabled="index === 0" aria-label="上一条视频" title="上一条视频" @click="advance(-1)"><Icon name="ArrowLeft" /></button>
          <span>{{ String(index + 1).padStart(2, '0') }} / {{ String(items.length).padStart(2, '0') }}{{ hasMore ? '+' : '' }}</span>
          <RouterLink v-if="atEnd && mode === 'feed'" to="/latest">看最新</RouterLink>
          <button v-else :disabled="atEnd || (loading && index + 1 === items.length)" aria-label="下一条视频" title="下一条视频" @click="advance(1)"><Icon name="ArrowRight" /></button>
          <button :aria-label="clean ? '退出清屏' : '清屏'" :title="clean ? '退出清屏' : '清屏'" @click="clean = !clean"><Icon :name="clean ? 'Minimize2' : 'Scan'" /></button>
        </div>
      </div>
      <CommentsPanel :video-id="current.video.id" :open="commentsOpen" @close="commentsOpen = false" @changed="commentCountChanged" />
    </div>
    <p v-if="error && current" class="feed-error" role="alert">{{ error }} <button class="text-button" :disabled="loading" @click="feed.retry()">{{ expired ? '刷新列表' : '重试下一页' }}</button></p>
  </section>
</template>

<style scoped>
.feed-view {
  position: relative; height: var(--viewport); min-height: 320px; overflow: hidden;
  background: #070b0e; isolation: isolate;
}
.feed-view::before {
  content: ""; position: absolute; inset: 0; z-index: -1;
  background: linear-gradient(112deg, #070d11 0%, color-mix(in srgb, var(--tint) 24%, #060b10) 46%, #092129 95%);
  mask-image: linear-gradient(#000, #000 52%, transparent);
}
.feed-workspace { display: flex; height: 100%; }
.watch-layout { position: relative; min-width: 0; flex: 1; display: grid; place-items: center; padding: 16px 0 60px; }
.watch-stage {
  position: relative; overflow: hidden; border-radius: 7px; touch-action: pan-x;
  height: 100%; max-height: calc(var(--viewport) - 76px); aspect-ratio: var(--aspect); max-width: 36vw;
  box-shadow: 0 0 0 1px #baffff38, 0 20px 60px #0009;
  animation: arrive .37s cubic-bezier(.22,.8,.23,1);
}
.reverse { --from: -60px; }
@keyframes arrive { from { transform: translateX(var(--from,60px)) scale(.94); opacity: .5; } }
.planes { position: absolute; inset: 0; transform: translate(var(--shift-x,0px),var(--shift-y,0px)); transition: transform .3s ease-out; }
.wing {
  position: absolute; top: 12%; width: 26%; height: 59%; padding: 0; background: #14252b;
  border: 1px solid #ffffff29; border-radius: 6px; overflow: hidden; box-shadow: 0 20px 42px #0008;
  transform: perspective(1100px) rotateY(var(--angle)); transition: filter .25s, translate .25s; filter: brightness(.74);
}
.left { left: 4%; --angle: 26deg; }
.right { right: 4%; --angle: -26deg; }
.wing:hover, .wing:focus-visible { translate: 0 -7px; filter: brightness(1); }
.wing img, .wing video { width: 100%; height: 100%; object-fit: cover; pointer-events: none; }
.wing span { position: absolute; inset: auto 0 0; display: grid; padding: 70px 20px 22px; text-align: left; background: linear-gradient(transparent,#000d); }
.wing strong, .wing small { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.wing strong { font-size: 17px; }
.wing small { margin-top: 6px; color: #ddd; }
.step-controls { position: absolute; bottom: 9px; display: flex; align-items: center; gap: 5px; font: 14px Bahnschrift, sans-serif; color: #c8d6dc; }
.step-controls span { padding-inline: 5px; font-variant-numeric: tabular-nums; }
.step-controls button { display: grid; place-items: center; width: 40px; height: 40px; border: 0; border-radius: 50%; background: none; font-size: 21px; }
.step-controls button:first-child, .step-controls button:last-child { font-size: 17px; }
.step-controls button:hover:enabled { color: var(--accent); background: #ffffff12; }
.step-controls a { color: var(--accent); padding: 8px 0; }
.wide .watch-layout { padding-bottom: 155px; }
.wide .watch-stage { width: 75%; max-width: none; height: auto; max-height: calc(var(--viewport) - 171px); }
.wide .wing { width: 21%; height: 56%; top: 11%; }
.wide .left { left: -11%; }
.wide .right { right: -11%; }
.wide .wing span { display: none; }
.clean .watch-layout { padding-bottom: 55px; }
.clean .watch-stage { width: 100%; height: 100%; max-width: 100%; max-height: calc(var(--viewport) - 70px); aspect-ratio: auto; }
.feed-empty { height: 100%; display: grid; place-content: center; justify-items: center; gap: 18px; text-align: center; padding: 18px; }
.feed-empty svg { font-size: 40px; color: var(--accent); }
.feed-empty h1 { font-size: 20px; margin: 0; }
.feed-error, .feed-empty p { color: #ffa990; font-size: 14px; }
.feed-error { position: absolute; z-index: 5; top: 10px; left: 50%; transform: translateX(-50%); padding: 12px; background: var(--surface); }
@media (min-width:921px) and (min-height:601px) {
  .wide .step-controls { bottom: 12px; }
  .wide :deep(.video-info) { max-width: 36%; max-height: 86px; }
  .wide :deep(h1) { font-size: 18px; }
  .discussing .watch-layout { padding-bottom: 165px; }
  .discussing .watch-stage { max-height: calc(var(--viewport) - 180px); max-width: 95%; }
  .discussing :deep(.video-info) { max-width: 52%; max-height: 84px; }
  .discussing :deep(.actions) { gap: 8px; }
  .discussing :deep(.creator) { max-width: 55%; }
}
@media(max-width:920px), (max-height:600px) {
  .watch-layout, .wide .watch-layout { padding: 0; display: flex; flex-direction: column; }
  .watch-stage, .wide .watch-stage, .clean .watch-stage { width: 100%; max-width: 100%; height: auto; max-height: none; flex: 1; border-radius: 0; aspect-ratio: auto; }
  .wide .watch-stage { background: transparent; box-shadow: none; }
  .step-controls { top: 8px; bottom: auto; gap: 2px; background: #03090c94; border-radius: 6px; }
  .step-controls button { width: 36px; height: 36px; }
  .watch-layout :deep(.interaction-rail) { position: relative; width: 100%; flex-shrink: 0; }
  .watch-layout :deep(.video-info) { max-height: 76px; }
  .watch-layout :deep(.interaction-rail:not(.landscape) .actions) { bottom: calc(100% + 65px); }
  .watch-layout :deep(.interaction-rail:not(.landscape) .actions button) { text-shadow: 0 1px 4px #000, 0 0 5px #000; }
  .watch-layout :deep(.interaction-rail:not(.landscape) .action-icon) { background: #04090c66; border-radius: 50%; }
  .clean .watch-layout { padding: 0; }
}
@media(prefers-reduced-motion:reduce) {
  .planes { transform: none; }
}
@media(max-height:600px) {
  .watch-layout :deep(.interaction-rail) { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; padding-block: 4px; }
  .watch-layout :deep(.interaction-rail .actions) { position: static; flex-direction: row; margin: 0; margin-left: auto; }
  .watch-layout :deep(.actions button) { flex-direction: row; }
  .watch-layout :deep(.video-info) { max-height: 42px; }
}
</style>
