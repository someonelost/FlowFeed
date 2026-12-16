import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api, ApiError, setSessionHooks } from './api'

beforeEach(() => { setSessionHooks({ epoch: () => 1, unauthorized: () => {} }) })
afterEach(() => vi.unstubAllGlobals())

describe('API boundary', () => {
  it('refuses a rounded numeric ID before it can be used for a different work', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ items: [{ video: { id: 2 ** 53 } }] })))
    await expect(api('/feed')).rejects.toMatchObject({ code: 'unsafe_id' })
  })

  it('serializes JSON without changing caller options and sends same-origin cookies', async () => {
    const fetch = vi.fn().mockResolvedValue(Response.json({ ok: true }))
    vi.stubGlobal('fetch', fetch)
    const options = { method: 'POST', body: { active: true } }
    await api('/example', options)
    expect(options.body).toEqual({ active: true })
    expect(fetch).toHaveBeenCalledWith('/api/v1/example', expect.objectContaining({ credentials: 'same-origin', body: '{"active":true}' }))
  })

  it('keeps uploaded buffers, blobs and multipart data as raw bodies', async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(Response.json({ ok: true })))
    vi.stubGlobal('fetch', fetch)
    const bodies = [new Uint8Array([1, 2, 3]), new ArrayBuffer(4), new Blob(['test']), new FormData()]
    for (const body of bodies) {
      await api('/upload', { method: 'PUT', body })
      const options = fetch.mock.calls.at(-1)?.[1] as RequestInit
      expect(options.body).toBe(body)
      expect(new Headers(options.headers).get('Content-Type')).toBeNull()
    }
  })

  it('distinguishes timeouts from navigation cancellations and allows slow chunk requests', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', vi.fn((_url: string, { signal }: RequestInit) =>
      new Promise((_resolve, reject) => signal!.addEventListener('abort', () => reject(signal!.reason)))))
    try {
      const request = expect(api('/feed')).rejects.toMatchObject({ code: 'timeout' })
      const controller = new AbortController()
      const upload = expect(api('/uploads/one/parts/0', { signal: controller.signal })).rejects.toHaveProperty('name', 'AbortError')
      await vi.advanceTimersByTimeAsync(15001)
      await request
      controller.abort()
      await upload
      expect(vi.getTimerCount()).toBe(0)
    } finally { vi.useRealTimers() }
  })

  it('preserves aborts and translates transport and legacy server failures', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new DOMException('aborted', 'AbortError')))
    await expect(api('/feed')).rejects.toHaveProperty('name', 'AbortError')
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))
    await expect(api('/feed')).rejects.toMatchObject({ status: 0, message: '网络连接失败，请检查网络或稍后重试。' })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ error: { message: 'credentials invalid', code: 'unauthorized' } }, { status: 401 })))
    await expect(api('/me')).rejects.toEqual(expect.objectContaining({ status: 401, code: 'unauthorized', message: '登录状态无效或已过期，请重新登录。' }))
  })

  it('reports the request epoch to the session handler and excludes failed logins', async () => {
    let resolve!: (response: Response) => void
    let epoch = 1
    const unauthorized = vi.fn()
    setSessionHooks({ epoch: () => epoch, unauthorized })
    vi.stubGlobal('fetch', vi.fn().mockReturnValue(new Promise<Response>(yes => { resolve = yes })))
    const pending = api('/me')
    epoch = 2
    resolve(Response.json({ error: {} }, { status: 401 }))
    await expect(pending).rejects.toBeInstanceOf(ApiError)
    expect(unauthorized).toHaveBeenCalledWith(1)
    unauthorized.mockClear()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ error: {} }, { status: 401 })))
    await expect(api('/auth/login', { method: 'POST', body: {} })).rejects.toBeInstanceOf(ApiError)
    expect(unauthorized).not.toHaveBeenCalled()
  })
})
