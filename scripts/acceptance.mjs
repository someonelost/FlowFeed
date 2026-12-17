// Run from the repository root after building bin/runtime-v2 for Linux.
import { execFileSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { setTimeout as delay } from 'node:timers/promises'
import { existsSync, readFileSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { backup, growth, verify } from './strata.mjs'
import { mixed } from './mixed.mjs'
import { verifyWeb } from './build.mjs'

if (!existsSync(process.env.STRATA_CHROMIUM || '')) throw Error('Set STRATA_CHROMIUM to a local Chromium executable')
const minutes = Number(process.env.STRATA_SOAK_MINUTES ?? 0)
if (!Number.isInteger(minutes) || minutes < 0 || minutes > 480) throw Error('STRATA_SOAK_MINUTES must be 0..480')
const project = 'strata-qa-' + randomBytes(6).toString('hex')
const image = project + ':local'
const run = (cmd, args, opts = {}) => execFileSync(cmd, args, { stdio: 'inherit', timeout: 240000, ...opts })
const composeArgs = ['compose', '--env-file', '.env.example', '-p', project, '--profile', 'app']
const model = JSON.parse(run('docker', [...composeArgs, '-f', 'compose.yaml', 'config', '--no-env-resolution', '--format', 'json'], { stdio: 'pipe' }))
for (const resource of [...Object.values(model.volumes), ...Object.values(model.networks)]) {
  if (resource.external || !resource.name.startsWith(project + '_')) throw Error('Shared resource refused')
}
for (const service of Object.values(model.services)) {
  if (service.container_name || service.network_mode || service.volumes?.some(v => v.type !== 'volume')) throw Error('Shared services or mounts refused')
  delete service.env_file
  delete service.restart
  delete service.ports
  if (service.build) {
    delete service.build
    service.image = image
    service.environment.KAFKA_TOPIC = 'strata.test.v1'
  }
}
model.services.api.ports = [{ target: 8080, host_ip: '127.0.0.1', protocol: 'tcp' }]
const compose = (...args) => run('docker', [...composeArgs, '-f', '-', ...args], {
  input: JSON.stringify(model), stdio: ['pipe', 'pipe', 'inherit'], encoding: 'utf8',
}).trim()

console.log('Disposable project', project)
const manifest = JSON.parse(readFileSync('bin/runtime-v2/build-manifest.json'))
if (manifest.target.goos !== 'linux' || manifest.frontendSourceSha256 !== verifyWeb(process.cwd()).source.sha256) {
  throw Error('Rebuild bin/runtime-v2 for Linux with the current frontend')
}
run('docker', ['build', '--pull=false', '-t', image, '-f', 'Dockerfile.runtime', 'bin/runtime-v2'])
try {
  compose('up', '-d', '--pull', 'never', '--wait', '--wait-timeout', '150', 'mysql', 'redis', 'rabbitmq', 'kafka')
  compose('run', '--rm', '--no-deps', 'api', 'migrate')
  compose('up', '-d', '--pull', 'never', '--no-deps', 'api', 'worker', 'consumer', 'dispatcher')
  async function waitReady() {
    // A stopped container can acquire a different ephemeral host port on restart.
    const address = compose('port', 'api', '8080')
    if (!/^127\.0\.0\.1:\d+$/.test(address) || address.endsWith(':8080')) throw Error('Unsafe API address')
    const base = 'http://' + address
    console.log('Checking isolated API', address)
    for (let i = 0; ; i++) {
      if (await fetch(base + '/readyz', { signal: AbortSignal.timeout(2500) }).then(r => r.ok, () => false)) return base
      if (i >= 40) throw Error('API not ready')
      await delay(1000)
    }
  }
  const base = await waitReady()
  await verify(compose, base)
  run('node', ['scripts/browser.test.mjs'], { env: { ...process.env, STRATA_TEST_PORT: new URL(base).port } })
  run('go', ['run', './cmd/smoke', '-base', base])
  if (process.env.STRATA_STEPS === '1') {
    const url = base + '/api/v1/feed?mode=discover&limit=12'
    const page = async () => {
      const response = await fetch(url, { redirect: 'error', signal: AbortSignal.timeout(5000) })
      if (!response.ok) throw Error('Latest page HTTP ' + response.status)
      const items = (await response.json()).items
      if (!items.length) throw Error('Expected published fixtures')
      return items.map(item => item.video.id)
    }
    // Allow the last smoke write to outlive the five-second head cache.
    await delay(6500)
    const expected = await page()
    const metrics = () => compose('exec', '-T', 'worker', 'wget', '-qO-', 'http://127.0.0.1:9091/metrics')
    if (!/strata_task_completion_age_seconds_count\{task="fanout_batch"\} [1-9]/.test(metrics())) throw Error('Missing publication sample')
    for (const workers of [10, 50, 100, 200]) {
      const result = JSON.parse(run('go', ['run', './cmd/load', '-url', url, '-n', '600', '-c', String(workers), '-warmup', '4'], {
        stdio: ['ignore', 'pipe', 'inherit'], env: { ...process.env, STRATA_LOAD_TOKEN: '' },
      }))
      console.log(JSON.stringify({ workers, requests: result.requests, failed: result.failed, p50: result.p50_ms, p95: result.p95_ms, p99: result.p99_ms }))
      if (result.failed) throw Error('Failed load step')
    }
    compose('pause', 'redis')
    try {
      if (String(await page()) !== String(expected)) throw Error('Redis fallback changed page')
    } finally { compose('unpause', 'redis') }
    if (String(await page()) !== String(expected)) throw Error('Redis recovery changed page')
    console.log('PASS Redis outage and recovery', expected.length, 'latest items')
    await mixed(base, Number(process.env.STRATA_MIXED_SECONDS || 2), async check => {
      compose('pause', 'worker')
      try { await check() } finally { compose('unpause', 'worker') }
    })
    if (!/strata_task_completion_age_seconds_count\{task="reaction"\} [1-9]/.test(metrics())) throw Error('Missing reaction sample')
    console.log('PASS pending command recovered after Worker pause')
  } else if (process.env.STRATA_MIXED_SECONDS) await mixed(base, Number(process.env.STRATA_MIXED_SECONDS))
  if (minutes) await soak(base, minutes)
  if (process.env.STRATA_STEPS === '1') {
    growth(compose)
    const scratch = mkdtempSync(join(tmpdir(), 'strata-backup-check-'))
    try {
      const dir = await backup(compose, scratch)
      run('docker', ['run', '--rm', '--pull', 'never', '--network', 'none', '--mount', 'type=bind,src=' + dir + ',dst=/backup,readonly',
        '-w', '/backup', image, 'sh', '-ec', 'sha256sum -c SHA256SUMS; grep -q "INSERT INTO .*videos" strata.sql; tar -tf media.tar | grep -q webm'])
      await verify(compose, await waitReady())
      console.log('PASS disposable backup and restart')
    } finally { rmSync(scratch, { recursive: true, force: true }) }
  }
} finally {
  compose('down', '--volumes', '--timeout', '20')
  run('docker', ['image', 'rm', image])
}

// A fresh account keeps this probe independent from user credentials and
// from the session revocations in smoke. Each segment has its own deadline.
async function soak(base, remaining) {
  const credentials = { username: 'soak_' + randomBytes(5).toString('hex'), password: randomBytes(20).toString('hex') }
  async function auth(action) {
    const response = await fetch(base + '/api/v1/auth/' + action, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, redirect: 'error',
      body: JSON.stringify(credentials), signal: AbortSignal.timeout(10000),
    })
    if (!response.ok) throw Error(action + ' returned ' + response.status)
    return response.json()
  }
  await auth('register')
  const { token } = await auth('login')
  if (!token) throw Error('No test session')
  const targets = ['feed?mode=discover&', 'feed?mode=following&', 'hot?', 'recommendations?']
    .flatMap(path => ['-url', base + '/api/v1/' + path + 'limit=12'])
  while (remaining > 0) {
    const segment = Math.min(3, remaining)
    const result = JSON.parse(run('go', ['run', './cmd/load', ...targets, '-duration', segment + 'm', '-rate', '6', '-c', '4', '-warmup', '4'], {
      stdio: ['ignore', 'pipe', 'inherit'], env: { ...process.env, STRATA_LOAD_TOKEN: token },
    }))
    console.log(JSON.stringify(result))
    if (result.failed || !result.duration_completed) throw Error('Incomplete soak segment')
    remaining -= segment
  }
}
