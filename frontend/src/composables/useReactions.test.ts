import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { effectScope, reactive, type EffectScope } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { useReactions } from './useReactions'
import { useAuthStore } from '../stores/auth'
import { makeCard, makeUser } from '../test/fixtures'

interface Pending { body: Record<string, unknown>; resolve: (response: Response) => void; reject: (cause: Error) => void }
const pending: Pending[] = []
let scope: EffectScope
beforeEach(() => {
  setActivePinia(createPinia()); useAuthStore().setUser(makeUser(7)); scope = effectScope(); pending.length = 0
  vi.stubGlobal('fetch', vi.fn((_path: string, options: RequestInit) => new Promise<Response>((resolve, reject) => pending.push({ body: options.body ? JSON.parse(String(options.body)) : {}, resolve, reject }))))
})
afterEach(() => { scope.stop(); vi.unstubAllGlobals() })
const respond = (index: number, body: unknown) => pending[index]!.resolve(new Response(JSON.stringify(body), { status: 200 }))

it('a lost receipt retains request identity and terminal replay reads current state', async () => {
  const card = reactive(makeCard()), reaction = scope.run(() => useReactions(() => card))!
  const first = reaction.toggle('like'); pending[0]!.reject(new Error('response lost')); await first
  const retry = reaction.toggle('like')
  expect(pending[1]!.body.request_id).toBe(pending[0]!.body.request_id)
  respond(1, { accepted: true, command: { active: true, status: 'applied' } }); await flushPromises()
  const fresh = makeCard(); fresh.counts.likes = 7
  respond(2, fresh); await retry
  expect(card.reaction.liked).toBe(false); expect(card.counts.likes).toBe(7)
})
it('a late receipt after logout and same-account login cannot mutate the new session', async () => {
  const card = reactive(makeCard()), reaction = scope.run(() => useReactions(() => card))!
  const operation = reaction.toggle('like'), auth = useAuthStore()
  auth.setUser(null); auth.setUser(makeUser(7)); await flushPromises()
  respond(0, { accepted: true, command: { active: true, status: 'pending' } }); await operation
  expect(card.reaction.liked).toBe(false); expect(card.counts.likes).toBe(0)
})
