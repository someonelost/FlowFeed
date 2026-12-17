// Invoked by acceptance.mjs against a fresh loopback instance with synthetic data.
import { randomBytes, randomUUID } from 'node:crypto'
import { setTimeout as delay } from 'node:timers/promises'

export async function mixed(base, seconds, pauseWorker) {
  if (!/^http:\/\/127\.0\.0\.1:[1-9]\d{3,4}$/.test(base) || new URL(base).port === '8080' ||
      !Number.isInteger(seconds) || seconds < 1 || seconds > 180) throw Error('Invalid disposable mixed test settings')
  let token
  async function call(path, body, method = body ? 'POST' : 'GET') {
    const res = await fetch(base + '/api/v1' + path, {
      method, redirect: 'error', signal: AbortSignal.timeout(8000),
      headers: { 'Content-Type': 'application/json', ...(token && { Authorization: 'Bearer ' + token }) },
      body: body && JSON.stringify(body),
    })
    if (!res.ok) throw Error(method + ' ' + path + ' status ' + res.status)
    return res.json()
  }
  const credentials = { username: 'mix_' + randomBytes(6).toString('hex'), password: randomBytes(20).toString('hex') }
  await call('/auth/register', credentials)
  token = (await call('/auth/login', credentials)).token
  const id = (await call('/feed?mode=discover&limit=1')).items[0]?.video.id
  if (!id) throw Error('Publish a test video first')
  if (pauseWorker) {
    let command
    await pauseWorker(async () => {
      command = (await call('/videos/' + id + '/reactions/favorite', { active: true, request_id: randomUUID() }, 'PUT')).command.id
      await delay(1500)
      if ((await call('/reaction-commands/' + command)).status !== 'pending') throw Error('Expected pending command')
    })
    await waitApplied(command)
  }
  async function waitApplied(command) {
    for (let i = 0; i < 40; i++) {
      if ((await call('/reaction-commands/' + command)).status === 'applied') return
      await delay(500)
    }
    throw Error('Reaction did not converge')
  }
  const times = [], started = performance.now()
  let last, windowStart = 0
  const quantile = (sorted, p) => Number(sorted[Math.ceil(p * sorted.length) - 1].toFixed(2))
  for (let i = 0; i < seconds; i++) {
    await delay(Math.max(0, started + i * 1000 - performance.now()))
    const [recommendations] = await Promise.all([
      () => call('/recommendations?limit=12'), () => call('/hot?limit=12'),
      () => call('/feed?mode=discover&limit=12'), () => call('/me/favorites?limit=12'),
      () => call('/behaviors', { id: randomUUID(), video_id: id, kind: 'view', occurred_at: Date.now() }),
      async () => { last = (await call('/videos/' + id + '/reactions/like', { active: i % 2 === 0, request_id: randomUUID() }, 'PUT')).command.id },
    ].map(async run => {
      const t = performance.now()
      const result = await run()
      times.push(performance.now() - t)
      return result
    }))
    if ((i + 1) % 10 === 0 || i + 1 === seconds) {
      const window = times.slice(windowStart).sort((a, b) => a - b)
      windowStart = times.length
      const authors = recommendations.items.map(card => card.video.author_id)
      const status = await fetch(base + '/statusz', { redirect: 'error', signal: AbortSignal.timeout(3000) })
      if (!status.ok) throw Error('Diagnostics unavailable')
      const { outbox, kafka } = (await status.json()).components
      console.log(JSON.stringify({
        round: i + 1, elapsed_ms: Math.round(performance.now() - started), requests: window.length,
        p95_ms: quantile(window, .95), outbox_pending: outbox.pending, kafka_lag: kafka.pending,
        oldest_command_s: outbox.oldest_command_seconds, recommended: authors.length, distinct_authors: new Set(authors).size,
      }))
    }
  }
  const elapsed = performance.now() - started
  await waitApplied(last)
  times.sort((a, b) => a - b)
  console.log(JSON.stringify({ requests: times.length, elapsed_ms: Math.round(elapsed), p50_ms: quantile(times, .5), p95_ms: quantile(times, .95), p99_ms: quantile(times, .99), last_command: 'applied' }))
}
