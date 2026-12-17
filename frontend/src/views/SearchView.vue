<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, errorMessage, isAbort } from '../api'
import { useAuthStore } from '../stores/auth'
import type { Card, Page } from '../types'
import VideoCard from '../components/VideoCard.vue'

const route = useRoute(), router = useRouter(), auth = useAuthStore()
const query = computed(() => typeof route.query.q === 'string' ? route.query.q.trim() : '')
const items = ref<Card[]>([]), busy = ref(false), error = ref(''), cursor = ref(''), hasMore = ref(false)
let generation = 0, controller: AbortController | null = null
async function load(reset = false): Promise<void> {
  if (busy.value && !reset) return
  if (reset) { controller?.abort(); generation++; items.value = []; cursor.value = ''; hasMore.value = false; error.value = '' }
  if (!query.value) { busy.value = false; return }
  const version = generation, epoch = auth.epoch
  controller = new AbortController(); busy.value = true; error.value = ''
  try {
    const params = new URLSearchParams({ q: query.value, limit: '12' })
    if (cursor.value) params.set('cursor', cursor.value)
    const page = await api<Page>('/search?' + params, { signal: controller.signal })
    if (version !== generation || epoch !== auth.epoch) return
    items.value.push(...page.items); cursor.value = page.next_cursor || ''; hasMore.value = page.has_more
  } catch (cause) { if (version === generation && epoch === auth.epoch && !isAbort(cause)) error.value = errorMessage(cause, '搜索失败，请重试。') }
  finally { if (version === generation && epoch === auth.epoch) busy.value = false }
}
function open(card: Card): void { void router.push({ name: 'feed', query: { video: card.video.id } }) }
function deleted(id: number): void { items.value = items.value.filter(item => item.video.id !== id) }
watch([query, () => auth.epoch], () => load(true), { immediate: true })
onBeforeUnmount(() => { generation++; controller?.abort() })
</script>

<template>
  <section class="page-panel search-page">
    <div class="page-heading">
      <div>
        <h1>{{ query ? '“' + query + '” 的搜索结果' : '发现更多内容' }}</h1>
        <p class="muted">搜索作品标题与介绍，最多 80 个字符。</p>
      </div>
    </div>
    <div class="card-grid">
      <VideoCard v-for="card in items" :key="card.video.id" :card="card" @open="open" @deleted="deleted" />
    </div>
    <div v-if="!busy && !error && !items.length" class="empty-state surface">
      <h2>{{ hasMore ? '这批作品中没有匹配项' : query ? '暂时没有匹配的作品' : '从一个关键词开始' }}</h2>
      <p class="muted">{{ hasMore ? '可以继续搜索更早发布的作品。' : query ? '试试更短的词，或换个角度重新搜索。' : '在上方搜索框输入作品标题或简介中的关键词。' }}</p>
    </div>
    <p v-if="busy" class="status-text" role="status">正在搜索…</p>
    <p v-if="error" class="error-text" role="alert">{{ error }}</p>
    <button v-if="error" class="button ghost" @click="load(!cursor)">重试搜索</button>
    <button v-else-if="hasMore" class="button ghost load-more" :disabled="busy" @click="load()">{{ busy ? '正在加载…' : '继续搜索更早的作品' }}</button>
  </section>
</template>
