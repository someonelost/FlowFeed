<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError, errorMessage } from '../api'
import { useAuthStore } from '../stores/auth'
import { useUIStore } from '../stores/ui'

const auth = useAuthStore(), ui = useUIStore(), router = useRouter(), route = useRoute()
const dialog = ref<HTMLDialogElement>()
const username = ref(''), password = ref(''), displayName = ref('')
const registering = ref(false), busy = ref(false), error = ref('')
watch(() => ui.authOpen, async open => {
  await nextTick()
  if (open && !dialog.value?.open) { error.value = ''; dialog.value?.showModal() }
  if (!open && dialog.value?.open) dialog.value.close()
})
function close(): void { ui.authOpen = false; password.value = ''; error.value = '' }
function switchMode(): void { registering.value = !registering.value; error.value = '' }
async function submit(): Promise<void> {
  if (busy.value) return
  error.value = ''
  if (!/^[a-z0-9_]{3,32}$/.test(username.value)) { error.value = '用户名须为 3～32 位小写字母、数字或下划线。'; return }
  const size = new TextEncoder().encode(password.value).length
  if (size < 10 || size > 128) { error.value = '密码长度须为 10～128 字节，中文字符会占用多个字节。'; return }
  busy.value = true
  try {
    await auth.login(username.value, password.value, registering.value ? displayName.value : undefined)
    password.value = ''
    const next = route.query.next
    if (auth.user && typeof next === 'string' && next.startsWith('/') && !next.startsWith('//')) await router.replace(next)
  } catch (cause) { if (cause instanceof ApiError && cause.code === 'registered_login_failed') registering.value = false; error.value = errorMessage(cause) }
  finally { busy.value = false }
}
onBeforeUnmount(() => { password.value = '' })
</script>

<template>
  <dialog ref="dialog" class="auth-dialog" aria-labelledby="auth-title" @close="close" @cancel="close">
    <button class="icon-button dialog-close" type="button" aria-label="关闭登录" @click="close">×</button>
    <p class="eyebrow">FLOWFEED / YOUR NEXT MOMENT</p>
    <h2 id="auth-title">{{ registering ? '开启你的新视角' : '欢迎回来' }}</h2>
    <p class="muted">{{ registering ? '记录、分享，与值得停留的瞬间相遇。' : '登录后收藏作品、关注创作者，继续你的发现。' }}</p>
    <form class="form-stack" novalidate @submit.prevent="submit">
      <label>用户名<input v-model="username" autocomplete="username" required maxlength="32" placeholder="3–32 位小写字母、数字或下划线">
      </label>
      <label>密码<input v-model="password" type="password" :autocomplete="registering ? 'new-password' : 'current-password'" required maxlength="128" placeholder="10–128 字节">
      </label>
      <label v-if="registering">显示名称<input v-model="displayName" autocomplete="nickname" maxlength="64" placeholder="大家将如何称呼你">
      </label>
      <p v-if="error" class="error-text" role="alert">{{ error }}</p>
      <button class="button primary" type="submit" :disabled="busy">{{ busy ? '正在处理…' : registering ? '注册并登录' : '登录' }}</button>
      <button class="text-button" type="button" :disabled="busy" @click="switchMode">{{ registering ? '已有账号？前往登录' : '还没有账号？创建一个' }}</button>
    </form>
  </dialog>
</template>
