import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { closeSync, createReadStream, mkdirSync, mkdtempSync, openSync, statSync, writeFileSync } from 'node:fs'
import { homedir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { verifyRuntime } from './build.mjs'

const root = fileURLToPath(new URL('../', import.meta.url))
const apps = ['api', 'dispatcher', 'worker', 'consumer']
const docker = (...args) => execFileSync('docker', args, { encoding: 'utf8', timeout: 120000 }).trim()
const compose = (...args) => docker('compose', '--profile', 'app', '--profile', 'observability', ...args)
const sha = data => createHash('sha256').update(data).digest('hex')

export async function verify(compose, base) {
  const { web, binaries, manifestHash } = verifyRuntime(root)
  for (const name of apps) {
    const commands = name === 'api' ? [name, 'migrate', 'maintenance', 'replay'] : [name]
    const sums = compose('exec', '-T', name, 'sha256sum', ...commands.map(cmd => '/usr/local/bin/' + cmd), '/usr/local/share/strata/build-manifest.json')
      .split(/\r?\n/).map(line => line.split(' ')[0])
    if (sums.at(-1) !== manifestHash || commands.some((cmd, i) => sums[i] !== binaries.find(b => b.path === cmd).sha256)) {
      throw Error(name + ' 进程所在镜像与本地运行包不一致')
    }
  }
  for (const file of web.artifacts) {
    const res = await fetch(base + '/' + (file.path === 'index.html' ? '' : file.path), { redirect: 'error', signal: AbortSignal.timeout(5000) })
    if (!res.ok || sha(Buffer.from(await res.arrayBuffer())) !== file.sha256) throw Error('静态资源不一致 ' + file.path)
  }
  console.log('PASS 源码、运行包、4 个容器和 ' + web.artifacts.length + ' 个在线资源一致')
}

// Stream to files, never buffer an entire media volume or SQL dump in Node.
function save(file, args) {
  const fd = openSync(file, 'wx', 0o600)
  try { execFileSync('docker', args, { stdio: ['ignore', fd, 'inherit'], timeout: 600000 }) }
  finally { closeSync(fd) }
  if (!statSync(file).size) throw Error('备份为空 ' + file)
}

export async function backup(compose, parent) {
  const ids = [...apps, 'mysql'].map(service => compose('ps', '-q', service))
  if (!ids.every(id => /^[a-f0-9]{12,64}$/.test(id))) throw Error('请先启动所有应用与 MySQL')
  const mysql = ids.pop()
  mkdirSync(parent, { recursive: true, mode: 0o700 })
  const dir = mkdtempSync(path.join(parent, new Date().toISOString().replaceAll(':', '-') + '-'))
  console.log('备份目录', dir)
  try {
    docker('stop', '-t', '30', ...ids)
    save(path.join(dir, 'strata.sql'), ['exec', mysql, 'sh', '-ec',
      'export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"; exec mysqldump -uroot --single-transaction --quick --hex-blob --no-tablespaces --set-gtid-purged=OFF --routines --events --triggers "$MYSQL_DATABASE"'])
    // Stream the stopped container's volume even if a rebuild replaced its image tag.
    save(path.join(dir, 'media.tar'), ['cp', ids[0] + ':/data/media/.', '-'])
  } finally { docker('start', ...ids) }
  const lines = []
  for (const name of ['strata.sql', 'media.tar']) {
    const hash = createHash('sha256')
    for await (const chunk of createReadStream(path.join(dir, name))) hash.update(chunk)
    lines.push(hash.digest('hex') + '  ' + name)
  }
  writeFileSync(path.join(dir, 'SHA256SUMS'), lines.join('\n') + '\n', { flag: 'wx', mode: 0o600 })
  return dir
}

export function growth(compose) {
  // InnoDB statistics are estimates. Avoid a COUNT(*) scan on busy tables.
  console.log(compose('exec', '-T', 'mysql', 'sh', '-ec',
    'export MYSQL_PWD="$MYSQL_PASSWORD"; exec mysql -u"$MYSQL_USER" -B "$MYSQL_DATABASE" -e "$1"', 'sh',
    'SELECT table_name, table_rows AS estimated_rows, ROUND((data_length+index_length)/1048576,2) AS MiB FROM information_schema.tables WHERE table_schema=DATABASE() ORDER BY data_length+index_length DESC, table_name'))
}

async function main(action) {
  process.chdir(root)
  const base = 'http://127.0.0.1:8080'
  switch (action) {
    case 'start': return console.log(compose('start'))
    case 'stop': return console.log(compose('stop', '-t', '30'))
    case 'build': return execFileSync(process.execPath, ['scripts/build.mjs', '--goos', 'linux', '--goarch', 'amd64', '--output-dir', 'bin/runtime-v2'], { stdio: 'inherit' })
    case 'test': return execFileSync(process.execPath, ['scripts/acceptance.mjs'], { stdio: 'inherit' })
    case 'status':
      console.log(compose('ps'))
      return console.log(await (await fetch(base + '/statusz', { signal: AbortSignal.timeout(4000) })).json())
    case 'growth': return growth(compose)
    case 'backup': return backup(compose, path.join(homedir(), '.strata-backups'))
    case 'verify': return verify(compose, base)
    case 'verify-local': return console.log('PASS 本地运行包校验通过，命令数', verifyRuntime(root).binaries.length)
    default: throw Error('node scripts/strata.mjs start|stop|build|test|status|growth|backup|verify|verify-local')
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv[2]).catch(err => { console.error(err.message); process.exitCode = 1 })
}
