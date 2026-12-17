<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, RouterLink, useRoute } from 'vue-router'
import Icon from '../components/Icon.vue'
import { useUIStore } from '../stores/ui'
import { useFeed } from '../composables/useFeed'
import { useDeckGesture } from '../composables/useDeckGesture'
import VideoPlayer from '../components/VideoPlayer.vue'
import InteractionRail from '../components/InteractionRail.vue'
import CommentsPanel from '../components/CommentsPanel.vue'

const route = useRoute()
const ui = useUIStore(), feed = useFeed()
const { current, mode, error, expired, index, items, loading, hasMore } = feed
const players = ref<InstanceType<typeof VideoPlayer>[]>([])
const player = computed(() => players.value[0])
onBeforeRouteLeave(() => feed.save(player.value?.position?.() ?? 0, history.state?.position))
const commentsOpen = ref(false)
let returnFocus: HTMLElement | null = null
function toggleComments() {
  if (!commentsOpen.value) returnFocus = document.activeElement as HTMLElement
  commentsOpen.value = !commentsOpen.value
  if (!commentsOpen.value) requestAnimationFrame(() => returnFocus?.focus({ preventScroll: true }))
}
const channel = computed(() => {
  switch (mode.value) {
    case 'hot': return '一小时热榜'
    case 'following': return '关注动态'
    case 'favorites': return '我的收藏'
    case 'latest': return '最新发布'
    default: return '为你推荐'
  }
})
const muted = ref(true)
const deck = ref<HTMLElement>()
const tools = ref<HTMLDetailsElement>()
const gesture = useDeckGesture(deck, advance)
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
const finished = ref(false)
const position = computed(() => String(feed.offset.value + index.value + 1).padStart(2, '0'))
const connection = (navigator as Navigator & { connection?: { saveData?: boolean; effectiveType?: string } }).connection
const previewVideo = !connection?.saveData && !['slow-2g', '2g'].includes(connection?.effectiveType ?? '')
const wide = ref(false)
const aspect = ref(9 / 16)
const tint = ref('')
const desktop = ref(false)
const backwards = ref(false)
let screen: MediaQueryList | undefined
function resize(): void { desktop.value = !!screen?.matches }
function frame(ratio: number, color: string): void {
  if (!Number.isFinite(ratio) || ratio <= 0) return
  aspect.value = ratio
  wide.value = ratio >= 0.9
  tint.value = color
}
const slides = computed(() => {
  const pos = index.value
  const positions = desktop.value && !clean.value && !commentsOpen.value
    ? [pos - 1, pos, pos + 1]
    : [-1, pos, -1]
  return positions.flatMap((at, slot) => {
    const card = items.value[at]
    return card ? [{ card, at, slot }] : []
  })
})
function closeMenu(): void {
  if (tools.value) tools.value.open = false
}
function toggleClean(): void {
  closeMenu()
  clean.value = !clean.value
}
function advance(step: -1 | 1): void {
  if (commentsOpen.value || ui.authOpen || tools.value?.open) return
  backwards.value = step < 0
  if (step > 0 && atEnd.value) { ui.toast('已经是最后一条，可刷新列表。'); return }
  void feed.advance(step)
}
function keyboard(event: KeyboardEvent): void {
  const target = event.target as HTMLElement | null
  if (event.key === 'Escape' && tools.value?.open) { closeMenu(); return }
  if (event.key === 'Escape' && clean.value) { clean.value = false; return }
  if (event.ctrlKey || event.altKey || event.metaKey || ui.authOpen || commentsOpen.value || target?.closest('input,textarea,select,[contenteditable=true],summary,video')) return
  if (target?.closest('button,a') && !target.closest('.wing')) return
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
  closeMenu()
  commentsOpen.value = false
  finished.value = false
  tint.value = ''
  if (!current.value) clean.value = false
})
watch(muted, value => { try { localStorage.setItem('strata:muted', String(value)) } catch { /* Optional local preference. */ } })
onMounted(() => {
  screen = window.matchMedia?.('(min-width: 921px) and (min-height: 601px)')
  screen?.addEventListener('change', resize)
  resize()
  try { muted.value = localStorage.getItem('strata:muted') !== 'false' } catch { /* Keep muted autoplay. */ }
  document.addEventListener('keydown', keyboard)
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', keyboard)
  screen?.removeEventListener('change', resize)
})
</script>

<template>
  <section :class="['feed-view', { wide, clean, discussing: commentsOpen }]" :style="{ '--tint': tint || '#226477', '--aspect': aspect }">
    <div v-if="!clean" class="light-field" aria-hidden="true"></div>
    <div v-if="!current && loading" class="film-loader" role="status"><span>正在加载作品…</span></div>
    <div v-else-if="!current" class="feed-empty" role="status">
      <Icon name="Play" />
      <h1>{{ loading ? '正在加载…' : error ? '暂时没能加载作品' : hasMore ? '这一页没有可展示的作品' : emptyTitle }}</h1>
      <p v-if="error">{{ error }}</p>
      <p v-else-if="mode === 'feed' && !hasMore">推荐会跳过近期看过的作品。想重温之前的内容，可以按发布时间浏览。</p>
      <button v-if="error" class="button primary" :disabled="loading" @click="feed.retry()">{{ expired ? '刷新列表' : '重新加载' }}</button>
      <button v-else-if="hasMore && !loading" class="button primary" @click="feed.loadMore()">继续加载</button>
      <RouterLink v-else-if="!loading" class="button primary" :to="mode === 'latest' ? '/publish' : '/latest'">{{ mode === 'latest' ? '发布第一条作品' : '浏览最新作品' }}</RouterLink>
    </div>
    <div v-else class="feed-workspace">
      <div ref="deck" class="watch-layout" :class="{ dragging: gesture.dragging.value, backwards }" :inert="commentsOpen && !desktop"
        @pointerdown="gesture.start" @pointermove="gesture.move" @pointerup="gesture.finish"
        @pointercancel="gesture.finish" @lostpointercapture.self="gesture.finish" @pointerleave="gesture.finish"
        @click.capture="gesture.click" @wheel="gesture.wheel">
        <div v-if="!clean && !commentsOpen && (desktop || mode === 'hot')" class="channel-stamp">
          <span class="signal" aria-hidden="true"></span>{{ channel }}
          <b v-if="mode === 'hot'">#{{ feed.offset.value + index + 1 }}</b>
        </div>
        <div v-if="!clean && desktop && !commentsOpen" class="transport" aria-label="切换作品">
          <button aria-label="上一条" :disabled="!index" @click="advance(-1)"><Icon name="ChevronDown" /></button>
          <output aria-label="当前作品序号">{{ position }}</output>
          <button :aria-label="atEnd ? '刷新列表' : '下一条'" @click="atEnd ? feed.reset() : advance(1)">
            <Icon :name="atEnd ? 'RefreshCw' : 'ChevronDown'" />
          </button>
        </div>
        <div v-if="finished && !clean && !commentsOpen && !error" class="end-mark">
          <button v-if="!atEnd" :disabled="loading" @click="advance(1)">下一条 <Icon name="ChevronDown" /></button>
          <RouterLink v-else-if="mode === 'feed'" to="/latest">浏览最新作品</RouterLink>
          <button v-else :disabled="loading" @click="feed.reset()"><Icon name="RefreshCw" /> 刷新列表</button>
        </div>
        <div v-for="{ card, at, slot } in slides" :key="card.video.id" class="film"
          :class="slot === 1 ? 'watch-stage' : slot === 0 ? 'left' : 'right'">
          <VideoPlayer v-if="slot === 1" ref="players"
            :recommended="mode === 'feed' && card.video.id !== Number(route.query.video)"
            :card="card" :resume="feed.resume.value" :active="!ui.authOpen && !commentsOpen" :muted="muted"
            @finished="finished = $event" @muted="muted = $event" @frame="frame" />
          <button v-else class="wing" :aria-label="'切换到 ' + card.video.title" @click="feed.select(at)">
            <img v-if="card.video.cover_path" :src="card.video.cover_path" alt="" draggable="false">
            <video v-else-if="previewVideo" :src="card.video.media_path" preload="metadata" muted playsinline tabindex="-1" aria-hidden="true"></video>
            <span><em>{{ slot === 0 ? '上一条' : '接下来' }}</em><strong>{{ card.video.title }}</strong><small>@{{ card.author.display_name || card.author.username }}</small></span>
          </button>
        </div>
        <InteractionRail v-show="!clean" :key="mode" :card="current" :class="{ landscape: wide }" :following="!!current.reaction.following"
          @comments="toggleComments" />
        <details v-if="!commentsOpen" ref="tools" class="tools-menu" @focusout="!tools?.contains($event.relatedTarget as Node | null) && closeMenu()">
          <summary aria-label="更多操作" title="更多操作"><Icon name="Ellipsis" /></summary>
          <div>
            <template v-if="!desktop && !clean">
              <button :disabled="!index" @click="closeMenu(); advance(-1)"><Icon name="ChevronDown" class="up" />上一条</button>
              <button :disabled="atEnd || feed.switching.value" @click="closeMenu(); advance(1)"><Icon name="ChevronDown" />下一条</button>
            </template>
            <button :disabled="loading" @click="closeMenu(); feed.reset()"><Icon name="RefreshCw" />刷新列表</button>
            <button @click="toggleClean"><Icon :name="clean ? 'Minimize2' : 'Scan'" />{{ clean ? '退出清屏' : '清屏' }}</button>
            <RouterLink v-if="atEnd && mode === 'feed'" to="/latest">看最新</RouterLink>
          </div>
        </details>
      </div>
      <CommentsPanel :video-id="current.video.id" :open="commentsOpen" @close="toggleComments" @changed="commentCountChanged" />
    </div>
    <p v-if="error && current" class="feed-error" role="alert">{{ error }} <button class="text-button" :disabled="loading" @click="feed.retry()">{{ expired ? '刷新列表' : '重试下一页' }}</button></p>
  </section>
</template>

<style scoped>
.feed-view {
  position: relative; height: var(--viewport); min-height: 320px; overflow: clip;
  background: #050709; isolation: isolate;
}
.feed-view::before {
  content: ""; position: absolute; inset: 0; z-index: -1;
  background: radial-gradient(ellipse at 50% 36%, color-mix(in srgb, var(--tint) 32%, #06111a), #080e16 72%);
  mask-image: linear-gradient(#000, #000 52%, transparent);
}
.feed-workspace { display: flex; height: 100%; }
.watch-layout {
  --height: calc(var(--viewport) - 90px);
  --width: min(37vw, var(--height) * var(--aspect));
  --lift: 0px;
  position: relative; min-width: 0; flex: 1; isolation: isolate; touch-action: pinch-zoom;
}
.film {
  --x: 0px;
  --y: 0px;
  --turn: 0deg;
  --cut: 13px;
  --corners: polygon(var(--cut) 0, 100% 0, 100% calc(100% - var(--cut)), calc(100% - var(--cut)) 100%, 0 100%, 0 var(--cut));
  position: absolute; top: 50%; left: 50%; width: var(--width); height: var(--height);
  transform: translate(-50%, -50%) translate(calc(var(--x) + var(--drag, 0px)), var(--y)) perspective(1100px) rotateY(var(--turn));
  transition: transform .36s cubic-bezier(.2,.8,.18,1), width .5s ease, height .5s ease, filter .42s, z-index .45s;
  user-select: none; filter: drop-shadow(0 16px 32px #0008); z-index: 2;
}
.film::before, .film::after {
  content: ""; position: absolute; pointer-events: none; clip-path: var(--corners);
}
.film::before {
  inset: -2px; background: linear-gradient(135deg,#a4fff6 1%,#58eae16b 11%,#ddffff27 32%,#ddffff21 66%,#38cce575 92%,#bcfff9);
}
.film::after {
  inset: -6px; background: linear-gradient(135deg, var(--accent) 0 28px, transparent 29px calc(100% - 29px),var(--accent) calc(100% - 28px));
  z-index: -1;
}
.watch-stage :deep(.video-player), .wing { clip-path: var(--corners); background: #05080a; }
.film.left, .film.right {
  --gap: min(34vw, calc(var(--width) / 2 + 16vw));
  --y: calc(-6dvh + var(--lift));
  width: 22vw; height: 51%; z-index: 1; filter: brightness(.72) drop-shadow(0 14px 24px #0008);
}
.left { --x: calc(-1 * var(--gap) + var(--shift, 0px)); --turn: 32deg; }
.right { --x: calc(var(--gap) + var(--shift, 0px)); --turn: -32deg; }
.left::after, .right::after { display: none; }
.film:has(.wing:hover), .film:focus-within:not(.watch-stage) { --lift: -8px; filter: brightness(.98); }
.dragging .film { transition: none; cursor: grabbing; }
.wing { position: absolute; inset: 0; width: 100%; height: 100%; padding: 0; border: 0; }
.wing img, .wing video { width: 100%; height: 100%; object-fit: cover; pointer-events: none; }
.wing span { position: absolute; inset: auto 0 0; display: grid; padding: 88px 20px 22px; text-align: left; background: linear-gradient(transparent,#02060ad9 55%,#02060afa); }
.wing strong, .wing small { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.wing strong { font-size: 17px; }
.wing small { margin-top: 6px; color: #ddd; }
.wide .watch-layout { --height: min(calc(var(--viewport) - 192px), 68vw / var(--aspect)); --width: min(68vw, var(--height) * var(--aspect)); }
.wide .film { --y: calc(-60px + var(--lift)); }
.wide .film.left, .wide .film.right { --gap: calc(var(--width) / 2 + 12vw); width: 21vw; height: 57%; }
.wide .wing span { padding-inline: 14px; }
.wide .left .wing span { text-align: right; justify-items: end; }
.wide .wing strong, .wide .wing small { max-width: 10vw; }
.clean .watch-layout { --height: 100%; --width: 100%; }
.clean .film { --y: 0px; --corners: none; }
.clean .film::before, .clean .film::after { display: none; }
.tools-menu { position: absolute; top: 14px; right: 3%; z-index: 6; }
.tools-menu summary { display: grid; place-items: center; width: 44px; height: 44px; font-size: 21px; background: #061016bf; border: 1px solid var(--rim); cursor: pointer; border-radius: 50%; }
.tools-menu summary::-webkit-details-marker { display: none; }
.tools-menu div { position: absolute; right: 0; top: 48px; display: grid; padding: 5px; background: var(--surface); border: 1px solid var(--line); border-radius: 8px; }
.tools-menu button, .tools-menu a { display: flex; align-items: center; gap: 10px; white-space: nowrap; padding: 11px 15px; min-height: 44px; border: 0; background: none; font-size: 14px; }
.tools-menu .up { transform: rotate(180deg); }
.tools-menu button:hover, .tools-menu a:hover { background: var(--accent-soft); color: var(--accent); }
.feed-empty { height: 100%; display: grid; place-content: center; justify-items: center; gap: 18px; text-align: center; padding: 18px; }
.feed-empty svg { font-size: 40px; color: var(--accent); }
.feed-empty h1 { font-size: 20px; margin: 0; }
.feed-error, .feed-empty p { color: #ffa990; font-size: 14px; }
.feed-error { position: absolute; z-index: 5; top: 10px; left: 50%; transform: translateX(-50%); padding: 12px; background: var(--surface); }
@media (min-width:921px) and (min-height:601px) {
  .watch-stage :deep(video) { animation: settle .28s ease-out; }
  @keyframes settle { from { opacity: .45; } }
  .wide :deep(.video-info) { max-width: 36%; max-height: 86px; }
  .wide :deep(h1) { font-size: 18px; }
  .discussing .watch-layout { --height: calc(var(--viewport) - 186px); --width: min(92%, var(--height) * var(--aspect)); }
  .discussing .film { --y: -64px; }
  .discussing :deep(.video-info) { max-width: 52%; max-height: 84px; }
  .discussing :deep(.actions) { gap: 8px; }
  .discussing :deep(.creator) { max-width: 55%; }
}
@media(max-width:920px), (max-height:600px) {
  .watch-layout { display: flex; flex-direction: column; }
  .watch-layout .film { position: relative; inset: auto; width: 100%; height: auto; min-height: 0; flex: 1; transform: translateY(var(--drag, 0px)); --corners: none; }
  .film::before, .film::after { display: none; }
  .backwards { --enter: -50%; }
  .watch-stage { animation: slide-in .32s cubic-bezier(.18,.74,.2,1); }
  @keyframes slide-in { from { translate: 0 var(--enter,50%); opacity: .5; } }
  .tools-menu { top: 8px; right: 12px; }
  .watch-layout :deep(.interaction-rail) { position: relative; width: 100%; flex-shrink: 0; }
  .watch-layout :deep(.video-info) { max-height: 76px; }
  .watch-layout :deep(.interaction-rail:not(.landscape) .actions) { bottom: calc(100% + 65px); }
  .watch-layout :deep(.interaction-rail:not(.landscape) .actions button) { text-shadow: 0 1px 4px #000, 0 0 5px #000; }
  .watch-layout :deep(.interaction-rail:not(.landscape) .action-icon) { background: #04090c66; border-radius: 50%; }
}
@media(prefers-reduced-motion:reduce) {
  .film { --shift: 0px; --drag: 0px; }
}
@media(max-height:600px) {
  .feed-view { min-height: 0; }
  .watch-layout :deep(.interaction-rail) { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; padding-block: 4px; }
  .watch-layout :deep(.interaction-rail .actions) { position: static; flex-direction: row; margin: 0; margin-left: auto; }
  .watch-layout :deep(.actions button) { flex-direction: row; }
  .watch-layout :deep(.video-info) { max-height: 52px; flex: 1; min-width: 0; }
  .watch-layout :deep(.video-info h1) { font-size: 16px; }
  .watch-layout :deep(.creator) { max-width: 48%; }
  .watch-layout :deep(.actions button) { min-height: 44px; }
}

.light-field, .light-field::before, .light-field::after {
  content: ""; pointer-events: none; position: absolute; inset: 0; z-index: -1;
}
.light-field {
  background: radial-gradient(ellipse at 50% 90%, color-mix(in srgb, var(--tint) 38%, transparent), transparent 56%);
}
.light-field::before {
  background-image: radial-gradient(#a6d9e423 .8px, transparent 1px);
  background-size: 22px 22px;
  mask-image: linear-gradient(90deg,#000,transparent 38%,transparent 62%,#000);
}
.light-field::after {
  inset: auto -20% -25%; height: 51%; transform: perspective(380px) rotateX(62deg);
  background: repeating-radial-gradient(ellipse closest-side, transparent 0 20%, #a2e7ff21 20.2%, transparent 20.4% 24%);
  mask-image: linear-gradient(0deg,transparent,#000 62%,transparent);
}
.channel-stamp, .end-mark, .transport {
  display: flex; align-items: center; position: absolute; z-index: 4;
  color: #e1f4f7; gap: 12px; font-size: 13px;
}
.channel-stamp { top: 24px; left: 3.3%; letter-spacing: .12em; pointer-events: none; }
.channel-stamp b { color: #ffbc81; font: 600 16px ui-monospace,monospace; }
.signal {
  width: 21px; height: 14px; transform: skew(-22deg);
  background: linear-gradient(90deg,var(--accent) 25%,transparent 25% 37%,#67f6e4a8 37% 62%,transparent 62% 75%,#67f6e452 75%);
}
.transport { left: 50%; translate: -50% 0; bottom: 0; gap: 8px; }
.transport output { display: flex; align-items: center; gap: 10px; font: 600 13px ui-monospace,monospace; letter-spacing: 2px; color: var(--accent); }
.transport output::before, .transport output::after { content: ''; width: 36px; height: 1px; background: linear-gradient(90deg, transparent, #62e5d588); }
.transport output::after { rotate: 180deg; }
.transport button { width: 44px; height: 44px; display: grid; place-items: center; border: 0; background: none; font-size: 22px; }
.transport button:hover:enabled { color: var(--accent); }
.transport button:first-child svg { transform: rotate(90deg); }
.transport button:last-child svg { transform: rotate(-90deg); }
.end-mark { right: calc(3% + 55px); top: 14px; }
.end-mark > * { display: flex; align-items: center; justify-content: center; min-height: 44px; gap: 7px; background: #061016ee; border: 1px solid #63f5df66; padding-inline: 16px; color: var(--accent); border-radius: 24px; }
.end-mark > :hover { background: var(--accent); color: #071518; }
.wing:not(:has(img,video)) { background: linear-gradient(145deg,var(--surface),var(--accent-soft)); }
.wing em { font-size: 12px; color: var(--accent); font-style: normal; margin-bottom: 6px; }
.wing:focus-visible { outline-offset: -6px; }
.film-loader {
  display: grid; place-items: center; height: 88%; margin: 3dvh auto; width: min(90vw,46dvh);
  background: linear-gradient(108deg,#122029 35%,#20333c 52%,#122029 69%) 100% 0/300% 100%;
  animation: waiting 1.8s infinite; color: #bcccd2; border-radius: 12px;
}
@keyframes waiting { to { background-position: 0 0; } }
@media (min-width:921px) and (min-height:601px) {
  .watch-stage { filter: drop-shadow(0 18px 48px #0009) drop-shadow(0 0 24px color-mix(in srgb,var(--tint) 35%,transparent)); }
  .watch-stage::before { inset: -1px; }
  .film.left, .film.right { --y: calc(-4dvh + var(--lift)); max-height: calc(100% - 338px); }
  .wide .film.left, .wide .film.right { --y: calc(-36px + var(--lift)); }
  .wide .watch-layout { --width: min(65vw,var(--height) * var(--aspect)); }
  .wide .film.left,.wide .film.right { --gap: calc(var(--width) / 2 + 9vw); width: 15vw; }
  .watch-layout:not(:hover) .tools-menu:not([open]):not(:focus-within) { opacity: .86; }
  .watch-layout:not(.dragging) .wing img { transition: transform .36s; }
  .wing:hover img { transform: scale(1.04); }
}
@media (max-width:920px), (max-height:600px) {
  .channel-stamp { top: 9px; left: 10px; background: #050709ad; padding: 8px 12px; border-radius: 5px; font-size: 12px; gap: 8px; }
  .end-mark { top: 8px; right: 64px; font-size: 13px; }
  .watch-layout:has(.end-mark) .channel-stamp { display: none; }
  .signal { width: 14px; height: 11px; }
  .light-field::after { display: none; }
}
</style>
