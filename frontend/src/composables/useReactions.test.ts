import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { effectScope, reactive, type EffectScope } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { useInteractionStore, useReactions } from './useReactions'
import { useAuthStore } from '../stores/auth'
import { makeCard, makeUser } from '../test/fixtures'

interface Pending { body: Record<string, unknown>; resolve: (response: Response) => void; reject: (cause: Error) => void }
const pending: Pending[] = []
let scope: EffectScope
beforeEach(() => {
  setActivePinia(createPinia()); useAuthStore().setUser(makeUser(7)); scope = effectScope(); pending.length = 0
  vi.stubGlobal('fetch', vi.fn((_path: string, options: RequestInit) => new Promise<Response>((resolve, reject) => pending.push({ body: options.body ? JSON.parse(String(options.body)) : {}, resolve, reject }))))
})
afterEach(() => { scope.stop(); vi.unstubAllGlobals(); vi.useRealTimers() })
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

it('applies an accepted receipt to the retained card after the rail unmounts', async () => {
  const card = reactive(makeCard()), reaction = scope.run(() => useReactions(() => card))!
  const operation = reaction.toggle('like')
  scope.stop()
  respond(0, { accepted: true, command: { active: true, status: 'applied' } })
  await operation
  expect(card.reaction.liked).toBe(true)
  expect(card.counts.likes).toBe(1)
})

it('reconciles a rejected pending command after remount without changing another reaction', async () => {
  vi.useFakeTimers()
  const card = reactive(makeCard()), next = reactive(makeCard())
  const reaction = scope.run(() => useReactions(() => card))!
  const operation = reaction.toggle('like')
  respond(0, { accepted: true, command: { id: 'task', active: true, status: 'pending' } })
  await flushPromises()
  scope.stop()
  scope = effectScope()
  next.reaction.favorited = true
  scope.run(() => useReactions(() => next))
  expect(next.reaction.liked).toBe(true)
  await vi.advanceTimersByTimeAsync(601)
  respond(1, { id: 'task', active: true, status: 'rejected' })
  await flushPromises()
  respond(2, makeCard())
  await operation
  expect(next.reaction.liked).toBe(false)
  expect(next.reaction.favorited).toBe(true)
})

it('does not erase a favorite error when like succeeds', async () => {
  const card = reactive(makeCard()), reaction = scope.run(() => useReactions(() => card))!
  const favorite = reaction.toggle('favorite')
  pending[0]!.reject(new Error('favorite failed')); await favorite
  const message = reaction.feedback.value
  expect(message).toBeTruthy()
  const like = reaction.toggle('like')
  respond(1, { accepted: true, command: { active: true, status: 'applied' } })
  await like
  expect(reaction.feedback.value).toBe(message)
})

it('retries a failed terminal refresh and stops on a missing card', async () => {
  const store = useInteractionStore(), card = reactive(makeCard())
  const op = store.submit(card, 'favorite')
  respond(0, { accepted: true, command: { id: 'done', active: true, status: 'superseded' } })
  await flushPromises()
  pending[1]!.reject(new Error('offline'))
  await op
  store.recheck(card.video.id)
  respond(2, { id: 'done', status: 'superseded' })
  await flushPromises()
  pending[3]!.resolve(new Response('{}', { status: 404 }))
  await flushPromises()
  store.recheck(card.video.id)
  expect(pending).toHaveLength(4)
})
