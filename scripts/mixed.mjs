// Invoked by acceptance.mjs against a fresh loopback instance with synthetic data.
import { randomBytes, randomUUID } from 'node:crypto'
import { setTimeout as delay } from 'node:timers/promises'

export async function mixed(base, seconds, pauseWorker) {
  if (!/^http:\/\/127\.0\.0\.1:[1-9]\d{3,4}$/.test(base) || new URL(base).port === '8080' ||
      !Number.isInteger(seconds) || seconds < 1 || seconds > 180) throw Error('Invalid disposable mixed test settings')
  async function request(token, path, body, method = body ? 'POST' : 'GET') {
    const res = await fetch(base + '/api/v1' + path, {
      method, redirect: 'error', signal: AbortSignal.timeout(8000),
      headers: { 'Content-Type': 'application/json', ...(token && { Authorization: 'Bearer ' + token }) },
      body: body && JSON.stringify(body),
    })
    if (!res.ok) throw Error(method + ' ' + path + ' status ' + res.status)
    return res.json()
  }
  const clients = []
  for (let i = 0; i < 2; i++) {
    const credentials = { username: 'mix_' + randomBytes(6).toString('hex'), password: randomBytes(20).toString('hex') }
    await request(null, '/auth/register', credentials)
    const { token } = await request(null, '/auth/login', credentials)
    if (!token) throw Error('Missing mixed test session')
    clients.push(request.bind(null, token))
  }
  const [call] = clients
  const videos = (await call('/feed?mode=discover&limit=2')).items
  if (new Set(videos.map(item => item.video.id)).size !== 2) throw Error('Expected two distinct published fixtures')
  const id = videos[0].video.id
  if (pauseWorker) {
    let command
    await pauseWorker(async () => {
      command = (await call('/videos/' + id + '/reactions/favorite', { active: true, request_id: randomUUID() }, 'PUT')).command.id
      await delay(1500)
      if ((await call('/reaction-commands/' + command)).status !== 'pending') throw Error('Expected pending command')
    })
    await waitApplied(call, command)
  }
  async function waitApplied(call, command) {
    for (let i = 0; i < 40; i++) {
      if ((await call('/reaction-commands/' + command)).status === 'applied') return
      await delay(500)
    }
    throw Error('Reaction did not converge')
  }
  const times = [], started = performance.now()
  const intents = new Map()
  let windowStart = 0
  const quantile = (sorted, p) => Number(sorted[Math.ceil(p * sorted.length) - 1].toFixed(2))
  for (let i = 0; i < seconds; i++) {
    await delay(Math.max(0, started + i * 1000 - performance.now()))
    const [recommendations] = await Promise.all(clients.flatMap((call, user) => {
      const id = videos[(i + user) % videos.length].video.id
      const active = Math.floor(i / videos.length) % 2 === 0
      return [
        () => call('/recommendations?limit=12'), () => call('/hot?limit=12'),
        () => call('/feed?mode=discover&limit=12'), () => call('/me/favorites?limit=12'),
        () => call('/behaviors', { id: randomUUID(), video_id: id, kind: 'view', occurred_at: Date.now() }),
        async () => {
          const { command } = await call('/videos/' + id + '/reactions/like', { active, request_id: randomUUID() }, 'PUT')
          intents.set(user + ':' + id, { call, id, active, command: command.id })
        },
      ]
    }).map(async run => {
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
  // Earlier commands may legitimately be superseded. Fence each user/video pair
  // on its last command, then wait for the independent count projection.
  const final = [...intents.values()]
  await Promise.all(final.map(({ call, command }) => waitApplied(call, command)))
  const expected = new Map(videos.map(item => [item.video.id, item.counts.likes]))
  for (const { id, active } of final) if (active) expected.set(id, expected.get(id) + 1)
  for (let i = 0; ; i++) {
    const results = await Promise.all(final.map(async ({ call, id, active }) => {
      const card = await call('/videos/' + id + '/card')
      return card.reaction.liked === active && card.counts.likes === expected.get(id)
    }))
    if (results.every(Boolean)) break
    if (i >= 39) throw Error('Like states or projected counts did not converge')
    await delay(500)
  }
  times.sort((a, b) => a - b)
  console.log(JSON.stringify({ users: clients.length, videos: videos.length, verified_pairs: final.length, requests: times.length, elapsed_ms: Math.round(elapsed), p50_ms: quantile(times, .5), p95_ms: quantile(times, .95), p99_ms: quantile(times, .99), last_command: 'applied' }))
}
