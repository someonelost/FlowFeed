import { defineStore } from 'pinia'
import { ref } from 'vue'

interface PageLoadFailure { path: string; resource: boolean }

export const useUIStore = defineStore('ui', () => {
  const authOpen = ref(false)
  const message = ref('')
  const navigationFailure = ref<PageLoadFailure>()
  let timer: ReturnType<typeof setTimeout> | undefined
  function toast(text: string): void {
    message.value = text
    clearTimeout(timer)
    timer = setTimeout(() => { message.value = '' }, 5000)
  }
  function failNavigation(path: string, resource: boolean): void {
    navigationFailure.value = { path, resource }
  }
  function clearNavigationFailure(): void { navigationFailure.value = undefined }
  return { authOpen, message, navigationFailure, toast, failNavigation, clearNavigationFailure }
})
