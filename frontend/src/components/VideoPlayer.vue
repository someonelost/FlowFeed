<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Icon from './Icon.vue'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
import type { Card } from '../types'

const props = defineProps<{ card: Card; active: boolean; muted: boolean; resume?: number; recommended?: boolean }>()
const emit = defineEmits<{ finished: [ended: boolean]; muted: [value: boolean]; frame: [ratio: number, tint: string] }>()
function reportFrame(sample: boolean): void {
  const video = player.value
  if (!video?.videoHeight || disposed) return
  if (!sample) {
    if (props.resume && props.resume < video.duration - 0.4) video.currentTime = props.resume
    emit('frame', video.videoWidth / video.videoHeight, '')
    return
  }
  // Sample once per video. A static tint needs no second player or per-frame rendering.
  let tint = ''
  try {
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = 1
    const ctx = canvas.getContext('2d')
    if (ctx) {
      ctx.drawImage(video, 0, 0, 1, 1)
      const pixel = ctx.getImageData(0, 0, 1, 1).data
      tint = 'rgb(' + pixel.slice(0, 3).join(' ') + ')'
    }
  } catch { /* Cross-origin media can still play without an ambient tint. */ }
  emit('frame', video.videoWidth / video.videoHeight, tint)
}
const auth = useAuthStore()
const player = ref<HTMLVideoElement>()
const buffering = ref(false), ended = ref(false)
function onEnded(): void {
  onPause()
  ended.value = true
  emit('finished', true)
}
const paused = ref(true), failure = ref('')
const epoch = auth.epoch
let disposed = false, impression = false, viewed = false, startup = false
let resumeWhenVisible = true
let attemptAt = 0, watchAt = 0, watchedMS = 0, playedMS = 0, stallAt = 0, previousFrames = 0, previousDropped = 0
const initial = { ...props.card.reaction }
let timer: ReturnType<typeof setInterval> | undefined

function qos(kind: 'startup' | 'stall' | 'error' | 'quality', duration = 0, frames = 0, dropped = 0): void {
  void api('/playback/qos', { method: 'POST', body: { kind, duration_ms: Math.min(300000, Math.max(0, Math.round(duration))), frames, dropped_frames: dropped } }).catch(() => {})
}
function behavior(kind: 'impression' | 'view' | 'watch', duration = 0): void {
  if (!auth.user || auth.epoch !== epoch) return
  void api('/behaviors', { method: 'POST', body: { id: crypto.randomUUID(), video_id: props.card.video.id, kind, duration_ms: Math.min(300000, Math.max(0, Math.round(duration))), occurred_at: Date.now() } }).catch(() => {})
}
function flushStall(): void {
  if (!stallAt) return
  qos('stall', performance.now() - stallAt); stallAt = 0
}
function flushWatch(): void {
  if (watchAt) { const duration = performance.now() - watchAt; watchedMS += duration; playedMS += duration; watchAt = 0 }
  // An interruption can change visibility before the final timeupdate.
  checkView(playedMS)
  if (watchedMS >= 1000) { behavior('watch', watchedMS); watchedMS = 0 }
}
function sampleFrames(): void {
  const media = player.value
  if (!media?.getVideoPlaybackQuality) return
  const quality = media.getVideoPlaybackQuality()
  const total = Math.max(0, quality.totalVideoFrames - previousFrames)
  const dropped = Math.min(total, Math.max(0, quality.droppedVideoFrames - previousDropped))
  if (total) qos('quality', 0, total, dropped)
  previousFrames = quality.totalVideoFrames; previousDropped = quality.droppedVideoFrames
}
function onPlaying(): void {
  buffering.value = false
  if (disposed) return
  if (!props.active || document.hidden) { player.value?.pause(); return }
  if (player.value?.paused) return
  if (ended.value) { ended.value = false; emit('finished', false) }
  failure.value = ''; paused.value = false
  if (!startup) {
    startup = true
    qos('startup', performance.now() - attemptAt)
    // Keep only the latest sample in the browser performance timeline.
    performance.clearMeasures?.('strata:playback-start')
    performance.measure?.('strata:playback-start', { start: attemptAt })
  }
  if (!impression) { impression = true; behavior('impression') }
  flushStall()
  if (!watchAt) watchAt = performance.now()
}
function onPause(): void {
  buffering.value = false
  if (paused.value || disposed) return
  flushWatch(); flushStall(); sampleFrames(); paused.value = true
}
function onWaiting(): void {
  buffering.value = true
  if (startup && !paused.value && !stallAt && props.active && !document.hidden) { flushWatch(); stallAt = performance.now() }
}
function onTime(): void {
  if (paused.value || !props.active || document.hidden) return
  checkView(playedMS + (watchAt ? performance.now() - watchAt : 0))
}
function checkView(actualMS: number): void {
  if (viewed || !startup || !player.value) return
  const duration = player.value.duration
  const threshold = Number.isFinite(duration) && duration > 0 ? Math.min(2000, duration * 500) : 2000
  if (actualMS >= threshold) { viewed = true; behavior('view') }
}
function onError(): void {
  if (disposed) return
  resumeWhenVisible = false
  failure.value = '视频暂时无法播放，请重试或切换下一条。'; onPause(); qos('error')
}
async function play(): Promise<void> {
  const media = player.value
  if (!media || disposed || !props.active || document.hidden || failure.value) return
  media.muted = props.muted
  if (!startup) attemptAt = performance.now()
  try { await media.play() }
  catch { if (media.paused) onPause() }
}
function toggle(): void {
  if (!player.value) return
  if (player.value.paused) void play(); else player.value.pause()
}
function fullscreen(): void {
  if (document.fullscreenElement) void document.exitFullscreen().catch(() => {})
  else void player.value?.requestFullscreen?.().catch(() => {})
}
function retry(): void { failure.value = ''; player.value?.load(); void play() }
function syncPlayback(): void {
  const media = player.value
  if (!media || disposed || failure.value) return
  if (!props.active || document.hidden) {
    // Only the first interruption can pause a playing video. A second one
    // must not erase that intent, or turn a manual pause into a resume.
    if (!media.paused && !media.ended) {
      resumeWhenVisible = true
      media.pause()
    }
    onPause() // The browser may defer the pause event while backgrounded.
  } else if (resumeWhenVisible) {
    resumeWhenVisible = false
    void play()
  }
}
watch(() => props.active, syncPlayback)
watch(() => props.muted, muted => { if (player.value) player.value.muted = muted })
onMounted(() => {
  document.addEventListener('visibilitychange', syncPlayback)
  timer = setInterval(() => { if (!paused.value) { flushWatch(); if (!stallAt) watchAt = performance.now(); sampleFrames() } }, 15000)
  syncPlayback()
})
onBeforeUnmount(() => {
  flushWatch(); flushStall(); sampleFrames(); disposed = true
  if (impression && props.recommended && auth.epoch === epoch) {
    const reaction = props.card.reaction
    const interacted = (!initial.liked && reaction.liked) || (!initial.favorited && reaction.favorited) || (!initial.following && reaction.following)
    void api('/playback/qos', { method: 'POST', keepalive: true, body: {
      kind: 'recommendation', duration_ms: Math.min(300000, Math.round(playedMS)), viewed, interacted,
    } }).catch(() => {})
  }
  clearInterval(timer); document.removeEventListener('visibilitychange', syncPlayback)
  if (player.value) { player.value.pause(); player.value.removeAttribute('src'); player.value.load() }
})
defineExpose({ toggle, fullscreen, position: () => player.value?.currentTime ?? 0 })
</script>

<template>
  <div class="video-player">
    <video ref="player" :src="card.video.media_path" :poster="card.video.cover_path || undefined" :muted="muted" controls playsinline preload="auto" :aria-label="card.video.title" @loadedmetadata="reportFrame(false)" @loadeddata="reportFrame(true)" @playing="onPlaying" @pause="onPause" @waiting="onWaiting" @timeupdate="onTime" @volumechange="emit('muted', player?.muted ?? muted)" @ended="onEnded" @error="onError"></video>
    <span v-if="buffering && active && !failure" class="buffering" role="status">{{ startup ? '正在缓冲' : '正在载入视频' }}</span>
    <button v-if="active && !failure && paused && !buffering" class="center-play" :aria-label="ended ? '重新播放' : '播放当前视频'" @click="play"><Icon :name="ended ? 'RefreshCw' : 'Play'" /></button>
    <div v-if="failure" class="player-error" role="alert"><p>{{ failure }}</p><button class="button ghost" @click="retry">重试播放</button></div>
  </div>
</template>

<style scoped>
.video-player { position: absolute; inset: 0; overflow: hidden; background: transparent; }
video { display: block; width: 100%; height: 100%; min-height: 0; object-fit: contain; }
.buffering { position: absolute; inset: 45% auto auto 50%; translate: -50% -50%; background: #03080cbd; padding: 9px 18px; border-radius: 40px; font-size: 13px; pointer-events: none; }
.buffering { display: flex; align-items: center; gap: 9px; animation: reveal .15s .3s backwards; }
.buffering::before { content: ''; width: 12px; height: 12px; border: 2px solid #9ceee733; border-top-color: var(--accent); border-radius: 50%; animation: rotate .8s linear infinite; }
@keyframes reveal { from { opacity: 0; } }
@keyframes rotate { to { rotate: 1turn; } }
.center-play { position: absolute; left: 50%; top: 50%; transform: translate(-50%, -50%); display: grid; place-items: center; width: 76px; height: 76px; border: 1px solid #ffffff60; border-radius: 50%; background: #14151875; color: white; font-size: 28px; padding: 0; backdrop-filter: blur(8px); }
.center-play:hover, .center-play:focus-visible { color: var(--accent); border-color: currentColor; background: #09181cd9; }
.player-error { position: absolute; inset: 25% 12%; display: flex; flex-direction: column; justify-content: center; align-items: center; text-align: center; color: #e4e7ee; background: #14151bd9; border-radius: 8px; padding: 20px; }
</style>
