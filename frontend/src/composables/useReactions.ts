import { onScopeDispose, ref, watch } from 'vue'
import { api, errorMessage } from '../api'
import { useAuthStore } from '../stores/auth'
import type { Card, ReactionReceipt } from '../types'

type Kind = 'like' | 'favorite'
export function useReactions(getCard: () => Card | undefined, unfavorited?: (id: number) => void) {
  const auth = useAuthStore()
  const busy = ref<Kind[]>([])
  const feedback = ref('')
  const pending = new Map<Kind, { active: boolean; request_id: string }>()
  let generation = 0
  watch([() => getCard()?.video.id, () => auth.epoch], () => {
    generation++; pending.clear(); busy.value = []; feedback.value = ''
  })
  onScopeDispose(() => { generation++ })

  async function toggle(kind: Kind): Promise<void> {
    const card = getCard()
    if (!card || busy.value.includes(kind) || !auth.requireUser()) return
    const epoch = auth.epoch, version = generation
    const selected = kind === 'like' ? 'liked' : 'favorited'
    const count = kind === 'like' ? 'likes' : 'favorites'
    const retrying = pending.has(kind)
    const intent = pending.get(kind) || { active: !card.reaction[selected], request_id: crypto.randomUUID() }
    pending.set(kind, intent); busy.value.push(kind); feedback.value = ''
    try {
      const receipt = await api<ReactionReceipt>('/videos/' + card.video.id + '/reactions/' + kind, { method: 'PUT', body: intent })
      if (epoch !== auth.epoch || version !== generation) return
      if (!receipt.accepted || typeof receipt.command?.active !== 'boolean' || !['pending', 'applied', 'rejected', 'superseded'].includes(receipt.command.status)) throw new Error('未收到有效的操作回执，请重试。')
      pending.delete(kind)
      const command = receipt.command
      if (command.status === 'rejected' || command.status === 'superseded' || (retrying && command.status === 'applied')) {
        const fresh = await api<Card>('/videos/' + card.video.id + '/card')
        if (epoch !== auth.epoch || version !== generation) return
        card.reaction = fresh.reaction; card.counts = fresh.counts
        feedback.value = command.status === 'rejected' ? '操作未执行，内容状态可能已变化。' : '已同步最新互动状态。'
        if (kind === 'favorite' && !fresh.reaction.favorited) unfavorited?.(card.video.id)
        return
      }
      if (card.reaction[selected] !== command.active) card.counts[count] = Math.max(0, card.counts[count] + (command.active ? 1 : -1))
      card.reaction[selected] = command.active
      feedback.value = command.status === 'pending' ? '已接收，公共计数将在后台更新。' : '已更新。'
      if (kind === 'favorite' && !command.active) unfavorited?.(card.video.id)
    } catch (cause) {
      if (epoch === auth.epoch && version === generation) feedback.value = errorMessage(cause)
    } finally { if (version === generation) busy.value = busy.value.filter(value => value !== kind) }
  }
  return { busy, feedback, toggle }
}
