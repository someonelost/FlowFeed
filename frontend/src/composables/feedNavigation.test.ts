import { expect, it } from 'vitest'
import { FeedNavigation } from './feedNavigation'

it('a trackpad event burst moves only once and releases after the cooldown', () => {
  const nav = new FeedNavigation()
  expect(nav.consume(30, 1000)).toBe(0)
  expect(nav.consume(30, 1010)).toBe(0)
  expect(nav.consume(30, 1020)).toBe(1)
  expect(nav.consume(600, 1030)).toBe(0)
  expect(nav.consume(100, 1800)).toBe(1)
})
it('opposite or separated gestures cannot inherit a prior partial movement', () => {
  const nav = new FeedNavigation()
  expect(nav.consume(60, 1000)).toBe(0)
  expect(nav.consume(-60, 1010)).toBe(0)
  expect(nav.consume(-30, 1020)).toBe(-1)
  expect(nav.consume(60, 1800)).toBe(0)
  expect(nav.consume(30, 2100)).toBe(0)
  expect(nav.consume(Number.NaN, 2200)).toBe(0)
})
