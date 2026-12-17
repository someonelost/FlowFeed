import { sha256 } from '@noble/hashes/sha2.js'
import { bytesToHex } from '@noble/hashes/utils.js'

function openReader(stream: ReadableStream<Uint8Array>) {
  try { return stream.getReader({ mode: 'byob' }) }
  catch (error) {
    // Some browsers expose Blob streams without support for caller-owned buffers.
    if (!(error instanceof TypeError)) throw error
    return stream.getReader()
  }
}

// Hash bytes in order. Neither stream boundaries nor upload parts affect the digest.
export async function hashStream(stream: ReadableStream<Uint8Array>): Promise<string> {
  const reader = openReader(stream)
  const hash = sha256.create()
  let buffer = new ArrayBuffer(512 * 1024)
  try {
    for (;;) {
      if (reader instanceof ReadableStreamDefaultReader) {
        const { done, value } = await reader.read()
        if (done) break
        hash.update(value)
      } else {
        // BYOB transfers ownership. Reuse the returned buffer, never the detached one.
        const { done, value } = await reader.read(new Uint8Array(buffer))
        if (done) break
        hash.update(value)
        buffer = value.buffer
      }
    }
    return bytesToHex(hash.digest())
  } finally {
    reader.releaseLock()
    hash.destroy()
  }
}
