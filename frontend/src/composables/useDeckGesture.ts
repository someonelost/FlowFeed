import { ref, type Ref } from 'vue'
import { FeedNavigation } from './feedNavigation'

type Step = 1 | -1

export function useDeckGesture(deck: Ref<HTMLElement | undefined>, advance: (step: Step) => void) {
  const wheelGesture = new FeedNavigation()
  const dragging = ref(false)
  let pointer: number | undefined
  let originX = 0, originY = 0, offset = 0
  let blockClick = false
  let axis: 'x' | 'y' | undefined
  let started = 0

  function move(event: PointerEvent): void {
    const el = deck.value
    if (!el) return
    if (pointer !== event.pointerId) {
      if (pointer === undefined && event.pointerType === 'mouse') {
        el.style.setProperty('--shift', (event.clientX / window.innerWidth - .5) * 24 + 'px')
      }
      return
    }
    const x = event.clientX - originX, y = event.clientY - originY
    if (!axis && Math.max(Math.abs(x), Math.abs(y)) >= 9) axis = Math.abs(x) >= Math.abs(y) ? 'x' : 'y'
    const delta = axis === 'x' ? x : y
    if (!dragging.value && Math.abs(delta) < 9) return
    if (!dragging.value) el.setPointerCapture(event.pointerId)
    dragging.value = true
    blockClick = true
    offset = Math.max(-160, Math.min(160, delta))
    el.style.setProperty('--drag', offset + 'px')
  }

  function start(event: PointerEvent): void {
    if (!event.isPrimary || event.button !== 0 || pointer !== undefined) return
    blockClick = false
    const target = event.target as HTMLElement
    if (target.closest('button:not(.wing), input, a, details, .interaction-rail')) return
    // Leave native seeking, volume and fullscreen controls to the browser.
    if (target.matches('video') && target.getBoundingClientRect().bottom - event.clientY < 65) return
    axis = undefined; started = performance.now()
    pointer = event.pointerId
    originX = event.clientX
    originY = event.clientY
    offset = 0
  }

  function finish(event: PointerEvent): void {
    if (pointer !== event.pointerId) return
    pointer = undefined
    dragging.value = false
    deck.value?.style.removeProperty('--drag')
    if (event.type === 'pointerup' && (Math.abs(offset) >= 58 || (Math.abs(offset) >= 30 && performance.now() - started < 170))) advance(offset < 0 ? 1 : -1)
  }

  function click(event: MouseEvent): void {
    if (!blockClick || event.detail === 0) return
    event.stopPropagation()
    event.preventDefault()
    blockClick = false
  }

  function wheel(event: WheelEvent): void {
    if (event.ctrlKey || (event.target as HTMLElement).closest('.video-info, .tools-menu')) return
    const delta = Math.abs(event.deltaX) > Math.abs(event.deltaY) ? event.deltaX : event.deltaY
    const step = wheelGesture.consume(delta * (event.deltaMode === 1 ? 18 : event.deltaMode === 2 ? 500 : 1), performance.now())
    event.preventDefault()
    if (step) advance(step)
  }
  return { dragging, start, move, finish, click, wheel }
}
