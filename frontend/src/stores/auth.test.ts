import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { api } from '../api'
import { useAuthStore } from './auth'
import type { User } from '../types'

const user: User = { id: 7, username: 'owner', display_name: 'Owner', bio: '', role: 'user', created_at: 1 }
beforeEach(() => setActivePinia(createPinia()))
afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers() })

it('coalesces startup identity reads and a late startup failure cannot clear a new login', async () => {
  let finish!: (response: Response) => void
  const fetch = vi.fn().mockReturnValue(new Promise<Response>(yes => { finish = yes }))
  vi.stubGlobal('fetch', fetch)
  const auth = useAuthStore()
  const first = auth.ensure(), second = auth.ensure()
  expect(fetch).toHaveBeenCalledTimes(1)
  auth.setUser(user)
  finish(Response.json({ error: {} }, { status: 401 }))
  await Promise.all([first, second])
  expect(auth.user?.id).toBe(7)
  expect(auth.ready).toBe(true)
})

it('a private request from the previous session cannot sign out a later login of the same account', async () => {
  let finish!: (response: Response) => void
  vi.stubGlobal('fetch', vi.fn().mockReturnValue(new Promise<Response>(yes => { finish = yes })))
  const auth = useAuthStore()
  auth.setUser(user)
  const request = api('/me/sessions')
  const previous = auth.epoch
  auth.setUser(null); auth.setUser(user)
  expect(auth.epoch).toBeGreaterThan(previous)
  finish(Response.json({ error: {} }, { status: 401 }))
  await expect(request).rejects.toHaveProperty('status', 401)
  expect(auth.user?.id).toBe(7)
})

it('an unsuccessful login does not replace an existing identity', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ error: { message: '用户名或密码错误，请重新输入。' } }, { status: 401 })))
  const auth = useAuthStore(); auth.setUser(user)
  const version = auth.epoch
  await expect(auth.login('owner', 'not-a-valid-password')).rejects.toHaveProperty('status', 401)
  expect(auth.user?.id).toBe(7)
  expect(auth.epoch).toBe(version)
})

it('ignores an old 401 during and after a successful same-account login', async () => {
  let finishFirst!: (r: Response) => void, finishSecond!: (r: Response) => void, finishLogin!: (r: Response) => void
  vi.stubGlobal('fetch', vi.fn()
    .mockImplementationOnce(() => new Promise<Response>(r => { finishFirst = r }))
    .mockImplementationOnce(() => new Promise<Response>(r => { finishSecond = r }))
    .mockImplementationOnce(() => new Promise<Response>(r => { finishLogin = r })))
  const auth = useAuthStore(); auth.setUser(user)
  const first = api('/me').catch(error => error.status)
  const second = api('/me').catch(error => error.status)
  const version = auth.epoch
  const login = auth.login('owner', 'correct-password')
  finishFirst(new Response(null, { status: 401 }))
  expect(await first).toBe(401)
  finishLogin(Response.json({ user }))
  await login
  finishSecond(new Response(null, { status: 401 }))
  expect(await second).toBe(401)
  expect(auth.user?.id).toBe(7)
  expect(auth.epoch).toBeGreaterThan(version)
})

it('binds requests to the displayed account and never retries a write after a cookie switch', async () => {
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ error: { code: 'session_changed' } }, { status: 409 }))
    .mockResolvedValueOnce(Response.json({ ...user, id: 8 }))
  vi.stubGlobal('fetch', fetch)
  const auth = useAuthStore(); auth.setUser(user)
  await expect(api('/videos/42', { method: 'DELETE' })).rejects.toMatchObject({ code: 'session_changed' })
  await auth.ensure()
  expect(fetch.mock.calls.map(([url]) => url)).toEqual(['/api/v1/videos/42', '/api/v1/me'])
  expect(fetch.mock.calls[0]![1].headers.get('X-Strata-User')).toBe('7')
  expect(fetch.mock.calls[1]![1].headers.has('X-Strata-User')).toBe(false)
  expect(auth.user?.id).toBe(8)
})

it('checks the current cookie on resume without resetting same-account form state', async () => {
  const fetch = vi.fn().mockResolvedValueOnce(Response.json(user)).mockResolvedValueOnce(Response.json({ ...user, id: 9 }))
  vi.stubGlobal('fetch', fetch)
  const auth = useAuthStore(); auth.setUser(user)
  const original = auth.user, version = auth.epoch
  await Promise.all([auth.ensure(true), auth.ensure(true)])
  expect(auth.user).toBe(original)
  expect(fetch).toHaveBeenCalledTimes(1)
  await auth.ensure(true)
  expect(auth.user?.id).toBe(9)
  expect(auth.epoch).toBeGreaterThan(version)
})

it('checks the displayed account for profile writes and ignores late conflicts', async () => {
  let finish!: (response: Response) => void
  const fetch = vi.fn().mockReturnValue(new Promise<Response>(resolve => { finish = resolve }))
  vi.stubGlobal('fetch', fetch)
  const auth = useAuthStore(); auth.setUser(user)
  const pending = api('/me', { method: 'PATCH', body: { bio: 'old' } })
  expect(fetch.mock.calls[0]![1].headers.get('X-Strata-User')).toBe('7')
  auth.setUser({ ...user, id: 9 })
  finish(Response.json({ error: { code: 'session_changed' } }, { status: 409 }))
  await expect(pending).rejects.toMatchObject({ status: 409 })
  expect(auth.user?.id).toBe(9)
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('retries a transient initialization failure on the next ensure', async () => {
  const request = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(Response.json(user))
  vi.stubGlobal('fetch', request)
  const auth = useAuthStore()
  await auth.ensure()
  await auth.ensure()
  expect(auth.user?.id).toBe(user.id)
  expect(request).toHaveBeenCalledTimes(2)
})
