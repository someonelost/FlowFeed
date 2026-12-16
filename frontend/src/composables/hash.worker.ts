import { hashBlob } from './sha256'

self.onmessage = async ({ data }: MessageEvent<Blob>) => {
  try { self.postMessage(await hashBlob(data)) }
  catch { self.postMessage(null) }
}
