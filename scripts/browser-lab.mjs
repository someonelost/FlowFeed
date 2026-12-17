// Local browser acceptance fixture. It never runs inside the application.
// Control is file-based: there is no HTTP management endpoint or body/header log.
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

const target = Number(process.env.STRATA_TEST_PORT)
const port = Number(process.argv[2] || 18080)
if (!Number.isInteger(target) || target < 1024 || target > 65535 || target === port || target === 8080) {
  throw new Error('Set STRATA_TEST_PORT to an isolated API port, excluding 8080 and the proxy port')
}
if (!Number.isInteger(port) || port < 1024 || port > 65535 || port === 8080) throw new Error('Choose an unused local port from 1024..65535, excluding 8080')
const directory = path.resolve('bin/browser-lab')
fs.mkdirSync(directory, { recursive: true })
const control = path.join(directory, 'control.json')
const journal = path.join(directory, 'events.jsonl')
if (!fs.existsSync(control)) fs.writeFileSync(control, JSON.stringify({ revision: 'normal', latencyMs: 0, rules: [] }))
const used = new Map()
let sequence = 0
const record = value => fs.appendFileSync(journal, JSON.stringify({ at: new Date().toISOString(), ...value }) + '\n')

function plan(method, pathname) {
  const config = JSON.parse(fs.readFileSync(control, 'utf8'))
  const latency = config.latencyMs || 0
  if (!Number.isInteger(latency) || latency < 0 || latency > 5000 || !Array.isArray(config.rules) || config.rules.length > 20) throw new Error('Invalid local fixture configuration')
  for (const rule of config.rules) {
    if ((rule.method && rule.method !== method) || (rule.path && rule.path !== pathname) || (rule.prefix && !pathname.startsWith(rule.prefix)) || (rule.contains && !pathname.includes(rule.contains))) continue
    const key = `${config.revision}:${rule.id}`
    if ((used.get(key) || 0) >= (rule.times ?? 1)) continue
    if (!['drop_request', 'drop_response', 'not_found', 'disconnect_stream'].includes(rule.action)) throw new Error('Invalid fixture action')
    used.set(key, (used.get(key) || 0) + 1)
    return { action: rule.action, rule: rule.id, latency }
  }
  return { latency }
}

const server = http.createServer(async (req, res) => {
  const id = ++sequence, pathname = new URL(req.url, 'http://127.0.0.1').pathname
  let fault
  try { fault = plan(req.method, pathname) }
  catch { res.writeHead(503); res.end('Invalid local browser fixture configuration'); return }
  record({ id, phase: 'request', method: req.method, path: pathname, rule: fault.rule || null })
  if (pathname.startsWith('/api/') && fault.latency) await delay(fault.latency)
  if (req.destroyed || res.destroyed) return
  if (fault.action === 'drop_request') { record({ id, phase: 'dropped_before_upstream' }); req.socket.destroy(); return }
  if (fault.action === 'not_found') { record({ id, phase: 'resource_missing', status: 404 }); res.writeHead(404, { 'Content-Type': 'text/plain', 'Cache-Control': 'no-store' }); res.end('Missing asset in local release rehearsal'); return }

  // Keep Host and Origin together so the application's same-origin checks stay active.
  const upstream = http.request({ hostname: '127.0.0.1', port: target, path: req.url, method: req.method, headers: req.headers }, response => {
    const capture = req.method === 'POST' && pathname === '/api/v1/videos'
    let responseText = ''
    response.on('data', chunk => { if (capture && responseText.length < 32768) responseText += chunk.toString('utf8') })
    response.on('end', () => {
      let videoId
      if (capture) { try { videoId = JSON.parse(responseText).id } catch { /* Only optional test identity. */ } }
      record({ id, phase: 'upstream_complete', status: response.statusCode, videoId })
      if (fault.action === 'drop_response') { record({ id, phase: 'dropped_after_upstream' }); res.destroy() }
    })
    response.on('error', () => res.destroy())
    if (fault.action === 'drop_response') { response.resume(); return }
    res.writeHead(response.statusCode, response.headers)
    response.pipe(res)
    if (fault.action === 'disconnect_stream') {
      const timer = setTimeout(() => { record({ id, phase: 'stream_disconnected' }); response.destroy(); res.destroy() }, 1500)
      response.on('close', () => clearTimeout(timer))
    }
  })
  upstream.on('error', () => { if (!res.headersSent) res.writeHead(502); res.end('Local acceptance upstream unavailable') })
  res.on('close', () => { if (!res.writableEnded) upstream.destroy() })
  if (req.method === 'POST' && pathname === '/api/v1/videos') {
    let text = ''
    req.on('data', chunk => { if (text.length < 131072) text += chunk.toString('utf8') })
    req.on('end', () => { try { record({ id, phase: 'publication_identity', requestId: JSON.parse(text).request_id }) } catch { /* Not a publication JSON request. */ } })
  }
  req.pipe(upstream)
})

server.on('error', error => { console.error(error.message); process.exitCode = 1 })
server.listen(port, '127.0.0.1', () => console.log(`Browser fixture http://127.0.0.1:${port} -> http://127.0.0.1:${target}; control ${control}`))
for (const signal of ['SIGINT', 'SIGTERM']) process.on(signal, () => { server.closeAllConnections(); server.close(() => process.exit(0)) })
