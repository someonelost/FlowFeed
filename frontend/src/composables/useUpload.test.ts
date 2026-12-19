import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, type EffectScope } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { Blob as NodeBlob, File as NodeFile } from 'node:buffer'
import { webcrypto } from 'node:crypto'
import { api, ApiError, type ApiOptions } from '../api'
import { useAuthStore } from '../stores/auth'
import { useUpload, validateUploadFile, type UploadSession } from './useUpload'
import type { User, Video } from '../types'

vi.mock('../api', async importOriginal => ({ ...await importOriginal<typeof import('../api')>(), api: vi.fn() }))
const mockedApi = vi.mocked(api)
const actor: User = { id: 7, username: 'uploader', display_name: '上传者', bio: '', role: 'user', created_at: 1 }
const published: Video = { id: 42, author_id: 7, title: '新作品', description: '', media_path: '/media/7/test.mp4', cover_path: '', status: 'published', created_at: 1, published_at: 1 }
const chunkSize = 4 * 1024 * 1024
let scopes: EffectScope[] = []

function file(size = 8, type = 'video/mp4'): File { return new File([new Uint8Array(size)], 'sample.mp4', { type }) }
function task() { const scope = effectScope(); scopes.push(scope); return scope.run(() => useUpload())! }
function session(input: Record<string, unknown>, fields: Partial<UploadSession> = {}): UploadSession {
  return { id: 'a'.repeat(32), user_id: 7, filename: String(input.filename), kind: input.kind as 'video', mime: String(input.mime), size: Number(input.size), sha256: String(input.sha256), chunk_size: chunkSize, part_count: Math.ceil(Number(input.size) / chunkSize), status: 'receiving', created_at: 1, expires_at: Date.now() + 3600000, received_parts: [], ...fields }
}
function mockHappy(fields: Partial<UploadSession> = {}) {
  mockedApi.mockImplementation(async <T>(path: string, options?: ApiOptions): Promise<T> => {
    if (path === '/uploads') return session(options?.body as Record<string, unknown>, fields) as T
    if (path.includes('/parts/')) return { number: Number(path.split('/').at(-1)), size: (options?.body as Blob).size, sha256: new Headers(options?.headers).get('X-Chunk-SHA256') } as T
    if (path.endsWith('/complete')) return { media_path: '/media/7/test.mp4' } as T
    if (path === '/videos') return published as T
    if (path === '/me/uploads') return { items: [] } as T
    return { ok: true } as T
  })
}

beforeEach(() => {
  const storage = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    get length() { return storage.size },
    key: (index: number) => Array.from(storage.keys())[index] ?? null,
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => { storage.set(key, value) },
    removeItem: (key: string) => { storage.delete(key) },
  })
  mockedApi.mockReset(); setActivePinia(createPinia())
  vi.stubGlobal('crypto', webcrypto); vi.stubGlobal('Blob', NodeBlob); vi.stubGlobal('File', NodeFile)
  useAuthStore().setUser(actor)
})
afterEach(() => { for (const scope of scopes) scope.stop(); scopes = []; vi.unstubAllGlobals() })

describe('persistent resumable upload', () => {
  it('stops the background digest on pause before starting an upload', async () => {
    const terminate = vi.fn()
    vi.stubGlobal('Worker', class { terminate = terminate; postMessage() {} })
    const current = task()
    const result = current.publish({ video: file(2 * chunkSize), title: '光场', description: '' })
    current.pause()
    await expect(result).rejects.toHaveProperty('name', 'AbortError')
    expect(terminate).toHaveBeenCalledOnce()
    expect(current.phase.value).toBe('paused')
    expect(mockedApi.mock.calls.some(([path]) => path === '/uploads')).toBe(false)
  })

  it('validates formats and sizes before any request', async () => {
    expect(() => validateUploadFile(file(5, 'text/plain'), 'video')).toThrow('MP4')
    expect(() => validateUploadFile(file(0), 'video')).toThrow('不能为空')
    const current = task()
    await expect(current.publish({ video: file(2, 'text/plain'), title: '作品', description: '' })).rejects.toThrow('MP4')
    expect(mockedApi).not.toHaveBeenCalled()
  })

  it('resumes after reselecting the file and only sends missing parts', async () => {
    mockHappy({ received_parts: [{ number: 0, size: chunkSize, sha256: 'f'.repeat(64) }] })
    const current = task()
    await expect(current.publish({ video: file(chunkSize + 8), title: '作品', description: '' })).resolves.toEqual(published)
    const parts = mockedApi.mock.calls.filter(([path]) => path.includes('/parts/'))
    expect(parts).toHaveLength(1); expect(parts[0]?.[0]).toMatch(/\/parts\/1$/)
    expect((parts[0]?.[1]?.body as Blob).size).toBe(8)
    expect(new Headers(parts[0]?.[1]?.headers).get('Content-Type')).toBe('application/octet-stream')
    expect(new Headers(parts[0]?.[1]?.headers).get('X-Chunk-SHA256')).toMatch(/^[a-f0-9]{64}$/)
    expect(current.phase.value).toBe('done'); expect(current.percent.value).toBe(100)
  })

  it('reuses completed media without sending parts or remerging', async () => {
    mockHappy({ status: 'completed', media_path: '/media/7/test.mp4' })
    const current = task(); await current.publish({ video: file(), title: '作品', description: '' })
    expect(mockedApi.mock.calls.some(([path]) => path.includes('/parts/') || path.endsWith('/complete'))).toBe(false)
    expect(mockedApi).toHaveBeenCalledWith('/videos', expect.objectContaining({ body: expect.objectContaining({ media_path: '/media/7/test.mp4', request_id: expect.any(String) }) }))
  })

  it('keeps the publication identity after a lost response and a new page instance', async () => {
    mockHappy({ status: 'completed', media_path: '/media/7/test.mp4' })
    const happy = mockedApi.getMockImplementation()!
    let publications = 0
    mockedApi.mockImplementation(async <T>(path: string, options?: ApiOptions): Promise<T> => {
      if (path === '/videos' && publications++ === 0) throw new ApiError('网络连接失败，请稍后重试。', 0)
      return happy(path, options) as Promise<T>
    })
    const input = { video: file(), title: '作品', description: '同一个意图' }
    await expect(task().publish(input)).rejects.toMatchObject({ status: 0 })
    await task().publish(input)
    const receipts = mockedApi.mock.calls.filter(([path]) => path === '/videos').map(([, options]) => (options?.body as { request_id: string }).request_id)
    expect(receipts).toHaveLength(2); expect(receipts[0]).toBe(receipts[1])
    expect(localStorage.getItem('strata:pending-publication:v1:7')).toBeNull()
  })

  it('preserves A across a lost acknowledgement, a completed B and a reload', async () => {
    mockHappy({ status: 'completed', media_path: '/media/7/test.mp4' })
    const happy = mockedApi.getMockImplementation()!
    const ids: string[] = []
    mockedApi.mockImplementation(async <T>(path: string, options?: ApiOptions): Promise<T> => {
      if (path === '/videos') {
        ids.push((options?.body as { request_id: string }).request_id)
        if (ids.length === 1) throw new ApiError('网络连接失败', 0)
      }
      return happy(path, options) as Promise<T>
    })
    const a = { video: file(), title: '作品 A', description: '' }
    await expect(task().publish(a)).rejects.toMatchObject({ status: 0 })
    await task().publish({ ...a, title: '作品 B' })
    expect(localStorage.length).toBe(1)
    await task().publish(a)
    expect(ids[0]).toBe(ids[2])
    expect(ids[0]).not.toBe(ids[1])
    expect(localStorage.length).toBe(0)
  })

  it('assigns a new publication identity for edited input while reusing media', async () => {
    mockHappy({ status: 'completed', media_path: '/media/7/test.mp4' })
    const happy = mockedApi.getMockImplementation()!; let publications = 0
    mockedApi.mockImplementation(async <T>(path: string, options?: ApiOptions): Promise<T> => {
      if (path === '/videos' && publications++ === 0) throw new ApiError('网络连接失败，请稍后重试。', 0)
      return happy(path, options) as Promise<T>
    })
    const current = task(), video = file()
    await expect(current.publish({ video, title: '初始标题', description: '' })).rejects.toThrow()
    await current.publish({ video, title: '新的创作意图', description: '' })
    const ids = mockedApi.mock.calls.filter(([path]) => path === '/videos').map(([, options]) => (options?.body as { request_id: string }).request_id)
    expect(ids[0]).not.toBe(ids[1])
  })

  it('does not publish when the request identity cannot survive a refresh', async () => {
    mockHappy({ status: 'completed', media_path: '/media/7/test.mp4' })
    const failure = vi.spyOn(localStorage, 'setItem').mockImplementation(() => { throw new DOMException('quota', 'QuotaExceededError') })
    await expect(task().publish({ video: file(), title: '作品', description: '' })).rejects.toThrow('浏览器无法保存发布编号')
    expect(mockedApi.mock.calls.some(([path]) => path === '/videos')).toBe(false)
    failure.mockRestore()
  })

  it('rejects a duplicate submit while a publication is awaiting confirmation', async () => {
    mockHappy({ status: 'completed', media_path: '/media/7/test.mp4' })
    const happy = mockedApi.getMockImplementation()!; let resolve!: (value: Video) => void
    mockedApi.mockImplementation(<T>(path: string, options?: ApiOptions): Promise<T> => path === '/videos' ? new Promise<Video>(yes => { resolve = yes }) as Promise<T> : happy(path, options) as Promise<T>)
    const current = task(), input = { video: file(), title: '作品', description: '' }, pending = current.publish(input)
    await vi.waitFor(() => expect(resolve).toBeTypeOf('function'))
    await expect(current.publish(input)).rejects.toThrow('已有上传任务')
    resolve(published); await pending
  })

  it('pauses an active part without losing the ability to retry', async () => {
    mockHappy(); const happy = mockedApi.getMockImplementation()!
    mockedApi.mockImplementation(<T>(path: string, options?: ApiOptions): Promise<T> => {
      if (path.includes('/parts/')) return new Promise<T>((_, reject) => options?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')), { once: true }))
      return happy(path, options) as Promise<T>
    })
    const current = task(), pending = current.publish({ video: file(), title: '作品', description: '' })
    await vi.waitFor(() => expect(current.phase.value).toBe('upload'))
    current.pause(); await expect(pending).rejects.toHaveProperty('name', 'AbortError')
    expect(current.phase.value).toBe('paused'); expect(current.busy.value).toBe(false)
    expect(current.error.value).toContain('重新选择同一文件')
  })

  it('ignores an old successful publication after logout and login of the same account', async () => {
    mockHappy({ status: 'completed', media_path: '/media/7/test.mp4' })
    const happy = mockedApi.getMockImplementation()!; let resolve!: (value: Video) => void
    mockedApi.mockImplementation(<T>(path: string, options?: ApiOptions): Promise<T> => path === '/videos' ? new Promise<Video>(yes => { resolve = yes }) as Promise<T> : happy(path, options) as Promise<T>)
    const current = task(), pending = current.publish({ video: file(), title: '作品', description: '' })
    await vi.waitFor(() => expect(resolve).toBeTypeOf('function'))
    const auth = useAuthStore(); auth.setUser(null); await nextTick(); auth.setUser(actor); await nextTick()
    resolve(published); await expect(pending).rejects.toHaveProperty('name', 'AbortError')
    expect(current.phase.value).toBe('idle'); expect(current.percent.value).toBe(0); expect(current.busy.value).toBe(false)
  })

  it('cancels only the displayed upload attempt and reloads after a stale cancellation', async () => {
    const current = task()
    const old = session({ size: 10 }, { created_at: 321 })
    const reopened = { ...old, created_at: 322 }
    mockedApi.mockRejectedValueOnce(new ApiError('状态已变化', 409, 'conflict')).mockResolvedValueOnce({ items: [reopened] })
    await expect(current.discard(old)).rejects.toMatchObject({ status: 409 })
    expect(mockedApi).toHaveBeenCalledWith('/uploads/' + old.id, { method: 'DELETE', headers: { 'X-Upload-Created-At': '321' } })
    expect(current.active.value[0]?.created_at).toBe(322)
  })

  it('suppresses the late older active-session list', async () => {
    const pending: ((value: { items: UploadSession[] }) => void)[] = []
    mockedApi.mockImplementation(<T>() => new Promise<{ items: UploadSession[] }>(resolve => { pending.push(resolve) }) as Promise<T>)
    const current = task(), first = current.refreshActive(), latest = current.refreshActive()
    pending[1]!({ items: [session({ filename: 'new.mp4', mime: 'video/mp4', kind: 'video', size: 8, sha256: 'b'.repeat(64) })] }); await latest
    pending[0]!({ items: [session({ filename: 'old.mp4', mime: 'video/mp4', kind: 'video', size: 8, sha256: 'a'.repeat(64) })] }); await first
    expect(current.active.value[0]?.filename).toBe('new.mp4'); expect(current.loadingActive.value).toBe(false)
  })
})
