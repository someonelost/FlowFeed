<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { errorMessage } from './api'
import AuthDialog from './components/AuthDialog.vue'
import PageRecoveryNotice from './components/PageRecoveryNotice.vue'
import { installRouteRecovery } from './routeRecovery'
import { useAuthStore } from './stores/auth'
import { useActivityStore } from './stores/activity'
import { useUIStore } from './stores/ui'

const auth = useAuthStore(), activity = useActivityStore(), ui = useUIStore()
const route = useRoute(), router = useRouter()
const stopRouteRecovery = installRouteRecovery(router, ui)
const search = ref(''), menuOpen = ref(false), loggingOut = ref(false)
const accountControl = ref<HTMLElement>(), menu = ref<HTMLElement>(), trigger = ref<HTMLButtonElement>()
const navigation = [
  { path: '/', name: 'feed', icon: '◈', label: '为你推荐' },
  { path: '/following', name: 'following', icon: '◎', label: '关注动态' },
  { path: '/hot', name: 'hot', icon: '↗', label: '一小时热榜' },
  { path: '/favorites', name: 'favorites', icon: '◇', label: '我的收藏' },
]
const pageLabels: Record<string, string> = { profile: '创作者主页', publish: '发布作品', settings: '账号与安全', notifications: '消息通知', messages: '私信', search: '搜索发现' }
const currentLabel = computed(() => navigation.find(item => item.name === route.name)?.label || pageLabels[String(route.name)] || '继续探索')
watch(() => auth.epoch, () => {
  menuOpen.value = false; activity.start()
  if (!auth.user && route.meta.auth) void router.replace('/')
})
watch(() => route.query.q, value => { if (typeof value === 'string') search.value = value }, { immediate: true })
watch(() => route.fullPath, () => { menuOpen.value = false })
function submitSearch(): void { const q = search.value.trim(); if (q) void router.push({ name: 'search', query: { q } }) }
function outside(event: PointerEvent): void { if (!accountControl.value?.contains(event.target as Node)) menuOpen.value = false }
function visibility(): void { if (document.hidden) activity.stop(); else activity.start() }
async function openMenu(last = false): Promise<void> {
  menuOpen.value = true; await nextTick()
  const items = menu.value?.querySelectorAll<HTMLElement>('a,button')
  if (items?.length) items[last ? items.length - 1 : 0]?.focus()
}
function toggleMenu(): void { if (menuOpen.value) menuOpen.value = false; else void openMenu() }
function focusOut(event: FocusEvent): void { if (!accountControl.value?.contains(event.relatedTarget as Node | null)) menuOpen.value = false }
function menuKey(event: KeyboardEvent): void {
  if (event.key === 'Escape') { event.preventDefault(); menuOpen.value = false; trigger.value?.focus(); return }
  if (!menuOpen.value || event.target === trigger.value) return
  const items = Array.from(menu.value?.querySelectorAll<HTMLElement>('a,button') || [])
  const index = items.indexOf(document.activeElement as HTMLElement)
  const next = event.key === 'ArrowDown' ? (index + 1) % items.length : event.key === 'ArrowUp' ? (index - 1 + items.length) % items.length : event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1 : -1
  if (next >= 0) { event.preventDefault(); items[next]?.focus() }
}
async function logout(): Promise<void> {
  if (loggingOut.value) return
  loggingOut.value = true
  try { await auth.logout(); menuOpen.value = false; await router.push('/'); ui.toast('已退出登录。') }
  catch (error) { ui.toast(errorMessage(error)) }
  finally { loggingOut.value = false }
}
onMounted(() => {
  document.addEventListener('pointerdown', outside)
  document.addEventListener('visibilitychange', visibility)
  void auth.ensure().then(() => activity.start())
})
onBeforeUnmount(() => {
  stopRouteRecovery()
  activity.stop(); document.removeEventListener('pointerdown', outside); document.removeEventListener('visibilitychange', visibility)
})
</script>

<template>
  <div class="app-shell">
    <aside class="sidebar">
      <RouterLink class="brand" to="/" aria-label="FlowFeed 首页">
        <span class="brand-mark">F</span>
        <span>FlowFeed<span class="brand-dot">.</span>
        </span>
      </RouterLink>
      <p class="sidebar-caption">发现值得停留的瞬间</p>
      <nav class="primary-nav" aria-label="主要导航">
        <RouterLink v-for="item in navigation" :key="item.name" class="nav-item" :class="{ 'is-active': route.name === item.name }" :to="item.path">
          <span class="nav-icon" aria-hidden="true">{{ item.icon }}</span>
          <span>{{ item.label }}</span>
        </RouterLink>
      </nav>
      <div v-if="auth.user" class="sidebar-divider">
      </div>
      <nav v-if="auth.user" class="secondary-nav" aria-label="个人导航">
        <RouterLink class="nav-item" :class="{ 'is-active': route.name === 'notifications' }" to="/notifications">
          <span class="nav-icon" aria-hidden="true">◉</span>通知<span v-if="activity.notificationsUnread" class="badge">{{ Math.min(activity.notificationsUnread, 99) }}{{ activity.notificationsUnread > 99 ? '+' : '' }}</span>
        </RouterLink>
        <RouterLink class="nav-item" :class="{ 'is-active': route.name === 'messages' }" to="/messages">
          <span class="nav-icon" aria-hidden="true">▱</span>私信<span v-if="activity.messagesUnread" class="badge">{{ Math.min(activity.messagesUnread, 99) }}</span>
        </RouterLink>
        <RouterLink class="nav-item" :to="'/users/' + auth.user.id">
          <span class="nav-icon" aria-hidden="true">◌</span>我的主页</RouterLink>
      </nav>
      <div class="sidebar-footer">
        <span class="live-dot">
        </span> 独立实现 · 持续探索<p>Go · Vue 3 · TypeScript</p>
        <small>把喜欢的瞬间，留在这里。</small>
      </div>
    </aside>
    <div class="app-main">
      <header class="app-header">
        <p class="header-location">
          <span class="live-dot">
          </span>{{ currentLabel }}</p>
        <form class="search-form" role="search" @submit.prevent="submitSearch">
          <label class="sr-only" for="global-search">搜索作品</label>
          <input id="global-search" v-model="search" type="search" placeholder="搜索作品" maxlength="80">
          <button type="submit" aria-label="搜索">⌕</button>
        </form>
        <div class="header-actions">
          <RouterLink class="button primary header-publish" to="/publish">
            <span aria-hidden="true">＋</span> 发布作品</RouterLink>
          <div v-if="auth.user" ref="accountControl" class="account-control" @keydown="menuKey" @focusout="focusOut">
            <button ref="trigger" class="account-trigger" :aria-label="'用户菜单：' + (auth.user.display_name || auth.user.username)" aria-haspopup="menu" :aria-expanded="menuOpen" aria-controls="account-menu" @click="toggleMenu" @keydown.down.prevent="openMenu()" @keydown.up.prevent="openMenu(true)">
              <span class="avatar avatar-small">{{ (auth.user.display_name || auth.user.username).slice(0, 1) }}</span>
              <span class="account-name">{{ auth.user.display_name || auth.user.username }}</span>
              <span aria-hidden="true">⌄</span>
            </button>
            <div v-if="menuOpen" id="account-menu" ref="menu" class="account-menu" role="menu">
              <RouterLink role="menuitem" :to="'/users/' + auth.user.id">我的主页</RouterLink>
              <RouterLink role="menuitem" to="/settings">资料与安全</RouterLink>
              <RouterLink role="menuitem" to="/notifications">通知中心<span v-if="activity.notificationsUnread" class="badge">{{ Math.min(activity.notificationsUnread, 99) }}{{ activity.notificationsUnread > 99 ? '+' : '' }}</span></RouterLink>
              <RouterLink role="menuitem" to="/messages">私信<span v-if="activity.messagesUnread" class="badge">{{ Math.min(activity.messagesUnread, 99) }}{{ activity.messagesUnread > 99 ? '+' : '' }}</span></RouterLink>
              <button role="menuitem" :disabled="loggingOut" @click="logout">{{ loggingOut ? '正在退出…' : '退出登录' }}</button>
            </div>
          </div>
          <button v-else class="button ghost" @click="ui.authOpen = true">登录 / 注册</button>
        </div>
      </header>
      <PageRecoveryNotice />
      <main id="main-content" class="route-content">
        <RouterView />
      </main>
    </div>
    <Transition name="toast">
      <div v-if="ui.message" class="toast-message" role="status" aria-live="polite">{{ ui.message }}</div>
    </Transition>
    <AuthDialog />
  </div>
</template>
