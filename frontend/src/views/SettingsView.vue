<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { api, errorMessage, isAbort } from '../api'
import { dateTime } from '../format'
import { useAuthStore } from '../stores/auth'
import { useUIStore } from '../stores/ui'
import type { AccountSession, User } from '../types'

const auth = useAuthStore(), ui = useUIStore()
const displayName = ref(''), bio = ref(''), profileBusy = ref(false), profileError = ref('')
const oldPassword = ref(''), newPassword = ref(''), confirmation = ref(''), passwordBusy = ref(false), passwordError = ref('')
const sessions = ref<AccountSession[]>([]), sessionsBusy = ref(false), sessionsError = ref(''), revoking = ref(false)
let mounted = true, sequence = 0, controller: AbortController | null = null
const owns = (epoch: number) => auth.epoch === epoch && Boolean(auth.user)
watch(() => auth.user, user => { displayName.value = user?.display_name || ''; bio.value = user?.bio || '' }, { immediate: true })

async function saveProfile(): Promise<void> {
  if (!auth.requireUser() || profileBusy.value) return
  const epoch = auth.epoch
  profileBusy.value = true; profileError.value = ''
  if (!displayName.value.trim()) { profileError.value = '请填写显示名称。'; profileBusy.value = false; return }
  try {
    const user = await api<User>('/me', { method: 'PATCH', body: { display_name: displayName.value, bio: bio.value } })
    if (owns(epoch)) { auth.setUser(user); if (mounted) ui.toast('个人资料已保存。') }
  } catch (cause) { if (mounted && owns(epoch)) profileError.value = errorMessage(cause) }
  finally { if (mounted && owns(epoch)) profileBusy.value = false }
}
async function changePassword(): Promise<void> {
  if (!auth.requireUser() || passwordBusy.value) return
  passwordError.value = ''
  if (!oldPassword.value) { passwordError.value = '请填写当前密码。'; return }
  const bytes = new TextEncoder().encode(newPassword.value).length
  if (bytes < 10 || bytes > 128) { passwordError.value = '新密码长度须为 10～128 字节。'; return }
  if (newPassword.value !== confirmation.value) { passwordError.value = '两次输入的新密码不一致。'; return }
  if (newPassword.value === oldPassword.value) { passwordError.value = '新密码不能与当前密码相同。'; return }
  const epoch = auth.epoch
  passwordBusy.value = true
  try {
    await api('/me/password', { method: 'POST', body: { old_password: oldPassword.value, new_password: newPassword.value } })
    // Server-side revocation remains effective even if this page was closed.
    if (owns(epoch)) { auth.setUser(null); ui.authOpen = true; ui.toast('密码已修改，所有会话已退出，请重新登录。') }
  } catch (cause) { if (mounted && owns(epoch)) passwordError.value = errorMessage(cause) }
  finally { if (auth.epoch === epoch) { oldPassword.value = ''; newPassword.value = ''; confirmation.value = ''; passwordBusy.value = false } }
}
async function loadSessions(): Promise<void> {
  if (!auth.user) return
  const epoch = auth.epoch, version = ++sequence
  controller?.abort(); controller = new AbortController()
  sessionsBusy.value = true; sessionsError.value = ''
  try {
    const page = await api<{ items: AccountSession[] }>('/me/sessions', { signal: controller.signal })
    if (mounted && owns(epoch) && version === sequence) sessions.value = page.items
  } catch (cause) { if (mounted && owns(epoch) && version === sequence && !isAbort(cause)) sessionsError.value = errorMessage(cause) }
  finally { if (mounted && owns(epoch) && version === sequence) sessionsBusy.value = false }
}
async function revoke(all: boolean): Promise<void> {
  if (!auth.user || revoking.value || !confirm(all ? '确定退出本账号的全部会话？当前页面也将退出。' : '确定退出本账号的其他会话？')) return
  const epoch = auth.epoch
  revoking.value = true; sessionsError.value = ''
  try {
    await api('/me/sessions/' + (all ? 'revoke-all' : 'revoke-others'), { method: 'POST' })
    if (!owns(epoch)) return
    if (all) { auth.setUser(null); ui.toast('全部会话已退出。') }
    else { if (mounted) { await loadSessions(); ui.toast('其他会话已退出，当前会话保持登录。') } }
  } catch (cause) { if (mounted && owns(epoch)) sessionsError.value = errorMessage(cause) }
  finally { if (auth.epoch === epoch) revoking.value = false }
}
watch(() => auth.epoch, () => {
  oldPassword.value = ''; newPassword.value = ''; confirmation.value = ''; passwordError.value = ''
  passwordBusy.value = false; profileBusy.value = false; revoking.value = false
  sessions.value = []; void loadSessions()
}, { immediate: true })
onBeforeUnmount(() => { mounted = false; sequence++; controller?.abort(); oldPassword.value = ''; newPassword.value = ''; confirmation.value = '' })
</script>

<template>
  <section class="page-panel settings-page">
    <div class="page-heading">
      <div>
        <p class="eyebrow">YOUR SPACE / SETTINGS</p>
        <h1>资料与安全</h1>
        <p class="muted">管理你的公开资料、密码和登录会话。</p>
      </div>
    </div>
    <div class="settings-grid">
      <section class="surface">
        <h2>个人资料</h2>
        <form class="form-stack" novalidate @submit.prevent="saveProfile">
          <label>用户名<input :value="auth.user?.username" disabled>
          </label>
          <label>显示名称<input v-model="displayName" required maxlength="64" autocomplete="nickname">
          </label>
          <label>个人介绍<textarea v-model="bio" rows="4" maxlength="500" placeholder="介绍一下你自己">
            </textarea>
          </label>
          <p v-if="profileError" class="error-text" role="alert">{{ profileError }}</p>
          <button class="button primary" :disabled="profileBusy">{{ profileBusy ? '正在保存…' : '保存资料' }}</button>
        </form>
      </section>
      <section class="surface">
        <h2>修改密码</h2>
        <p class="muted">修改成功后，所有登录会话都会失效。</p>
        <form class="form-stack" novalidate @submit.prevent="changePassword">
          <label>当前密码<input v-model="oldPassword" type="password" required maxlength="128" autocomplete="current-password">
          </label>
          <label>新密码<input v-model="newPassword" type="password" required maxlength="128" autocomplete="new-password" placeholder="10～128 字节">
          </label>
          <label>确认新密码<input v-model="confirmation" type="password" required maxlength="128" autocomplete="new-password">
          </label>
          <p v-if="passwordError" class="error-text" role="alert">{{ passwordError }}</p>
          <button class="button primary" :disabled="passwordBusy">{{ passwordBusy ? '正在修改…' : '保存新密码' }}</button>
        </form>
      </section>
    </div>
    <section class="surface sessions-section">
      <div class="page-heading">
        <div>
          <h2>登录会话</h2>
          <p class="muted">最多保留 20 个有效会话。会话编号不包含登录凭证。</p>
        </div>
        <button class="button ghost small" :disabled="sessionsBusy || revoking" @click="loadSessions">刷新</button>
      </div>
      <p v-if="sessionsBusy" class="status-text" role="status">正在读取会话…</p>
      <div v-for="session in sessions" :key="session.id" class="session-row">
        <div>
          <strong>{{ session.current ? '当前会话' : '其他会话' }}</strong>
          <span v-if="session.current" class="session-current">正在使用</span>
          <p class="muted">{{ session.id }} · 到期 {{ dateTime(session.expires_at) }}</p>
        </div>
      </div>
      <p v-if="sessionsError" class="error-text" role="alert">{{ sessionsError }}</p>
      <div class="inline-actions">
        <button class="button ghost" :disabled="revoking || sessionsBusy || !sessions.some(item => !item.current)" @click="revoke(false)">退出其他会话</button>
        <button class="button danger" :disabled="revoking" @click="revoke(true)">退出全部会话</button>
      </div>
    </section>
  </section>
</template>
