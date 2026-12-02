<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { confirmPageReload } from '../routeRecovery'
import { useUIStore } from '../stores/ui'

const router = useRouter(), ui = useUIStore()
const retrying = ref(false)

async function retry(): Promise<void> {
  if (retrying.value || !ui.navigationFailure) return
  const path = ui.navigationFailure.path
  retrying.value = true
  try { await router.replace(path) }
  catch { /* The router's recovery hook retains the persistent Chinese notice. */ }
  finally { retrying.value = false }
}
</script>

<template>
  <section v-if="ui.navigationFailure" class="page-recovery" role="alert" aria-labelledby="page-recovery-title">
    <h2 id="page-recovery-title">{{ ui.navigationFailure.resource ? '页面资源暂时无法加载' : '页面暂时无法打开' }}</h2>
    <p>{{ ui.navigationFailure.resource ? '可能是网络中断或页面资源已更新。当前页面和未提交的输入仍然保留。' : '这次页面切换未完成，当前页面和未提交的输入仍然保留。' }}</p>
    <p class="recovery-hint">可以先重试打开；若仍失败，请保存当前内容后手动刷新。浏览器可能保留失败的资源结果，重试不一定能恢复。</p>
    <div class="recovery-actions">
      <button class="button primary small" :disabled="retrying" @click="retry">{{ retrying ? '正在重试…' : '重试打开页面' }}</button>
      <button class="button ghost small" @click="confirmPageReload()">保存后刷新页面</button>
    </div>
  </section>
</template>

<style scoped>
.page-recovery { margin: 18px 32px 0; padding: 18px 20px; border: 1px solid #77513f; border-radius: 12px; background: #30231f; }
.page-recovery h2 { margin: 0 0 8px; color: #ffd5c5; font-size: 17px; }
.page-recovery p { margin: 6px 0; line-height: 1.7; font-size: 13px; }
.page-recovery .recovery-hint { color: #cbb2a8; font-size: 12px; }
.recovery-actions { display: flex; flex-wrap: wrap; gap: 10px; margin-top: 14px; }
@media (max-width: 720px) { .page-recovery { margin: 12px 14px 0; padding: 15px; } }
</style>
