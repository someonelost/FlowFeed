<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import Icon from '../components/Icon.vue'
import { onBeforeRouteLeave, useRouter } from 'vue-router'
import { errorMessage, isAbort } from '../api'
import { useAuthStore } from '../stores/auth'
import { useUIStore } from '../stores/ui'
import { useUpload, validateUploadFile, type UploadSession } from '../composables/useUpload'

const auth = useAuthStore(), ui = useUIStore(), router = useRouter(), task = useUpload()
const title = ref(''), description = ref(''), video = ref<File>(), cover = ref<File>(), inputError = ref('')
const videoInput = ref<HTMLInputElement>(), coverInput = ref<HTMLInputElement>()
const removing = ref('')
const publishedPath = ref('')
const preview = ref(''), poster = ref('')
watch([video, cover], ([clip, image], _, onCleanup) => {
  preview.value = clip ? URL.createObjectURL(clip) : ''
  poster.value = image ? URL.createObjectURL(image) : ''
  onCleanup(() => {
    if (preview.value) URL.revokeObjectURL(preview.value)
    if (poster.value) URL.revokeObjectURL(poster.value)
  })
})
onMounted(() => { void task.refreshActive() })
watch(() => auth.epoch, () => {
  publishedPath.value = ''; video.value = undefined; cover.value = undefined
  title.value = ''; description.value = ''; inputError.value = ''; removing.value = ''
  if (videoInput.value) videoInput.value.value = ''
  if (coverInput.value) coverInput.value.value = ''
  void task.refreshActive()
})
onBeforeRouteLeave(() => {
  if (task.busy.value && !confirm('上传尚未完成。离开后可重新选择同一文件继续，是否离开？')) return false
  task.pause()
  return true
})

function choose(event: Event, kind: 'video' | 'cover'): void {
  inputError.value = ''
  const file = (event.target as HTMLInputElement).files?.[0]
  if (!file) { if (kind === 'video') video.value = undefined; else cover.value = undefined; return }
  try {
    validateUploadFile(file, kind)
    if (kind === 'video') { video.value = file; if (!title.value) title.value = file.name.replace(/\.[^.]+$/, '').slice(0, 120) }
    else cover.value = file
  } catch (cause) {
    ;(event.target as HTMLInputElement).value = ''
    if (kind === 'video') video.value = undefined; else cover.value = undefined
    inputError.value = errorMessage(cause)
  }
}

async function submit(): Promise<void> {
  if (!auth.requireUser() || task.busy.value || publishedPath.value) return
  inputError.value = ''
  if (!video.value) { inputError.value = '请选择视频文件。'; return }
  const epoch = auth.epoch
  try {
    const result = await task.publish({ video: video.value, cover: cover.value, title: title.value, description: description.value })
    if (epoch !== auth.epoch) return
    publishedPath.value = result.status === 'deleted' ? `/users/${auth.user?.id}` : `/?video=${result.id}`
    ui.toast(result.status === 'deleted' ? '此发布操作对应的原作品已删除，没有重复创建。' : '作品发布成功。')
  } catch (cause) {
    if (epoch === auth.epoch && !isAbort(cause)) inputError.value = errorMessage(cause)
    return
  }
  await openPublished()
}

async function openPublished(): Promise<void> {
  const path = publishedPath.value, epoch = auth.epoch
  if (!path) return
  try { if (!await router.push(path)) return }
  catch { /* A rejected navigation and a cancelled one both leave the receipt valid. */ }
  if (auth.epoch === epoch) inputError.value = '发布结果已确认，页面跳转失败。请重新打开，无需重复发布。'
}

async function discard(session: UploadSession): Promise<void> {
  if (!confirm('取消这个尚未完成的上传？已发布的作品和媒体不会删除。')) return
  const epoch = auth.epoch
  removing.value = session.id
  try { await task.discard(session); if (epoch === auth.epoch) ui.toast('待完成任务已清理，已发布的媒体已保留。') }
  catch (cause) { if (epoch === auth.epoch) ui.toast(errorMessage(cause)) }
  finally { if (epoch === auth.epoch) removing.value = '' }
}
</script>

<template>
  <section class="upload-page page-section">
    <header>
      <h1>发布作品</h1>
    </header>

    <div v-if="!auth.user" class="upload-login">
      <p>登录后即可发布作品、保存上传进度。</p>
      <button class="button primary" type="button" @click="auth.requireUser()">登录 / 注册</button>
    </div>

    <form v-else class="upload-layout" novalidate @submit.prevent="submit">
      <fieldset :disabled="task.busy.value || !!publishedPath" class="upload-fields">
        <label class="file-drop">
          <Icon name="ImagePlay" />选择视频 <span class="muted">MP4 / WebM · 最大 128 MB</span>
          <input ref="videoInput" type="file" accept="video/mp4,video/webm" @change="choose($event, 'video')">
          <strong v-if="video">{{ video.name }} · {{ (video.size / 1024 / 1024).toFixed(1) }} MB</strong>
        </label>
        <label>
          作品标题
          <input v-model="title" required maxlength="120" placeholder="给这个瞬间起个名字">
        </label>
        <label>
          作品介绍
          <textarea v-model="description" rows="4" maxlength="2000" placeholder="分享故事，或者留下一句话。"></textarea>
        </label>
        <label>
          封面 <span class="muted">可选 · JPG / PNG / WebP · 最大 5 MB</span>
          <input ref="coverInput" type="file" accept="image/jpeg,image/png,image/webp" @change="choose($event, 'cover')">
        </label>
        <p v-if="cover" class="muted">已选择封面：{{ cover.name }}</p>
      </fieldset>

      <aside class="upload-progress-panel">
        <video v-if="preview" class="local-preview" :src="preview" :poster="poster || undefined" preload="metadata" muted controls playsinline aria-label="发布前预览"></video>
        <template v-if="task.phase.value === 'idle'">
          <h2>{{ video ? '发布前预览' : task.phaseText.value }}</h2>
          <p v-if="video" class="muted">{{ video.name }}</p>
        </template>
        <template v-else>
          <h2>{{ task.phaseText.value }}</h2>
          <p class="muted">{{ task.fileLabel.value }}</p>
          <progress :value="task.percent.value" max="100" aria-label="已确认媒体分片比例"></progress>
          <strong>{{ task.percent.value }}% <span class="muted">已上传</span></strong>
        </template>
        <p v-if="inputError || task.error.value" class="form-error" role="alert">{{ inputError || task.error.value }}</p>
        <div class="upload-actions">
          <button v-if="publishedPath" class="button primary" type="button" @click="openPublished">打开发布结果</button>
          <button v-else class="button primary" :disabled="task.busy.value" type="submit">
            {{ task.busy.value ? '处理中…' : task.phase.value === 'error' || task.phase.value === 'paused' ? '继续上传并发布' : '上传并发布' }}
          </button>
          <button v-if="task.canPause.value" class="button ghost" type="button" @click="task.pause">暂停上传</button>
        </div>
        <p class="upload-note">已上传的进度保留 24 小时。离开后重新选择原文件即可续传。</p>
      </aside>
    </form>

    <section v-if="auth.user" class="upload-pending">
      <div class="upload-pending-heading">
        <h2>待完成的上传</h2>
        <button class="button ghost" :disabled="task.loadingActive.value || task.busy.value" @click="task.refreshActive">刷新</button>
      </div>
      <p class="muted">重新选择同一个文件后，会自动识别并续传。</p>
      <p v-if="task.activeError.value" class="form-error" role="alert">{{ task.activeError.value }}</p>
      <p v-else-if="task.loadingActive.value" class="muted" role="status">正在读取上传记录…</p>
      <p v-else-if="!task.active.value.length" class="muted">没有待完成上传。</p>
      <article v-for="session in task.active.value" :key="session.id" class="upload-pending-row">
        <div>
          <strong>{{ session.filename }}</strong>
          <p class="muted">
            {{ session.kind === 'video' ? '视频' : '封面' }} · {{ (session.size / 1024 / 1024).toFixed(1) }} MB ·
            {{ new Date(session.expires_at).toLocaleString('zh-CN') }} 前有效
          </p>
        </div>
        <button class="button ghost" :disabled="task.busy.value || !!removing" @click="discard(session)">
          {{ removing === session.id ? '正在取消…' : '取消任务' }}
        </button>
      </article>
    </section>
  </section>
</template>

<style scoped>
.upload-page { max-width: 1160px; margin: 0 auto; padding: 32px 24px 64px; }
.upload-page h1 { font-size: 28px; margin: 8px 0; }
.upload-layout { display: grid; grid-template-columns: minmax(0, 1.25fr) minmax(260px, .8fr); gap: 24px; margin-top: 28px; align-items: start; }
.upload-fields { display: grid; gap: 20px; padding: 24px; margin: 0; border: 1px solid #ffffff15; border-radius: 8px; background: var(--surface); min-width: 0; }
.upload-fields label { display: grid; gap: 8px; font-size: 14px; }
.upload-fields input:not([type=file]), .upload-fields textarea { padding: 12px; border: 1px solid #ffffff20; border-radius: 10px; background: #ffffff06; color: var(--text); font: inherit; resize: vertical; }
.file-drop { padding: 28px 20px; border: 1px dashed #60eadb77; border-radius: 8px; background: #68f1e109; }
.file-drop svg { color: var(--accent); font-size: 28px; }
.local-preview { display: block; width: 100%; max-height: 32dvh; background: #06080a; margin-bottom: 14px; }
.file-drop input::file-selector-button { background: var(--accent-soft); color: var(--accent); padding: 8px 12px; margin-right: 12px; border: 0; cursor: pointer; }
.file-drop input { max-width: 100%; font-size: 12px; color: var(--muted); }
.file-drop strong { font-size: 13px; overflow-wrap: anywhere; }
.upload-progress-panel { padding: 24px; border-radius: 8px; background: var(--surface); border: 1px solid #ffffff15; }
.upload-progress-panel h2 { margin: 10px 0; font-size: 21px; }
.upload-progress-panel progress { width: 100%; height: 8px; accent-color: var(--accent); margin: 20px 0 8px; }
.upload-progress-panel strong { font-size: 22px; }
.upload-progress-panel strong span { font-size: 12px; font-weight: 400; }
.upload-actions { display: flex; gap: 10px; flex-wrap: wrap; margin: 22px 0 18px; }
.upload-note { color: var(--muted); font-size: 12px; line-height: 1.8; margin-bottom: 0; }
.upload-pending { margin-top: 36px; border-top: 1px solid #ffffff15; padding-top: 20px; }
.upload-pending h2 { margin: 0; font-size: 18px; }
.upload-pending-heading, .upload-pending-row { display: flex; justify-content: space-between; align-items: center; gap: 16px; }
.upload-pending-row { padding: 16px 0; border-bottom: 1px solid #ffffff10; }
.upload-pending-row > div { min-width: 0; overflow-wrap: anywhere; }
.upload-pending-row p { font-size: 12px; margin: 5px 0 0; }
.upload-pending-row button { flex-shrink: 0; }
.upload-login { padding: 28px; margin-top: 28px; border: 1px solid #ffffff15; border-radius: 8px; background: var(--surface); }
.muted { color: var(--muted); font-size: 13px; }
.form-error { color: #ff9984; font-size: 13px; line-height: 1.7; }
@media (max-width: 760px) { .upload-page { padding: 20px 16px 80px; } .upload-layout { grid-template-columns: 1fr; } .upload-fields, .upload-progress-panel { padding: 18px; } }
</style>
