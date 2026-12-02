import type { Router } from 'vue-router'
import type { useUIStore } from './stores/ui'

type RecoveryUI = Pick<ReturnType<typeof useUIStore>, 'failNavigation' | 'clearNavigationFailure'>

function isResourceFailure(error: unknown): boolean {
  const name = error instanceof Error ? error.name : ''
  const message = error instanceof Error ? error.message : String(error)
  return name === 'ChunkLoadError' || /failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|loading (?:css )?chunk .+ failed|unable to preload css/i.test(message)
}

// Keep the previous route mounted. Router errors are not permission to reload
// a tab which may still own an upload, File object, comment or message draft.
export function installRouteRecovery(router: Router, ui: RecoveryUI): () => void {
  let latest = 0
  const attempts = new WeakMap<object, number>()
  const removeBefore = router.beforeEach(to => { attempts.set(to, ++latest) })
  const removeError = router.onError((error, to) => {
    const attempt = attempts.get(to)
    if (attempt !== undefined && attempt !== latest) return
    ui.failNavigation(to.fullPath, isResourceFailure(error))
  })
  const removeAfter = router.afterEach((to, _from, failure) => {
    if (!failure && attempts.get(to) === latest) ui.clearNavigationFailure()
  })
  return () => { removeBefore(); removeError(); removeAfter() }
}

export function confirmPageReload(
  ask: (message: string) => boolean = message => window.confirm(message),
  reload: () => void = () => window.location.reload(),
): boolean {
  if (!ask('刷新页面会中断当前上传，并清空尚未保存的评论、私信或其他输入。请先复制或保存需要的内容。确定刷新吗？')) return false
  reload()
  return true
}
