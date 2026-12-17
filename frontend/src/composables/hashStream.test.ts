// @vitest-environment node
import { createHash } from 'node:crypto'
import { expect, it } from 'vitest'
import { hashStream } from './hashStream'

it.each([0, 512 * 1024, 8 * 1024 * 1024 + 37])('matches the existing file identity for %i bytes', async size => {
  const bytes = Uint8Array.from({ length: size }, (_, i) => (i * 31 + 1) % 251)
  const expected = createHash('sha256').update(bytes).digest('hex')
  const stream = new Blob([bytes]).stream()
  expect(await hashStream(stream)).toBe(expected)
  expect(stream.locked).toBe(false)
})

it('accepts a non-byte stream with uneven chunks when BYOB is unavailable', async () => {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(Uint8Array.of(97))
      controller.enqueue(Uint8Array.of(98, 99))
      controller.close()
    },
  })
  expect(await hashStream(stream)).toBe(createHash('sha256').update('abc').digest('hex'))
  expect(stream.locked).toBe(false)
})

it('releases a failed reader without returning a partial fingerprint', async () => {
  const stream = new ReadableStream<Uint8Array>({
    type: 'bytes', pull(controller) { controller.error(new Error('read failed')) },
  })
  await expect(hashStream(stream)).rejects.toThrow('read failed')
  expect(stream.locked).toBe(false)
})
