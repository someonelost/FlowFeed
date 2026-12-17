import { hashStream } from './hashStream'

self.onmessage = async ({ data }: MessageEvent<Blob>) => {
  try { self.postMessage(await hashStream(data.stream())) }
  catch { self.postMessage(null) }
}
