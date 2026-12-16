<script setup lang="ts">
import { useInteractionStore } from '../composables/useReactions'
import { ref, watchEffect } from 'vue'
import Icon from './Icon.vue'
import { RouterLink } from 'vue-router'
import { api, errorMessage } from '../api'
import { useAuthStore } from '../stores/auth'
import type { Card } from '../types'

const props = defineProps<{ card: Card }>()
const emit = defineEmits<{ open: [card: Card]; deleted: [videoID: number] }>()
const auth = useAuthStore()
const interactions = useInteractionStore()
watchEffect(() => interactions.sync(props.card))
const deleting = ref(false), error = ref('')
async function remove(): Promise<void> {
  if (deleting.value || !confirm('确定删除这条作品？')) return
  const epoch = auth.epoch, id = props.card.video.id
  deleting.value = true; error.value = ''
  try {
    await api('/videos/' + id, { method: 'DELETE' })
    if (auth.epoch !== epoch) return
    interactions.feedChange = { deleted: id }
    emit('deleted', id)
  } catch (cause) { if (auth.epoch === epoch) error.value = errorMessage(cause) }
  finally { deleting.value = false }
}
</script>

<template>
  <article class="video-card">
    <button class="video-card-cover" :aria-label="'播放 ' + card.video.title" @click="emit('open', card)">
      <img v-if="card.video.cover_path" :src="card.video.cover_path" alt="" loading="lazy">
      <span v-else class="video-card-placeholder" aria-hidden="true">{{ card.video.title.slice(0, 1) }}</span>
      <span class="video-card-play" aria-hidden="true"><Icon name="Play" /></span>
      <span class="video-card-count"><Icon name="Heart" /> {{ card.counts.likes }} · {{ card.counts.views }} 次播放</span>
    </button>
    <div class="video-card-body">
      <button class="video-card-title" @click="emit('open', card)">{{ card.video.title }}</button>
      <div class="video-card-author"><RouterLink :to="'/users/' + card.author.id">@{{ card.author.display_name || card.author.username }}</RouterLink><button v-if="auth.user?.id === card.video.author_id" class="text-button" :disabled="deleting" @click="remove">{{ deleting ? '正在删除…' : '删除' }}</button></div>
      <p v-if="error" class="error-text" role="alert">{{ error }}</p>
    </div>
  </article>
</template>

<style scoped>
.video-card { overflow: hidden; border: 1px solid var(--line); border-radius: 8px; background: var(--surface); }
.video-card-cover { position: relative; width: 100%; aspect-ratio: 3 / 4; padding: 0; border: 0; overflow: hidden; background: #242b35; color: white; }
.video-card-cover img { width: 100%; height: 100%; object-fit: cover; transition: transform .2s; }
.video-card-cover:hover img { transform: scale(1.03); }
.video-card-placeholder { display: grid; height: 100%; place-items: center; font-size: 72px; font-weight: 750; color: #94f5e1; background: linear-gradient(125deg, #143d47 28%, #195757 28% 47%, #113238 47% 66%, #101f28 66%); }
.video-card-play { position: absolute; inset: 0; display: grid; place-items: center; font-size: 28px; filter: drop-shadow(0 2px 6px #000); opacity: 0; transition: opacity .18s; }
.video-card-cover:hover .video-card-play, .video-card-cover:focus-visible .video-card-play { opacity: 1; }
.video-card-count { display: flex; align-items: center; gap: 6px; position: absolute; bottom: 0; left: 0; right: 0; padding: 25px 13px 10px; background: linear-gradient(transparent,#0009); text-align: left; font-size: 12px; }
.video-card-body { padding: 14px; }
.video-card-title { max-width: 100%; padding: 0; border: 0; background: none; color: var(--text, #eceef2); text-align: left; font-size: 14px; font-weight: 600; overflow-wrap: anywhere; }
.video-card-author { display: flex; justify-content: space-between; gap: 10px; margin-top: 12px; color: var(--muted); font-size: 12px; }
.video-card-author a { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
