// Run from the repository root after building bin/runtime-v2 for Linux.
import { execFileSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { setTimeout as delay } from 'node:timers/promises'
import { existsSync, readFileSync } from 'node:fs'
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
  const address = compose('port', 'api', '8080')
  if (!/^127\.0\.0\.1:\d+$/.test(address) || address.endsWith(':8080')) throw Error('Unsafe API address')
  const base = 'http://' + address
  for (let i = 0; ; i++) {
    if (await fetch(base + '/readyz', { signal: AbortSignal.timeout(2500) }).then(r => r.ok, () => false)) break
    if (i >= 40) throw Error('API not ready')
    await delay(1000)
  }
  run('node', ['scripts/browser.test.mjs'], { env: { ...process.env, STRATA_TEST_PORT: new URL(base).port } })
  run('go', ['run', './cmd/smoke', '-base', base])
  if (process.env.STRATA_MIXED_SECONDS) await mixed(base, Number(process.env.STRATA_MIXED_SECONDS))
  if (minutes) await soak(base, minutes)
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
