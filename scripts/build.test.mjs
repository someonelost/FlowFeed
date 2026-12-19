import { afterEach, test } from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { createHash } from 'node:crypto'
import { frontendSnapshot, goSnapshot, parseArguments, publishBinaries, publishWeb, runCommand, verifyRuntime, verifyWeb, writeWebManifest } from './build.mjs'

const roots = []
afterEach(() => { for (const root of roots.splice(0)) fs.rmSync(root, { recursive: true, force: true }) })

function fixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'strata build test '))
  roots.push(root)
  for (const folder of ['frontend/src', 'scripts', 'bin/stage/assets', 'web']) fs.mkdirSync(path.join(root, folder), { recursive: true })
  fs.writeFileSync(path.join(root, 'frontend/package.json'), '{"version":"0.3.0"}\n')
  fs.writeFileSync(path.join(root, 'frontend/pnpm-lock.yaml'), 'lockfileVersion: 9\n')
  fs.writeFileSync(path.join(root, 'frontend/src/main.ts'), 'export const value = 1\n')
  fs.writeFileSync(path.join(root, 'scripts/build.mjs'), '// fixture build protocol\n')
  fs.writeFileSync(path.join(root, 'scripts/build.test.mjs'), '// fixture build checks\n')
  const stage = path.join(root, 'bin/stage')
  fs.writeFileSync(path.join(stage, 'index.html'), '<div id="app"></div>')
  fs.writeFileSync(path.join(stage, 'assets/_helper.js'), 'export const ready = true')
  return { root, stage }
}

test('runtime verification checks the actual binaries, mandatory migration tool and matching sources', () => {
  const { root, stage } = fixture()
  const sha = data => createHash('sha256').update(data).digest('hex')
  const dir = path.join(root, 'bin/runtime-v2')
  fs.mkdirSync(dir)
  for (const file of ['go.mod', 'go.sum']) fs.writeFileSync(path.join(root, file), '')
  const web = writeWebManifest(root, stage)
  publishWeb(root, stage)
  const binaries = ['api', 'consumer', 'dispatcher', 'maintenance', 'migrate', 'replay', 'worker'].map(name => {
    fs.writeFileSync(path.join(dir, name), name)
    return { path: name, size: name.length, sha256: sha(name) }
  })
  const manifest = { schemaVersion: 1, target: { goos: 'linux' }, goSource: goSnapshot(root), frontendSourceSha256: web.source.sha256,
    frontendManifestSha256: sha(fs.readFileSync(path.join(root, 'web/dist/build-manifest.json'))), binaries }
  const save = () => fs.writeFileSync(path.join(dir, 'build-manifest.json'), JSON.stringify(manifest))
  save()
  assert.equal(verifyRuntime(root).binaries.length, 7)
  fs.writeFileSync(path.join(root, 'go.mod'), 'changed')
  assert.throws(() => verifyRuntime(root), /源码/)
  fs.writeFileSync(path.join(root, 'go.mod'), '')
  fs.writeFileSync(path.join(dir, 'migrate'), 'damaged')
  assert.throws(() => verifyRuntime(root), /校验/)
  fs.unlinkSync(path.join(dir, 'migrate'))
  manifest.binaries = binaries.filter(file => file.path !== 'migrate')
  save()
  assert.throws(() => verifyRuntime(root), /缺失/)
})

test('fingerprint ignores installed dependencies but covers source, lockfile and build protocol', () => {
  const { root } = fixture()
  const original = frontendSnapshot(root)
  fs.mkdirSync(path.join(root, 'frontend/node_modules/nested'), { recursive: true })
  fs.writeFileSync(path.join(root, 'frontend/node_modules/nested/ignored.js'), 'random dependency cache')
  assert.deepEqual(frontendSnapshot(root), original)
  for (const filename of ['frontend/src/main.ts', 'frontend/pnpm-lock.yaml', 'scripts/build.mjs']) {
    const absolute = path.join(root, filename), prior = fs.readFileSync(absolute)
    fs.appendFileSync(absolute, '\nchanged')
    assert.notEqual(frontendSnapshot(root).sha256, original.sha256, filename)
    fs.writeFileSync(absolute, prior)
  }
})

test('source fingerprints normalize Git CRLF checkouts while binary resources retain their bytes', () => {
  const { root } = fixture()
  fs.writeFileSync(path.join(root, 'frontend/src/logo.svg'), '<svg/>\n')
  const original = frontendSnapshot(root)
  for (const name of ['main.ts', 'logo.svg']) {
    const source = path.join(root, 'frontend/src', name)
    fs.writeFileSync(source, fs.readFileSync(source, 'utf8').replace(/\n/g, '\r\n'))
  }
  assert.deepEqual(frontendSnapshot(root), original)
  const binary = path.join(root, 'frontend/src/image.bin')
  fs.writeFileSync(binary, Buffer.from([0, 10, 255]))
  const withBinary = frontendSnapshot(root)
  fs.writeFileSync(binary, Buffer.from([0, 13, 10, 255]))
  assert.notEqual(frontendSnapshot(root).sha256, withBinary.sha256)
})

test('manifest verifies underscore chunks and fails on source or artifact drift', () => {
  const { root, stage } = fixture()
  const manifest = writeWebManifest(root, stage)
  assert.equal(manifest.artifacts.length, 2)
  assert.ok(manifest.artifacts.some(file => file.path === 'assets/_helper.js'))
  assert.equal(verifyWeb(root, stage).source.sha256, manifest.source.sha256)
  const source = path.join(root, 'frontend/src/main.ts'), originalSource = fs.readFileSync(source)
  fs.appendFileSync(source, '\nchanged')
  assert.throws(() => verifyWeb(root, stage), /bundle is stale/)
  fs.writeFileSync(source, originalSource)
  const artifact = path.join(stage, 'assets/_helper.js'), originalArtifact = fs.readFileSync(artifact)
  fs.appendFileSync(artifact, '\ncorrupted')
  assert.throws(() => verifyWeb(root, stage), /artifact set\/hash mismatch/)
  fs.writeFileSync(artifact, originalArtifact)
  fs.writeFileSync(path.join(stage, 'assets/unexpected.js'), 'unexpected')
  assert.throws(() => verifyWeb(root, stage), /artifact set\/hash mismatch/)
  fs.unlinkSync(path.join(stage, 'assets/unexpected.js'))
  fs.unlinkSync(artifact)
  assert.throws(() => verifyWeb(root, stage), /artifact set\/hash mismatch/)
})

test('manifest refuses incomplete output and sources edited during compilation', () => {
  const { root, stage } = fixture(), before = frontendSnapshot(root)
  fs.appendFileSync(path.join(root, 'frontend/src/main.ts'), '\nchanged during compilation')
  assert.throws(() => writeWebManifest(root, stage, before), /changed during the build/)
  fs.unlinkSync(path.join(stage, 'index.html'))
  assert.throws(() => writeWebManifest(root, stage), /output is incomplete/)
  assert.equal(fs.existsSync(path.join(stage, 'build-manifest.json')), false)
})

test('failed publication restores the previous web bundle and constrains cleanup paths', () => {
  const { root, stage } = fixture()
  fs.mkdirSync(path.join(root, 'web/dist'))
  fs.writeFileSync(path.join(root, 'web/dist/index.html'), 'previous bundle')
  assert.throws(() => publishWeb(root, path.join(root, 'bin/nonexistent')))
  assert.equal(fs.readFileSync(path.join(root, 'web/dist/index.html'), 'utf8'), 'previous bundle')
  assert.throws(() => publishWeb(root, path.join(root, 'frontend')), /outside its intended directory/)
  publishWeb(root, stage)
  assert.equal(fs.readFileSync(path.join(root, 'web/dist/index.html'), 'utf8'), '<div id="app"></div>')
})

test('candidate web output can be rolled back when subsequent Go checks fail', () => {
  const { root, stage } = fixture()
  fs.mkdirSync(path.join(root, 'web/dist'))
  fs.writeFileSync(path.join(root, 'web/dist/index.html'), 'previous verified bundle')
  const publication = publishWeb(root, stage, true)
  assert.equal(fs.readFileSync(path.join(root, 'web/dist/index.html'), 'utf8'), '<div id="app"></div>')
  publication.rollback()
  assert.equal(fs.readFileSync(path.join(root, 'web/dist/index.html'), 'utf8'), 'previous verified bundle')
  assert.equal(fs.existsSync(path.join(stage, 'assets/_helper.js')), true)
})

test('binary publication removes old commands but refuses caches and platform mixtures', () => {
  const { root } = fixture(), staged = path.join(root, 'bin/new-binaries'), target = path.join(root, 'bin/linux-amd64')
  fs.mkdirSync(staged); fs.mkdirSync(target)
  fs.writeFileSync(path.join(staged, 'api'), 'new-linux-binary')
  fs.writeFileSync(path.join(staged, 'build-manifest.json'), '{"binaries":[{"path":"api"}]}')
  fs.writeFileSync(path.join(target, 'api.exe'), 'old-windows-binary')
  assert.throws(() => publishBinaries(root, staged, target, ['api']), /unrelated files/)
  assert.equal(fs.readFileSync(path.join(target, 'api.exe'), 'utf8'), 'old-windows-binary')
  fs.unlinkSync(path.join(target, 'api.exe'))
  fs.writeFileSync(path.join(target, 'retired-command'), 'obsolete')
  fs.writeFileSync(path.join(target, 'build-manifest.json'), '{"binaries":[{"path":"retired-command"}]}')
  publishBinaries(root, staged, target, ['api'])
  assert.equal(fs.existsSync(path.join(target, 'retired-command')), false)
  assert.equal(fs.readFileSync(path.join(target, 'api'), 'utf8'), 'new-linux-binary')
  assert.throws(() => publishBinaries(root, path.join(root, 'bin/stage'), path.join(root, 'bin'), ['api']), /outside its intended directory/)
})

test('child commands preserve paths/arguments with spaces and propagate failures', () => {
  const { root } = fixture(), helper = path.join(root, 'helper with spaces.mjs')
  fs.writeFileSync(helper, 'process.stdout.write(JSON.stringify(process.argv.slice(2)))')
  const args = ['a value with spaces', 'literal $value; not a shell command']
  assert.deepEqual(JSON.parse(runCommand(process.execPath, [helper, ...args], { capture: true, cwd: root })), args)
  assert.throws(() => runCommand(process.execPath, ['-e', 'process.exit(7)'], { capture: true }), error => error.exitCode === 7)
})

test('target arguments reject typos, missing values and silently ignored combinations', () => {
  assert.deepEqual(parseArguments(['--goos', 'linux', '--goarch', 'amd64', '--output-dir', 'bin/runtime-v2', '--race']), {
    frontendOnly: false, verifyWebOnly: false, race: true, goos: 'linux', goarch: 'amd64', outputDir: 'bin/runtime-v2'
  })
  assert.throws(() => parseArguments(['--goos', '--race']), /Missing value/)
  assert.throws(() => parseArguments(['--skip-checks']), /Unknown/)
  assert.throws(() => parseArguments(['--frontend-only', '--race']), /cannot be combined/)
  assert.throws(() => parseArguments(['--frontend-only', '--verify-web']), /Choose either/)
})
