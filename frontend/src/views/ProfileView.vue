<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, errorMessage, isAbort } from '../api'
import type { Card, Page, UserConnection, UserProfile } from '../types'
import VideoCard from '../components/VideoCard.vue'
import { useInteractionStore } from '../composables/useReactions'
import { useAuthStore } from '../stores/auth'

const interactions = useInteractionStore()
const auth = useAuthStore(), route = useRoute(), router = useRouter()
type Tab = 'videos' | 'following' | 'followers'
const tab = ref<Tab>('videos'), profile = ref<UserProfile | null>(null)
const works = ref<Card[]>([]), people = ref<UserConnection[]>([])
const busy = ref(false), following = ref(false), error = ref(''), cursor = ref(''), hasMore = ref(false)
const followFailure = ref<{ message: string; retry: () => void }>()
const target = computed(() => Number(route.params.id))
const own = computed(() => auth.user?.id === target.value)
let generation = 0, controller: AbortController | null = null
function cancel(): number { controller?.abort(); controller = new AbortController(); busy.value = false; return ++generation }
function current(version: number, epoch: number): boolean { return version === generation && auth.epoch === epoch }

async function load(reset = false): Promise<void> {
  if (busy.value && !reset) return
  const version = reset ? cancel() : generation, epoch = auth.epoch
  if (!controller) controller = new AbortController()
  const signal = controller.signal
  busy.value = true; error.value = ''
  if (reset) { cursor.value = ''; works.value = []; people.value = []; hasMore.value = false }
  try {
    const query = new URLSearchParams({ limit: '12' })
    if (cursor.value) query.set('cursor', cursor.value)
    if (tab.value === 'videos') {
      const page = await api<Page>('/users/' + target.value + '/videos?' + query, { signal })
      if (!current(version, epoch)) return
      works.value.push(...page.items); cursor.value = page.next_cursor || ''; hasMore.value = page.has_more
    } else {
      const page = await api<Page<UserConnection>>('/users/' + target.value + '/' + tab.value + '?' + query, { signal })
      if (!current(version, epoch)) return
      people.value.push(...page.items); cursor.value = page.next_cursor || ''; hasMore.value = page.has_more
    }
  } catch (cause) { if (current(version, epoch) && !isAbort(cause)) error.value = errorMessage(cause, '主页内容加载失败，请重试。') }
  finally { if (current(version, epoch)) busy.value = false }
}
async function showProfile(): Promise<void> {
  const version = cancel(), epoch = auth.epoch
  followFailure.value = undefined
  profile.value = null; error.value = ''; tab.value = 'videos'; works.value = []; people.value = []; hasMore.value = false
  if (!Number.isSafeInteger(target.value) || target.value < 1) { error.value = '用户编号无效。'; return }
  busy.value = true
  try {
    const value = await api<UserProfile>('/users/' + target.value + '/profile', { signal: controller!.signal })
    if (!current(version, epoch)) return
    profile.value = value; busy.value = false; await load(true)
  } catch (cause) { if (current(version, epoch) && !isAbort(cause)) error.value = errorMessage(cause, '用户主页加载失败，请重试。') }
  finally { if (current(version, epoch)) busy.value = false }
}
function selectTab(value: Tab): void { if (value !== tab.value) { followFailure.value = undefined; tab.value = value; void load(true) } }
async function toggleFollow(userID: number, active: boolean, item?: UserConnection): Promise<void> {
  if (!auth.requireUser() || following.value) return
  const epoch = auth.epoch, owner = profile.value, version = generation
  const ownsWrite = () => auth.epoch === epoch && owner === profile.value && owner?.user.id === target.value
  following.value = true; followFailure.value = undefined
  try {
    await api('/users/' + userID + '/follow', { method: 'PUT', body: { active: !active } })
    if (auth.epoch === epoch) interactions.feedChange = { author: userID, following: !active }
    if (!ownsWrite() || !profile.value) return
    if (item) {
      const row = people.value.find(person => person.user.id === userID)
      if (row) row.is_following = !active
      if (own.value) {
        profile.value.following_count = Math.max(0, profile.value.following_count + (active ? -1 : 1))
        if (tab.value === 'following' && active) people.value = people.value.filter(person => person.user.id !== userID)
      }
    } else {
      profile.value.is_following = !active
      profile.value.follower_count = Math.max(0, profile.value.follower_count + (active ? -1 : 1))
    }
    if (tab.value !== 'videos' && (busy.value || version !== generation || (!item && tab.value === 'followers'))) await load(true)
  } catch (cause) {
    if (ownsWrite() && (!item || version === generation)) {
      followFailure.value = { message: errorMessage(cause), retry: () => toggleFollow(userID, active, item) }
    }
  }
  finally { following.value = false }
}
function deleted(id: number): void {
  works.value = works.value.filter(item => item.video.id !== id)
  if (profile.value) profile.value.published_count = Math.max(0, profile.value.published_count - 1)
}
function open(card: Card): void { void router.push({ name: 'feed', query: { video: card.video.id } }) }
function message(): void { if (auth.requireUser()) void router.push('/messages/' + target.value) }
watch([target, () => auth.epoch], showProfile, { immediate: true })
onBeforeUnmount(() => { profile.value = null; cancel() })
</script>

<template>
  <section class="page-panel profile-page">
    <template v-if="profile">
      <div class="profile-banner">
        <img src="../assets/mark.svg" alt="">
      </div>
      <div class="profile-overview">
        <span class="avatar profile-avatar">{{ (profile.user.display_name || profile.user.username).slice(0, 1) }}</span>
        <div class="profile-details">
          <h1>{{ profile.user.display_name || profile.user.username }}</h1>
          <p class="muted profile-handle">@{{ profile.user.username }}</p>
          <p class="profile-bio">{{ profile.user.bio || '还没有填写个人介绍，精彩留在作品里。' }}</p>
          <div class="profile-stats">
            <button @click="selectTab('videos')">
              <strong>{{ profile.published_count }}</strong> 作品</button>
            <button @click="selectTab('following')">
              <strong>{{ profile.following_count }}</strong> 关注</button>
            <button @click="selectTab('followers')">
              <strong>{{ profile.follower_count }}</strong> 粉丝</button>
          </div>
        </div>
        <div class="inline-actions profile-actions">
          <RouterLink v-if="own" class="button ghost" to="/settings">编辑资料</RouterLink>
          <template v-else>
            <button class="button" :class="profile.is_following ? 'ghost' : 'primary'" :disabled="following" @click="toggleFollow(target, profile.is_following)">{{ profile.is_following ? '已关注 · 取消' : '＋ 关注' }}</button>
            <button class="button ghost" title="互相关注后可发送私信" @click="message">私信</button>
          </template>
        </div>
      </div>
      <div class="tab-list" role="group" aria-label="主页内容">
        <button :class="{ 'is-active': tab === 'videos' }" :aria-pressed="tab === 'videos'" @click="selectTab('videos')">作品</button>
        <button :class="{ 'is-active': tab === 'following' }" :aria-pressed="tab === 'following'" @click="selectTab('following')">关注</button>
        <button :class="{ 'is-active': tab === 'followers' }" :aria-pressed="tab === 'followers'" @click="selectTab('followers')">粉丝</button>
      </div>
      <div v-if="tab === 'videos'" class="card-grid">
        <VideoCard v-for="card in works" :key="card.video.id" :card="card" @open="open" @deleted="deleted" />
      </div>
      <div v-else class="people-list">
        <article v-for="person in people" :key="person.user.id" class="person-row">
          <RouterLink class="avatar" :to="'/users/' + person.user.id">{{ (person.user.display_name || person.user.username).slice(0, 1) }}</RouterLink>
          <div class="person-details">
            <RouterLink class="person-name" :to="'/users/' + person.user.id">{{ person.user.display_name || person.user.username }}</RouterLink>
            <small class="muted">@{{ person.user.username }}</small>
            <p class="muted">{{ person.user.bio || '精彩留在作品里。' }}</p>
          </div>
          <button v-if="auth.user?.id !== person.user.id" class="button small" :class="person.is_following ? 'ghost' : 'primary'" :disabled="following" @click="toggleFollow(person.user.id, person.is_following, person)">{{ person.is_following ? '已关注 · 取消' : '＋ 关注' }}</button>
        </article>
      </div>
      <div v-if="!busy && !error && !(tab === 'videos' ? works.length : people.length)" class="empty-state">
        <h2>{{ tab === 'videos' ? '还没有发布作品' : tab === 'following' ? '还没有关注任何人' : '还没有粉丝' }}</h2>
        <p class="muted">{{ tab === 'videos' && own ? '分享第一个瞬间，让更多人发现你。' : '每一次相遇，都从一次发现开始。' }}</p>
        <RouterLink v-if="tab === 'videos' && own" class="button primary" to="/publish">发布作品</RouterLink>
      </div>
      <button v-if="hasMore" class="button ghost load-more" :disabled="busy" @click="load()">{{ busy ? '正在加载…' : '加载更多' }}</button>
    </template>
    <p v-if="busy" class="status-text" role="status">正在加载主页…</p>
    <div v-if="followFailure" class="error-panel">
      <p class="error-text" role="alert">{{ followFailure.message }}</p>
      <button class="button ghost" :disabled="following" @click="followFailure.retry()">重试关注操作</button>
    </div>
    <div v-if="error" class="error-panel">
      <p class="error-text" role="alert">{{ error }}</p>
      <button class="button ghost" :disabled="busy" @click="profile ? load(!cursor) : showProfile()">重试</button>
    </div>
  </section>
</template>
