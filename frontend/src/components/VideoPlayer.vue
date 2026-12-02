<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '../api'
import { useAuthStore } from '../stores/auth'
import type { Card } from '../types'

const props = defineProps<{ card: Card; active: boolean; muted: boolean }>()
const emit = defineEmits<{ playing: [value: boolean]; muted: [value: boolean] }>()
const auth = useAuthStore()
const player = ref<HTMLVideoElement>()
const paused = ref(true), blocked = ref(false), failure = ref('')
const epoch = auth.epoch
let disposed = false, impression = false, viewed = false, startup = false
let attemptAt = 0, watchAt = 0, watchedMS = 0, playedMS = 0, stallAt = 0, previousFrames = 0, previousDropped = 0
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
  onTime()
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
  if (disposed) return
  if (!props.active || document.hidden) { player.value?.pause(); return }
  failure.value = ''; blocked.value = false; paused.value = false; emit('playing', true)
  if (!startup) { startup = true; qos('startup', performance.now() - attemptAt) }
  if (!impression) { impression = true; behavior('impression') }
  flushStall()
  if (!watchAt) watchAt = performance.now()
}
function onPause(): void {
  flushWatch(); flushStall(); sampleFrames(); paused.value = true; emit('playing', false)
}
function onWaiting(): void {
  if (startup && !paused.value && !stallAt && props.active && !document.hidden) { flushWatch(); stallAt = performance.now() }
}
function onTime(): void {
  if (viewed || !startup || paused.value || !props.active || document.hidden || !player.value) return
  const actualMS = playedMS + (watchAt ? performance.now() - watchAt : 0)
  const duration = player.value.duration
  const threshold = Number.isFinite(duration) && duration > 0 ? Math.min(2000, duration * 500) : 2000
  if (actualMS >= threshold) { viewed = true; behavior('view') }
}
function onError(): void {
  if (disposed) return
  failure.value = '视频暂时无法播放，请重试或切换下一条。'; onPause(); qos('error')
}
async function play(): Promise<void> {
  const media = player.value
  if (!media || disposed || !props.active || document.hidden) return
  media.muted = props.muted
  if (!startup) attemptAt = performance.now()
  try { await media.play() }
  catch (cause) {
    if (disposed || !props.active || (cause instanceof DOMException && cause.name === 'AbortError')) return
    blocked.value = true; paused.value = true
  }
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
function visibility(): void { if (document.hidden) player.value?.pause(); else if (props.active) void play() }
watch(() => props.active, active => { if (active) void play(); else player.value?.pause() })
watch(() => props.muted, muted => { if (player.value) player.value.muted = muted })
onMounted(() => {
  document.addEventListener('visibilitychange', visibility)
  timer = setInterval(() => { if (!paused.value) { flushWatch(); if (!stallAt) watchAt = performance.now(); sampleFrames() } }, 15000)
  if (props.active) void play()
})
onBeforeUnmount(() => {
  flushWatch(); flushStall(); sampleFrames(); disposed = true
  clearInterval(timer); document.removeEventListener('visibilitychange', visibility)
  if (player.value) { player.value.pause(); player.value.removeAttribute('src'); player.value.load() }
})
defineExpose({ toggle, fullscreen })
</script>

<template>
  <div class="video-player">
    <video ref="player" :src="card.video.media_path" :poster="card.video.cover_path || undefined" :muted="muted" controls playsinline preload="auto" :aria-label="card.video.title" @playing="onPlaying" @pause="onPause" @waiting="onWaiting" @timeupdate="onTime" @volumechange="emit('muted', player?.muted ?? muted)" @ended="onPause" @error="onError"></video>
    <button v-if="!failure && (blocked || paused)" class="center-play" aria-label="播放当前视频" @click="play">▶</button>
    <div v-if="failure" class="player-error" role="alert"><p>{{ failure }}</p><button class="button ghost" @click="retry">重试播放</button></div>
  </div>
</template>

<style scoped>
.video-player { position: absolute; inset: 0; display: grid; place-items: center; overflow: hidden; background: #090a0d; }
video { width: 100%; height: 100%; object-fit: contain; }
.center-play { position: absolute; left: 50%; top: 50%; transform: translate(-50%, -50%); display: grid; place-items: center; width: 76px; height: 76px; border: 1px solid #ffffff60; border-radius: 50%; background: #14151875; color: white; font-size: 28px; padding-left: 7px; backdrop-filter: blur(8px); }
.player-error { position: absolute; inset: 25% 12%; display: flex; flex-direction: column; justify-content: center; align-items: center; text-align: center; color: #e4e7ee; background: #14151bd9; border-radius: 14px; padding: 20px; }
</style>
