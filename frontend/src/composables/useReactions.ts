import { computed, reactive, shallowRef, watch, watchEffect } from 'vue'
import { defineStore } from 'pinia'
import { api, ApiError, errorMessage } from '../api'
import { useAuthStore } from '../stores/auth'
import type { Card, ReactionCommand, ReactionReceipt } from '../types'

type Kind = 'like' | 'favorite'
type Intent = { active: boolean; request_id: string }
const kinds: Kind[] = ['like', 'favorite']

// An interaction belongs to an account and a work, even when its player is gone.
export const useInteractionStore = defineStore('interactions', () => {
  const auth = useAuthStore()
  const busy = reactive(new Set<string>())
  const feedback = reactive(new Map<string, string>())
  const feedChange = shallowRef<{ deleted: number } | { author: number; following: boolean }>()
  const favoriteChange = shallowRef<{ card: Card; confirmed: boolean }>()
  const unresolved = new Map<string, { card: Card; kind: Kind; command: string }>()
  const pending = new Map<string, Intent>()
  const tracking = new Map<string, AbortController>()
  const updates = reactive(new Map<string, { active: boolean; count: number; until: number }>())
  watch(() => auth.epoch, () => {
    for (const controller of tracking.values()) controller.abort()
    unresolved.clear(); favoriteChange.value = undefined; feedChange.value = undefined
    tracking.clear(); pending.clear(); busy.clear(); updates.clear(); feedback.clear()
  }, { flush: 'sync' })

  function sync(card: Card) {
    for (const kind of kinds) {
      const key = card.video.id + ':' + kind
      const change = updates.get(key)
      if (!change || change.until < Date.now()) continue
      card.reaction[kind === 'like' ? 'liked' : 'favorited'] = change.active
      card.counts[kind === 'like' ? 'likes' : 'favorites'] = change.count
    }
  }

  async function submit(card: Card, kind: Kind, checkCommand?: string) {
    const id = card.video.id, key = id + ':' + kind, epoch = auth.epoch
    if (busy.has(key) || !auth.requireUser() || (checkCommand && tracking.has(key))) return
    const selected = kind === 'like' ? 'liked' : 'favorited'
    const count = kind === 'like' ? 'likes' : 'favorites'
    const retrying = pending.has(key)
    const intent = pending.get(key) || { active: !card.reaction[selected], request_id: crypto.randomUUID() }
    tracking.get(key)?.abort()
    const controller = new AbortController()
    tracking.set(key, controller)
    const current = () => auth.epoch === epoch && tracking.get(key) === controller
    if (!checkCommand) {
      unresolved.delete(key)
      pending.set(key, intent)
      busy.add(key)
      feedback.delete(key)
    }
    if (pending.size > 400) pending.delete(pending.keys().next().value!)
    function record(fresh?: Card) {
      updates.set(key, { active: card.reaction[selected], count: card.counts[count], until: Date.now() + 6000 })
      if (updates.size > 400) updates.delete(updates.keys().next().value!)
      if (kind === 'favorite') favoriteChange.value = { card: fresh ?? card, confirmed: !!fresh }
    }
    async function reconcile(command: ReactionCommand) {
      if (command.status === 'rejected' || command.status === 'superseded' || retrying || checkCommand) {
        const fresh = await api<Card>('/videos/' + id + '/card', { signal: controller.signal })
        if (!current()) return
        card.reaction[selected] = fresh.reaction[selected]
        card.counts[count] = fresh.counts[count]
        record(fresh)
      }
      unresolved.delete(key)
      if (command.status === 'rejected') feedback.set(key, '操作未执行，已同步最新状态。')
      else feedback.delete(key)
    }
    try {
      if (checkCommand) {
        const result = await api<ReactionCommand>('/reaction-commands/' + encodeURIComponent(checkCommand), { signal: controller.signal })
        if (current() && result.status !== 'pending') await reconcile(result)
        return
      }
      const receipt = await api<ReactionReceipt>('/videos/' + id + '/reactions/' + kind, { method: 'PUT', body: intent, signal: controller.signal })
      if (!current()) return
      if (!receipt.accepted || typeof receipt.command?.active !== 'boolean' || !['pending', 'applied', 'rejected', 'superseded'].includes(receipt.command.status)) throw new Error('未收到有效的操作回执，请重试。')
      pending.delete(key)
      let command = receipt.command
      if (command.id && (command.status !== 'applied' || retrying)) {
        unresolved.set(key, { card, kind, command: command.id })
        if (unresolved.size > 200) unresolved.delete(unresolved.keys().next().value!)
      }
      if (command.status === 'rejected' || command.status === 'superseded' || (retrying && command.status === 'applied')) {
        await reconcile(command)
        return
      }
      if (card.reaction[selected] !== command.active) card.counts[count] = Math.max(0, card.counts[count] + (command.active ? 1 : -1))
      card.reaction[selected] = command.active
      if (command.status === 'pending') feedback.set(key, '已接收，正在同步。')
      record()
      if (command.status !== 'pending' || !command.id) return
      busy.delete(key)
      for (const delay of [600, 1500, 3500]) {
        await new Promise(resolve => setTimeout(resolve, delay))
        if (!current()) return
        command = await api<ReactionCommand>('/reaction-commands/' + encodeURIComponent(receipt.command.id), { signal: controller.signal })
        if (!current()) return
        if (command.status !== 'pending') { await reconcile(command); return }
      }
      feedback.set(key, '已接收，后台仍在处理。')
    } catch (cause) {
      if (current()) {
        if (cause instanceof ApiError && cause.status === 404) unresolved.delete(key)
        feedback.set(key, errorMessage(cause))
      }
    } finally {
      if (current()) { busy.delete(key); tracking.delete(key) }
      if (feedback.size > 200) feedback.delete(feedback.keys().next().value!)
    }
  }
  // No timer after the initial polling window. Revisit only outstanding commands.
  function recheck(id?: number, includeFavorites = false) {
    let remaining = 4
    for (const [key, item] of [...unresolved]) {
      if (tracking.has(key)) continue
      if (item.card.video.id !== id && !(includeFavorites && item.kind === 'favorite')) continue
      unresolved.delete(key)
      unresolved.set(key, item)
      void submit(item.card, item.kind, item.command)
      if (--remaining === 0) break
    }
  }
  return { busy, feedback, submit, sync, favoriteChange, feedChange, recheck }
})

export function useReactions(getCard: () => Card | undefined) {
  const store = useInteractionStore()
  const busy = computed(() => kinds.filter(kind => store.busy.has(getCard()?.video.id + ':' + kind)))
  const feedback = computed(() => kinds.map(kind => store.feedback.get(getCard()?.video.id + ':' + kind)).filter(Boolean).join(' · '))
  watchEffect(() => { const card = getCard(); if (card) store.sync(card) })
  async function toggle(kind: Kind) {
    const card = getCard()
    if (card) await store.submit(card, kind)
  }
  return { busy, feedback, toggle }
}
