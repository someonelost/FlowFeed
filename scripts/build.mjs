import { createHash } from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const projectRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const webManifestName = 'build-manifest.json'
const excludedSourceDirectories = new Set(['node_modules', '.pnpm-store', 'coverage', 'dist', '.git'])
const textExtensions = new Set(['.vue', '.ts', '.tsx', '.js', '.jsx', '.mjs', '.cjs', '.css', '.scss', '.sass', '.less', '.json', '.yaml', '.yml', '.html', '.svg', '.md', '.txt', '.go', '.sql', '.mod', '.sum'])

function sha256(bytes) { return createHash('sha256').update(bytes).digest('hex') }
function portable(relative) { return relative.split(path.sep).join('/') }
function fail(message) { throw new Error(message) }

function sourceDigest(filename) {
  const bytes = fs.readFileSync(filename), name = path.basename(filename)
  if (textExtensions.has(path.extname(filename)) || ['.gitignore', '.npmrc'].includes(name) || name.startsWith('.env')) {
    const text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes)
    return sha256(text.replace(/\r\n/g, '\n'))
  }
  return sha256(bytes)
}

function filesUnder(directory, skip = () => false) {
  if (!fs.existsSync(directory)) return []
  return fs.readdirSync(directory, { withFileTypes: true }).flatMap(entry => {
    const filename = path.join(directory, entry.name)
    if (skip(entry.name, entry)) return []
    if (entry.isSymbolicLink()) fail(`Build inputs/artifacts must not be symlinks: ${filename}`)
    if (entry.isDirectory()) return filesUnder(filename, skip)
    return entry.isFile() ? [filename] : []
  })
}

function snapshot(root, filenames) {
  const inputs = filenames.map(filename => ({ path: portable(path.relative(root, filename)), sha256: sourceDigest(filename) }))
    .sort((left, right) => left.path < right.path ? -1 : left.path > right.path ? 1 : 0)
  return { sha256: sha256(JSON.stringify(inputs)), inputs }
}

export function frontendSnapshot(root) {
  const inputs = filesUnder(path.join(root, 'frontend'), (name, entry) => entry.isDirectory()
    ? excludedSourceDirectories.has(name)
    : name.endsWith('.tsbuildinfo') || name.endsWith('.log'))
  inputs.push(path.join(root, 'scripts', 'build.mjs'), path.join(root, 'scripts', 'build.test.mjs'))
  return snapshot(root, inputs)
}

export function goSnapshot(root) {
  const inputs = ['go.mod', 'go.sum'].map(name => path.join(root, name))
  for (const directory of ['cmd', 'internal', 'migrations', 'web']) {
    inputs.push(...filesUnder(path.join(root, directory), (name, entry) => entry.isDirectory() && name === 'dist')
      .filter(filename => /\.(go|sql|mp4|webm)$/.test(filename)))
  }
  return snapshot(root, inputs)
}

function artifactSnapshot(directory) {
  return filesUnder(directory).filter(filename => portable(path.relative(directory, filename)) !== webManifestName)
    .map(filename => ({ path: portable(path.relative(directory, filename)), size: fs.statSync(filename).size, sha256: sha256(fs.readFileSync(filename)) }))
    .sort((left, right) => left.path < right.path ? -1 : left.path > right.path ? 1 : 0)
}

export function writeWebManifest(root, directory, expectedSource = frontendSnapshot(root)) {
  const current = frontendSnapshot(root)
  if (current.sha256 !== expectedSource.sha256) fail('Frontend sources changed during the build. Freeze edits and build again; no Go binary was produced.')
  const artifacts = artifactSnapshot(directory)
  if (!artifacts.some(file => file.path === 'index.html') || !artifacts.some(file => file.path.endsWith('.js'))) fail('Frontend output is incomplete: expected index.html and JavaScript assets.')
  const pkg = JSON.parse(fs.readFileSync(path.join(root, 'frontend', 'package.json'), 'utf8'))
  const manifest = { schemaVersion: 1, version: pkg.version, source: current, artifacts }
  fs.writeFileSync(path.join(directory, webManifestName), JSON.stringify(manifest, null, 2) + '\n')
  return manifest
}

export function verifyWeb(root, directory = path.join(root, 'web', 'dist')) {
  const manifestPath = path.join(directory, webManifestName)
  if (!fs.existsSync(manifestPath)) fail('Missing frontend build manifest. Run node scripts/build.mjs or --frontend-only before compiling Go.')
  const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'))
  if (manifest.schemaVersion !== 1 || !Array.isArray(manifest.artifacts)) fail('Unsupported or malformed frontend build manifest.')
  if (manifest.source?.sha256 !== frontendSnapshot(root).sha256) fail('Frontend bundle is stale: source/config/lockfile changed. Rebuild before compiling Go.')
  if (JSON.stringify(manifest.artifacts) !== JSON.stringify(artifactSnapshot(directory))) fail('Frontend artifact set/hash mismatch: a file was changed, added or removed. Rebuild before compiling Go.')
  return manifest
}

export function verifyRuntime(root) {
  const web = verifyWeb(root)
  const directory = path.join(root, 'bin/runtime-v2')
  const raw = fs.readFileSync(path.join(directory, webManifestName))
  const build = JSON.parse(raw)
  if (build.schemaVersion !== 1 || build.target?.goos !== 'linux' ||
      build.goSource?.sha256 !== goSnapshot(root).sha256 || build.frontendSourceSha256 !== web.source.sha256 ||
      build.frontendManifestSha256 !== sha256(fs.readFileSync(path.join(root, 'web/dist', webManifestName)))) {
    fail('源码与 Linux 运行包不一致，请先 build')
  }
  const binaries = artifactSnapshot(directory)
  if (JSON.stringify(binaries) !== JSON.stringify(build.binaries) ||
      binaries.some(file => !file.size || !/^[a-zA-Z0-9_-]+$/.test(file.path)) ||
      !['api', 'worker', 'dispatcher', 'consumer', 'migrate', 'replay', 'maintenance'].every(name => binaries.some(file => file.path === name))) {
    fail('运行包命令缺失或二进制校验失败，请重新构建')
  }
  return { web, binaries, manifestHash: sha256(raw) }
}

function assertInside(base, filename) {
  const relative = path.relative(path.resolve(base), path.resolve(filename))
  if (!relative || relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) fail(`Refusing build path outside its intended directory: ${filename}`)
}

function guardDirectory(base, filename) {
  assertInside(base, filename)
  const resolved = path.join(fs.realpathSync(path.dirname(filename)), path.basename(filename))
  assertInside(fs.realpathSync(base), resolved)
  if (fs.existsSync(filename) && fs.lstatSync(filename).isSymbolicLink()) fail(`Refusing to replace a linked build directory: ${filename}`)
}

function replaceDirectory(staged, target, backup) {
  if (fs.existsSync(backup)) fail(`Build backup already exists; inspect it before retrying: ${backup}`)
  const hadPrevious = fs.existsSync(target)
  if (hadPrevious) fs.renameSync(target, backup)
  try { fs.renameSync(staged, target) }
  catch (error) {
    if (hadPrevious) fs.renameSync(backup, target)
    throw error
  }
  return {
    commit() {
      if (hadPrevious) {
        try { fs.rmSync(backup, { recursive: true }) }
        catch (error) { console.warn(`Build succeeded; previous artifact backup retained at ${backup}: ${error.message}`) }
      }
    },
    rollback() {
      fs.renameSync(target, staged)
      if (hadPrevious) fs.renameSync(backup, target)
    }
  }
}

export function publishWeb(root, staged, deferCommit = false) {
  const bin = path.join(root, 'bin'), target = path.join(root, 'web', 'dist')
  guardDirectory(bin, staged)
  guardDirectory(root, target)
  const backup = path.join(bin, `.strata-web-backup-${process.pid}`)
  guardDirectory(bin, backup)
  const publication = replaceDirectory(staged, target, backup)
  if (!deferCommit) publication.commit()
  return publication
}

export function publishBinaries(root, staged, target, names) {
  const bin = path.join(root, 'bin')
  guardDirectory(bin, staged)
  guardDirectory(bin, target)
  if (path.dirname(target) !== bin || path.basename(target).startsWith('.')) fail('Binary output must be a named direct child of bin/.')
  const allowed = new Set([...names, webManifestName])
  const previousManifest = path.join(target, webManifestName)
  if (fs.existsSync(previousManifest)) {
    const previous = JSON.parse(fs.readFileSync(previousManifest, 'utf8'))
    for (const binary of previous.binaries || []) {
      if (!/^[a-zA-Z0-9_-]+(?:\.exe)?$/.test(binary.path)) fail('Previous binary manifest contains an unsafe filename.')
      allowed.add(binary.path)
    }
  }
  if (fs.existsSync(target)) {
    assertInside(fs.realpathSync(bin), fs.realpathSync(target))
    for (const entry of fs.readdirSync(target, { withFileTypes: true })) {
      if (!entry.isFile() || !allowed.has(entry.name)) fail(`Refusing to replace a directory containing unrelated files: ${path.join(target, entry.name)}`)
    }
  }
  const backup = path.join(bin, `.strata-binaries-backup-${process.pid}`)
  guardDirectory(bin, backup)
  replaceDirectory(staged, target, backup).commit()
}

export function runCommand(command, args, options = {}) {
  const result = spawnSync(command, args, { stdio: options.capture ? 'pipe' : 'inherit', encoding: 'utf8', windowsHide: true, ...options, shell: false })
  if (result.error) fail(`Cannot run ${command}: ${result.error.message}`)
  if (result.signal) fail(`${command} terminated by ${result.signal}`)
  if (result.status !== 0) {
    const error = new Error(`${command} failed (exit ${result.status}).${options.capture && result.stderr ? '\n' + result.stderr.trim() : ''}`)
    error.exitCode = Number.isInteger(result.status) && result.status > 0 ? result.status : 1
    throw error
  }
  return options.capture ? result.stdout.trim() : undefined
}

export function parseArguments(args) {
  const options = { frontendOnly: false, verifyWebOnly: false, race: false }
  const names = { '--goos': 'goos', '--goarch': 'goarch', '--output-dir': 'outputDir' }
  for (let index = 0; index < args.length; index++) {
    const flag = args[index]
    if (flag === '--help') options.help = true
    else if (flag === '--frontend-only') options.frontendOnly = true
    else if (flag === '--verify-web') options.verifyWebOnly = true
    else if (flag === '--race') options.race = true
    else if (Object.hasOwn(names, flag)) {
      const value = args[++index]
      if (!value || value.startsWith('--')) fail(`Missing value for ${flag}`)
      options[names[flag]] = value
    } else fail(`Unknown build argument: ${flag}`)
  }
  if (options.frontendOnly && options.verifyWebOnly) fail('Choose either --frontend-only or --verify-web.')
  if ((options.frontendOnly || options.verifyWebOnly) && (options.race || options.goos || options.goarch || options.outputDir)) fail('Go build options cannot be combined with frontend-only verification/build.')
  return options
}

function help() {
  console.log(`STRATA verified build (does not install or download dependencies)

  node scripts/build.mjs
  node scripts/build.mjs --goos linux --goarch amd64 --output-dir bin/runtime-v2
  node scripts/build.mjs --race
  node scripts/build.mjs --frontend-only
  node scripts/build.mjs --verify-web

Default: frontend typecheck/test/build, Go tests/vet/module verification and all cmd binaries.
Output: bin/<goos>-<goarch>/ unless --output-dir names a direct child of bin/.
--race tests on the host; cross-compilation applies only to the final binaries.
--frontend-only still runs frontend typecheck and behavior tests.
--verify-web checks source/config/lockfile fingerprints and every emitted file.`)
}

export function buildProject(root, options) {
  const [nodeMajor, nodeMinor] = process.versions.node.split('.').map(Number)
  if (nodeMajor < 24 || nodeMajor === 24 && nodeMinor < 15) fail('Node.js >=24.15.0 is required. No tool is installed automatically.')
  if (options.verifyWebOnly) {
    const manifest = verifyWeb(root)
    console.log(`PASS frontend source ${manifest.source.sha256}, ${manifest.artifacts.length} artifact hashes`)
    return
  }
  runCommand(process.execPath, ['--test', path.join(root, 'scripts', 'build.test.mjs')], { cwd: root })

  const frontend = path.join(root, 'frontend')
  const tools = ['vue-tsc/bin/vue-tsc.js', 'vitest/vitest.mjs', 'vite/bin/vite.js'].map(name => path.join(frontend, 'node_modules', ...name.split('/')))
  for (const tool of tools) if (!fs.existsSync(tool)) fail(`Missing cached frontend dependency: ${tool}. Install the approved locked dependencies explicitly; this build never downloads them.`)
  const bin = path.join(root, 'bin')
  fs.mkdirSync(bin, { recursive: true })
  assertInside(fs.realpathSync(root), fs.realpathSync(bin))
  const temporary = fs.mkdtempSync(path.join(bin, '.strata-build-'))
  assertInside(bin, temporary)
  let webPublication
  let preserveTemporary = false
  try {
    const expectedFrontend = frontendSnapshot(root)
    runCommand(process.execPath, [tools[0], '--noEmit'], { cwd: frontend })
    runCommand(process.execPath, [tools[1], 'run'], { cwd: frontend })
    const stagedWeb = path.join(temporary, 'web')
    runCommand(process.execPath, [tools[2], 'build', '--outDir', stagedWeb], { cwd: frontend })
    writeWebManifest(root, stagedWeb, expectedFrontend)
    webPublication = publishWeb(root, stagedWeb, true)
    const web = verifyWeb(root)
    if (options.frontendOnly) {
      webPublication.commit(); webPublication = undefined
      console.log(`PASS frontend build: source ${web.source.sha256}, ${web.artifacts.length} artifacts`)
      return
    }

    const offline = { ...process.env, GOPROXY: 'off', GOSUMDB: 'off', GOTOOLCHAIN: 'local', GOFLAGS: `${process.env.GOFLAGS || ''} -mod=readonly`.trim() }
    const host = runCommand('go', ['env', 'GOHOSTOS', 'GOHOSTARCH'], { cwd: root, env: offline, capture: true }).split(/\r?\n/)
    const goos = options.goos || host[0], goarch = options.goarch || host[1]
    if (!/^[a-z0-9]+$/.test(goos) || !/^[a-z0-9]+$/.test(goarch)) fail('Invalid Go target platform.')
    const output = path.resolve(root, options.outputDir || path.join('bin', `${goos}-${goarch}`))
    assertInside(bin, output)
    const checkedSource = goSnapshot(root)
    const checkEnvironment = { ...offline, GOOS: host[0], GOARCH: host[1] }
    const tests = ['test', ...(options.race ? ['-race'] : []), '-p=2', './...', '-count=1', '-v']
    runCommand('go', tests, { cwd: root, env: checkEnvironment })
    runCommand('go', ['vet', './...'], { cwd: root, env: checkEnvironment })
    runCommand('go', ['mod', 'verify'], { cwd: root, env: offline })
    verifyWeb(root)
    const stagedBinaries = path.join(temporary, 'binaries')
    fs.mkdirSync(stagedBinaries)
    runCommand('go', ['build', '-p=4', '-trimpath', '-buildvcs=false', '-o', stagedBinaries + path.sep, './cmd/...'], {
      cwd: root, env: { ...offline, GOOS: goos, GOARCH: goarch, CGO_ENABLED: '0' }
    })
    if (goSnapshot(root).sha256 !== checkedSource.sha256) fail('Go or migration sources changed during checks/build. Freeze edits and build again.')
    verifyWeb(root)
    const binaries = filesUnder(stagedBinaries).map(filename => ({ path: path.basename(filename), size: fs.statSync(filename).size, sha256: sha256(fs.readFileSync(filename)) }))
      .sort((left, right) => left.path.localeCompare(right.path, 'en'))
    if (!binaries.length || binaries.some(file => file.size === 0)) fail('Go build produced no complete command binaries.')
    const manifest = {
      schemaVersion: 1, target: { goos, goarch },
      tools: { node: process.version, go: runCommand('go', ['version'], { cwd: root, env: offline, capture: true }) },
      frontendSourceSha256: web.source.sha256, frontendManifestSha256: sha256(fs.readFileSync(path.join(root, 'web', 'dist', webManifestName))),
      goSource: checkedSource,
      checks: {
        buildEntryTests: true, frontend: true, goTest: true, goRace: options.race, goVet: true, goModules: true,
        integrationServicesConfigured: Object.fromEntries(['DSN', 'REDIS', 'RABBIT', 'KAFKA'].map(service => [service.toLowerCase(), Boolean(process.env[`STRATA_TEST_${service}`])]))
      }, binaries
    }
    fs.writeFileSync(path.join(stagedBinaries, webManifestName), JSON.stringify(manifest, null, 2) + '\n')
    publishBinaries(root, stagedBinaries, output, binaries.map(binary => binary.path))
    webPublication.commit(); webPublication = undefined
    console.log(`PASS verified ${goos}/${goarch} build: ${binaries.length} commands in ${portable(path.relative(root, output))}`)
  } catch (error) {
    if (webPublication) {
      try { webPublication.rollback() }
      catch (rollbackError) {
        preserveTemporary = true
        throw new Error(`${error.message}\nCould not restore the previous web bundle: ${rollbackError.message}. Preserve and inspect ${temporary} and bin/.strata-web-backup-${process.pid}.`)
      }
    }
    throw error
  } finally {
    assertInside(bin, temporary)
    if (!preserveTemporary) fs.rmSync(temporary, { recursive: true, force: true })
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    const options = parseArguments(process.argv.slice(2))
    if (options.help) help()
    else buildProject(projectRoot, options)
  } catch (error) {
    console.error(`Build failed: ${error.message}`)
    process.exitCode = error.exitCode || 1
  }
}
