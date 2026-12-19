import { computed, onScopeDispose, ref, watch } from 'vue'
import { api, ApiError, errorMessage, isAbort } from '../api'
import { useAuthStore } from '../stores/auth'
import { hashBlob } from './sha256'
import type { Video } from '../types'

export interface UploadPart { number: number; size: number; sha256: string }
export interface UploadSession {
  id: string; user_id: number; filename: string; kind: 'video' | 'cover'; mime: string
  size: number; sha256: string; chunk_size: number; part_count: number
  status: 'receiving' | 'completed' | 'cancelling' | 'expiring' | 'cancelled' | 'expired'
  media_path?: string; created_at: number; expires_at: number; received_parts: UploadPart[]
}
export interface PublishInput { video: File; cover?: File; title: string; description: string }
type Phase = 'idle' | 'hash' | 'upload' | 'assemble' | 'publish' | 'paused' | 'error' | 'done'
const MIB = 1024 * 1024

async function hashFile(file: File, signal: AbortSignal): Promise<string> {
  if (signal.aborted) throw aborted()
  if (file.size < 8 * MIB || typeof Worker === 'undefined') return hashBlob(file)
  let worker: Worker
  try { worker = new Worker(new URL('./hash.worker.ts', import.meta.url), { type: 'module' }) }
  catch { return hashBlob(file) }

  let stop: () => void
  try {
    return await new Promise<string>((resolve, reject) => {
      stop = () => reject(aborted())
      signal.addEventListener('abort', stop, { once: true })
      const fail = () => reject(new Error('文件校验失败，请重新选择文件。'))
      worker.onerror = fail
      worker.onmessageerror = fail
      worker.onmessage = ({ data }) => typeof data === 'string' ? resolve(data) : fail()
      worker.postMessage(file)
    })
  } finally {
    signal.removeEventListener('abort', stop!)
    worker.terminate()
  }
}

export function validateUploadFile(file: File, kind: 'video' | 'cover'): void {
  const supported = kind === 'video' ? ['video/mp4', 'video/webm'] : ['image/jpeg', 'image/png', 'image/webp']
  const maximum = (kind === 'video' ? 128 : 5) * MIB
  if (!supported.includes(file.type)) throw new Error(kind === 'video' ? '视频仅支持 MP4 或 WebM。' : '封面仅支持 JPG、PNG 或 WebP。')
  if (file.size <= 0 || file.size > maximum) throw new Error(kind === 'video' ? '视频不能为空，最大为 128 MB。' : '封面不能为空，最大为 5 MB。')
}

function aborted(): Error { return Object.assign(new Error('已暂停上传，重新选择同一文件可以继续。'), { name: 'AbortError' }) }
const intentTTL = 7 * 86400000

// Separate keys keep another publication (including another tab) from overwriting a lost receipt.
function publicationIntent(actor: number, key: string) {
  const prefix = `strata:pending-publication:v2:${actor}:`
  const storageKey = prefix + key
  const legacyKey = `strata:pending-publication:v1:${actor}`
  const now = Date.now()
  function read(name: string) {
    try {
      const entry = JSON.parse(localStorage.getItem(name) || 'null')
      if (typeof entry?.id === 'string' && /^[a-f0-9-]{36}$/.test(entry.id)) return entry
    } catch { /* Discard malformed receipts. */ }
  }
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const name = localStorage.key(i)
      if (name?.startsWith(prefix) && !(read(name)?.expires > now)) localStorage.removeItem(name)
    }
    const legacy = read(legacyKey)
    const old = read(storageKey)
    const id: string = old?.expires > now ? old.id : legacy?.key === key ? legacy.id : crypto.randomUUID()
    localStorage.setItem(storageKey, JSON.stringify({ id, expires: now + intentTTL }))
    if (read(storageKey)?.id !== id) throw new Error('storage unavailable')
    if (legacy?.key === key) localStorage.removeItem(legacyKey)
    return { id, clear() {
      try { if (read(storageKey)?.id === id) localStorage.removeItem(storageKey) } catch { /* Already published. */ }
    } }
  } catch {
    throw new Error('浏览器无法保存发布编号，请允许本地存储或清理空间后重试。已上传的媒体会保留。')
  }
}

export function useUpload() {
  const auth = useAuthStore()
  const busy = ref(false), phase = ref<Phase>('idle'), percent = ref(0), fileLabel = ref(''), error = ref('')
  const active = ref<UploadSession[]>([])
  const loadingActive = ref(false), activeError = ref('')
  let generation = 0, controller: AbortController | undefined, activeSequence = 0
  const canPause = computed(() => busy.value && (phase.value === 'hash' || phase.value === 'upload'))
  const phaseText = computed(() => ({ idle: '选择视频开始创作', hash: '正在校验文件', upload: '正在传输分片', assemble: '正在合并并校验媒体', publish: '正在确认发布结果', paused: '上传已暂停，可继续', error: '上传未完成，可重试', done: '作品已发布' }[phase.value]))

  function pause(): void { if (busy.value) controller?.abort() }
  function resetAccount(): void {
    generation++; activeSequence++; controller?.abort(); busy.value = false
    phase.value = 'idle'; percent.value = 0; error.value = ''; active.value = []; activeError.value = ''; loadingActive.value = false
  }
  watch(() => auth.epoch, resetAccount)
  onScopeDispose(() => { generation++; activeSequence++; controller?.abort() })

  async function refreshActive(): Promise<void> {
    const actor = auth.user?.id, epoch = auth.epoch, sequence = ++activeSequence
    if (!actor) { active.value = []; return }
    loadingActive.value = true; activeError.value = ''
    try {
      const result = await api<{ items: UploadSession[] }>('/me/uploads')
      if (auth.epoch === epoch && auth.user?.id === actor && sequence === activeSequence) active.value = result.items
    } catch (cause) {
      if (auth.epoch === epoch && sequence === activeSequence) activeError.value = errorMessage(cause, '暂时无法读取待完成上传，请重试。')
    } finally { if (sequence === activeSequence) loadingActive.value = false }
  }

  async function discard(session: UploadSession): Promise<void> {
    const epoch = auth.epoch
    try {
      await api(`/uploads/${session.id}`, { method: 'DELETE', headers: { 'X-Upload-Created-At': String(session.created_at) } })
    } finally {
      if (epoch === auth.epoch) await refreshActive()
    }
  }

  async function publish(input: PublishInput): Promise<Video> {
    if (busy.value) throw new Error('已有上传任务正在处理中，请稍候。')
    if (!auth.user) throw new Error('请先登录后发布作品。')
    validateUploadFile(input.video, 'video'); if (input.cover) validateUploadFile(input.cover, 'cover')
    const title = input.title.trim(), description = input.description.trim()
    if (!title || Array.from(title).length > 120 || Array.from(description).length > 2000) throw new Error('标题须为 1～120 个字符，介绍不能超过 2000 个字符。')
    const actor = auth.user.id, epoch = auth.epoch, version = ++generation
    controller?.abort(); controller = new AbortController(); const signal = controller.signal
    const current = () => auth.epoch === epoch && auth.user?.id === actor && generation === version
    const assertCurrent = () => { if (!current() || signal.aborted) throw aborted() }
    busy.value = true; phase.value = 'hash'; percent.value = 0; error.value = ''
    const total = input.video.size + (input.cover?.size || 0)
    let confirmed = 0
    const setProgress = (bytes: number) => { assertCurrent(); percent.value = Math.min(100, Math.round((confirmed + bytes) / total * 100)) }

    async function retryRateLimit<T>(operation: () => Promise<T>): Promise<T> {
      for (let attempt = 0; ; attempt++) {
        assertCurrent()
        try { return await operation() }
        catch (cause) {
          if (!(cause instanceof ApiError) || cause.status !== 429 || attempt >= 2) throw cause
          await new Promise<void>((resolve, reject) => {
            const timer = setTimeout(() => { signal.removeEventListener('abort', stop); resolve() }, 3000)
            function stop() { clearTimeout(timer); signal.removeEventListener('abort', stop); reject(aborted()) }
            signal.addEventListener('abort', stop, { once: true })
            if (signal.aborted) stop()
          })
        }
      }
    }

    async function upload(file: File, kind: 'video' | 'cover'): Promise<string> {
      phase.value = 'hash'; fileLabel.value = file.name
      const sha256 = await hashFile(file, signal); assertCurrent()
      const session = await retryRateLimit(() => api<UploadSession>('/uploads', { method: 'POST', body: { filename: file.name, size: file.size, mime: file.type, kind, sha256 }, signal }))
      assertCurrent()
      if (session.status === 'completed' && session.media_path) { confirmed += file.size; setProgress(0); return session.media_path }
      const received = new Map(session.received_parts.map(part => [part.number, part]))
      let accepted = session.received_parts.reduce((sum, part) => sum + part.size, 0)
      setProgress(accepted); phase.value = 'upload'
      for (let number = 0; number < session.part_count; number++) {
        if (received.has(number)) continue
        assertCurrent()
        const chunk = file.slice(number * session.chunk_size, Math.min(file.size, (number + 1) * session.chunk_size))
        const digest = await hashBlob(chunk); assertCurrent()
        await retryRateLimit(() => api<UploadPart>(`/uploads/${session.id}/parts/${number}`, { method: 'PUT', body: chunk, headers: { 'Content-Type': 'application/octet-stream', 'X-Chunk-SHA256': digest }, signal }))
        assertCurrent(); accepted += chunk.size; setProgress(accepted)
      }
      phase.value = 'assemble'
      const complete = await retryRateLimit(() => api<{ media_path: string }>(`/uploads/${session.id}/complete`, { method: 'POST', signal }))
      assertCurrent(); confirmed += file.size; setProgress(0); return complete.media_path
    }

    try {
      const media_path = await upload(input.video, 'video')
      const cover_path = input.cover ? await upload(input.cover, 'cover') : ''
      assertCurrent(); phase.value = 'publish'
      const payload = { title, description, media_path, cover_path }
      const key = await hashBlob(new Blob([JSON.stringify({ actor, ...payload })])); assertCurrent()
      const intent = publicationIntent(actor, key)
      const video = await retryRateLimit(() => api<Video>('/videos', { method: 'POST', body: { ...payload, request_id: intent.id }, signal }))
      assertCurrent()
      intent.clear(); phase.value = 'done'
      void refreshActive(); return video
    } catch (cause) {
      if (!current()) throw aborted()
      phase.value = isAbort(cause) || signal.aborted ? 'paused' : 'error'
      error.value = phase.value === 'paused' ? '已暂停。分片已保存在服务器，重新选择同一文件可以继续。' : errorMessage(cause, '上传或发布失败，已确认分片会保留，请重试。')
      void refreshActive(); throw cause
    } finally { if (current()) { busy.value = false; controller = undefined } }
  }

  return { busy, phase, phaseText, percent, fileLabel, error, active, loadingActive, activeError, canPause, publish, pause, refreshActive, discard }
}
