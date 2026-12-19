import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api, ApiError, setSessionHooks } from '../api'
import type { User } from '../types'
import { useUIStore } from './ui'

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null)
  const epoch = ref(0)
  const ready = ref(false)
  const ui = useUIStore()
  let initializing: Promise<void> | null = null
  let checkingEpoch = -1
  let loginInProgress = false

  function setUser(next: User | null): void {
    if (user.value?.id !== next?.id) epoch.value++
    user.value = next
    ready.value = true
  }
  setSessionHooks({
    epoch: () => epoch.value,
    userID: () => user.value?.id,
    changed(version) {
      if (loginInProgress || epoch.value !== version || !user.value) return
      // Invalidate outstanding work before reading the new cookie. Never replay the write.
      setUser(null)
      ready.value = false
      ui.toast('登录账号已切换，请确认当前账号后再操作。')
      void ensure(true)
    },
    unauthorized(version) {
      if (loginInProgress || epoch.value !== version || !user.value) return
      setUser(null)
      ui.toast('登录状态已失效，请重新登录。')
      ui.authOpen = true
    },
  })

  async function ensure(refresh = false): Promise<void> {
    if (loginInProgress || (ready.value && !refresh)) return
    if (initializing && checkingEpoch === epoch.value) return initializing
    const version = epoch.value
    checkingEpoch = version
    initializing = (async () => {
      try {
        const current = await api<User>('/me')
        if (epoch.value !== version || loginInProgress) return
        // Checking a still-valid session must not overwrite an unsaved profile draft.
        if (current.id !== user.value?.id) {
          if (user.value) ui.toast('登录账号已切换，请确认当前账号后再操作。')
          setUser(current)
        } else ready.value = true
      } catch (error) {
        if (epoch.value !== version || loginInProgress) return
        if (error instanceof ApiError && error.status === 401) setUser(null)
        else { ready.value = false; ui.toast('暂时无法读取登录状态，可以稍后重试。') }
      } finally { if (checkingEpoch === version) initializing = null }
    })()
    return initializing
  }

  async function login(username: string, password: string, displayName?: string): Promise<void> {
    const version = epoch.value
    if (displayName !== undefined) await api('/auth/register', { method: 'POST', body: { username, password, display_name: displayName || username } })
    let result: { user: User }
    loginInProgress = true
    try { result = await api<{ user: User }>('/auth/login', { method: 'POST', body: { username, password } }) }
    catch (cause) {
      if (displayName !== undefined) throw new ApiError('账号已创建，登录暂未完成，请直接重试登录。', cause instanceof ApiError ? cause.status : 0, 'registered_login_failed')
      throw cause
    }
    finally { loginInProgress = false }
    if (epoch.value !== version) return
    if (user.value?.id === result.user.id) epoch.value++
    setUser(result.user)
    ui.authOpen = false
  }

  async function logout(): Promise<void> {
    const version = epoch.value
    await api('/auth/logout', { method: 'POST' })
    if (epoch.value === version) setUser(null)
  }

  function requireUser(): boolean {
    if (user.value) return true
    ui.authOpen = true
    return false
  }
  return { user, epoch, ready, ensure, login, logout, setUser, requireUser }
})
