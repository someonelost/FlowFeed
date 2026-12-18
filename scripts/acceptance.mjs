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
    await replayEffects()
  } else if (process.env.STRATA_MIXED_SECONDS) await mixed(base, Number(process.env.STRATA_MIXED_SECONDS))
  if (minutes) await soak(base, minutes)
  if (process.env.STRATA_STEPS === '1') {
    growth(compose)
    const scratch = mkdtempSync(join(tmpdir(), 'strata-backup-check-'))
    try {
      const expected = sql(checksumSQL())
      const dir = await backup(compose, scratch)
      checkRestore(dir, expected)
      await verify(compose, await waitReady())
      console.log('PASS disposable backup, restore and restart')
    } finally { rmSync(scratch, { recursive: true, force: true }) }
  }
} finally {
  compose('down', '--volumes', '--timeout', '20')
  run('docker', ['image', 'rm', image])
}

function sql(query) {
  return compose('exec', '-T', 'mysql', 'sh', '-ec',
    'MYSQL_PWD="$MYSQL_PASSWORD" mysql -u"$MYSQL_USER" -NB "$MYSQL_DATABASE" -e "$1"', 'sh', query)
}

// Only the randomly named Compose project above is reachable here. Re-arm
// delivered effects without changing payloads, IDs or consumer receipts.
async function replayEffects() {
  const pending = `SELECT COUNT(*) FROM outbox o WHERE delivered_at IS NULL
    OR (event_type='reaction.changed' AND (SELECT COUNT(*) FROM consumer_inbox i
      WHERE i.event_id=o.id AND i.consumer IN ('counter','notification'))<>2)
    OR (event_type='behavior.recorded' AND NOT EXISTS
      (SELECT 1 FROM consumer_inbox i WHERE i.event_id=o.id AND i.consumer='behavior'))`
  for (let i = 0; sql(pending) !== '0'; i++) {
    if (i >= 30) throw Error('Outbox or consumer effects did not settle')
    await delay(500)
  }
  if (sql(`SELECT COUNT(*) FROM video_counts c WHERE c.likes<>(SELECT COUNT(*) FROM reactions r
    WHERE r.video_id=c.video_id AND r.kind='like' AND r.active)`) !== '0') throw Error('Like count mismatch')
  const effects = 'CHECKSUM TABLE reactions,video_counts,notifications,behavior_events,heat_buckets,heat_projection,consumer_inbox EXTENDED'
  const before = sql(effects)
  const processed = (service, port, metric) => {
    const metrics = compose('exec', '-T', service, 'wget', '-qO-', 'http://127.0.0.1:' + port + '/metrics')
    const value = name => Number(metrics.match(new RegExp('^strata_' + name + '_total ([0-9]+)$', 'm'))?.[1])
    if (value(metric + '_errors') !== 0) throw Error(service + ' reported handler errors')
    return value(metric + 's')
  }
  const tasks = () => processed('worker', 9091, 'task')
  const events = () => processed('consumer', 9094, 'event')
  const initialTasks = tasks(), initialEvents = events()
  const [rabbit, kafka] = sql(`SELECT SUM(target='rabbit'),SUM(target='kafka') FROM outbox
    WHERE event_type IN ('reaction.changed','behavior.recorded')`).split('\t').map(Number)
  if (!(rabbit > 0 && kafka > 0)) throw Error('Missing replay fixtures')
  sql("UPDATE outbox SET delivered_at=NULL WHERE event_type IN ('reaction.changed','behavior.recorded')")
  for (let i = 0; ; i++) {
    if (sql(pending) === '0' && tasks() >= initialTasks + rabbit && events() >= initialEvents + kafka) break
    if (i >= 40) throw Error('Replayed deliveries did not complete')
    await delay(500)
  }
  if (!before || before.includes('NULL') || sql(effects) !== before) throw Error('Duplicate delivery changed business state')
  console.log('PASS duplicate deliveries with stable SQL effects', { rabbit, kafka })
}

// These tables are stable after the synthetic workloads have settled. Exclude
// live leases and diagnostics which can change when the source restarts.
function checksumSQL() {
  return 'CHECKSUM TABLE schema_migrations,users,videos,video_counts,media_assets,publish_requests,follows,reactions,direct_messages,notifications EXTENDED'
}

// Import only this run's synthetic backup, into an empty, networkless MySQL
// container with anonymous data and media volumes. Never touch the source DB.
function checkRestore(dir, expected) {
  const capture = { encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }
  const id = run('docker', ['run', '-d', '--rm', '--pull', 'never', '--network', 'none',
    '-e', 'MYSQL_DATABASE=strata', '-e', 'MYSQL_ROOT_PASSWORD=' + randomBytes(16).toString('hex'),
    '--mount', 'type=bind,src=' + dir + ',dst=/backup,readonly', '-v', '/restore',
    model.services.mysql.image], capture).trim()
  try {
    const exec = (...args) => run('docker', ['exec', id, ...args], capture).trim()
    exec('sh', '-ec', `
      cd /backup
      sha256sum -c SHA256SUMS
      tar -xf media.tar -C /restore
      export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"
      for i in $(seq 1 90); do
        if mysql -h127.0.0.1 -uroot strata -e "SELECT 1" >/dev/null 2>&1; then
          exec mysql -uroot strata < strata.sql
        fi
        sleep 1
      done
      exit 1`)
    const query = sql => exec('sh', '-ec', 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot -NB strata -e "$1"', 'sh', sql)
    if (!expected || expected.includes('NULL') || query(checksumSQL()) !== expected) throw Error('Restored table checksum mismatch')
    const paths = query("SELECT media_path FROM videos WHERE status='published' UNION SELECT cover_path FROM videos WHERE status='published' AND cover_path<>''").split(/\r?\n/)
    if (!paths.every(p => /^\/media\/\d+\/[a-zA-Z0-9_-]+\.[a-zA-Z0-9]+$/.test(p))) throw Error('Missing or invalid restored media references')
    const hashes = output => output.split(/\r?\n/).map(line => line.split(' ')[0]).join(',')
    const original = compose('exec', '-T', 'api', 'sha256sum', ...paths.map(p => '/data' + p))
    const restored = exec('sha256sum', ...paths.map(p => '/restore' + p.slice('/media'.length)))
    if (hashes(original) !== hashes(restored)) throw Error('Restored media hash mismatch')
    console.log('PASS restored SQL checksums and', paths.length, 'published media hashes')
  } finally {
    run('docker', ['rm', '-f', '-v', id])
  }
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
