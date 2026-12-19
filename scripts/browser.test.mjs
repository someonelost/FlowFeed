import { readFileSync } from 'node:fs'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { randomBytes } from 'node:crypto'
import { setTimeout as delay } from 'node:timers/promises'

const { chromium } = createRequire(new URL('../frontend/package.json', import.meta.url))('playwright-core')
const port = Number(process.env.STRATA_TEST_PORT)
if (!Number.isInteger(port) || port < 1024 || port > 65535 || port === 8080) throw Error('Use an isolated STRATA_TEST_PORT')
const baseURL = 'http://127.0.0.1:' + port
const suffix = randomBytes(5).toString('hex')
const title = '浏览器验收 ' + suffix
const errors = []
const browser = await chromium.launch({ executablePath: process.env.STRATA_CHROMIUM })

async function register(role) {
  const page = await browser.newPage({ baseURL, viewport: { width: 1366, height: 768 } })
  page.setDefaultTimeout(15000)
  await page.route(/^https?:/, route => new URL(route.request().url()).origin === baseURL ? route.continue() : route.abort())
  await page.addInitScript(() => {
    document.addEventListener('loadstart', event => {
      const player = event.target
      if (player instanceof HTMLVideoElement && player.closest('.video-player')) {
        player.requestVideoFrameCallback(now => { player.dataset.firstFrame = String(Math.round(now)) })
      }
    }, true)
  })
  page.on('pageerror', e => errors.push(e.message))
  await page.goto('/')
  await page.click('.login')
  await page.click('dialog .text-button')
  await page.fill('[autocomplete=username]', role + suffix)
  await page.fill('[autocomplete=new-password]', 'Only-test-' + suffix)
  await page.fill('[autocomplete=nickname]', role)
  const login = page.waitForResponse('**/api/v1/auth/login')
  await page.click('dialog button[type=submit]')
  const { user } = await (await login).json()
  await page.locator('dialog').waitFor({ state: 'hidden' })
  await page.reload()
  await page.locator('.account-trigger').waitFor()
  return { page, id: user.id }
}

async function publish(page, buffer) {
  await page.goto('/publish')
  await page.setInputFiles('input[accept*="video"]', { name: 'sample.webm', mimeType: 'video/webm', buffer })
  await page.fill('.upload-page input[maxlength="120"]', title)
  let firstID
  // Drop the acknowledgement after the server has committed the first request.
  await page.route('**/api/v1/videos', async route => {
    const response = await route.fetch()
    firstID = (await response.json()).id
    await route.abort('failed')
  }, { times: 1 })
  const submit = page.locator('.upload-page button[type=submit]')
  await submit.click()
  await page.locator('.upload-page .form-error').waitFor()
  assert.ok(firstID)
  // Publishing B between two A attempts must not replace A's lost receipt.
  await page.fill('.upload-page input[maxlength="120"]', 'B ' + suffix)
  await submit.click()
  await page.waitForURL(/\?video=\d+$/)
  const secondID = new URL(page.url()).searchParams.get('video')
  assert.ok(secondID && secondID !== String(firstID))
  await page.goto('/publish')
  await page.setInputFiles('input[accept*="video"]', { name: 'sample.webm', mimeType: 'video/webm', buffer })
  await page.fill('.upload-page input[maxlength="120"]', title)
  await submit.click()
  await page.waitForURL('/?video=' + firstID)
  await page.getByRole('heading', { name: title }).waitFor()
  // Leave only A in this author's feed. Its shared media must still play.
  const removed = await page.request.delete('/api/v1/videos/' + secondID, { headers: { Origin: baseURL } })
  assert.equal(removed.status(), 200)
  console.log('PASS upload, lost A acknowledgement, publish B, reload and retry A with original ID', firstID)
  return firstID
}

// Exercise transport limits without storing large binaries. Padding is for
// byte accounting and resume tests, not a decoding or codec benchmark.
async function uploadLimits(page, buffer) {
  const sizes = process.env.STRATA_UPLOAD_TEST === '1' ? [1, 8, 50, 128, 129] : [8]
  for (const mib of sizes) {
    await page.goto('/publish')
    await page.locator('input[type=file]').first().waitFor({ state: 'attached' })
    await page.locator('input[accept*="video"]').evaluate((input, { bytes, mib }) => {
      const transfer = new DataTransfer()
      const padding = new Uint8Array(mib * 1048576 - bytes.length)
      transfer.items.add(new File([new Uint8Array(bytes), padding], mib + '.webm', { type: 'video/webm' }))
      input.files = transfer.files
      input.dispatchEvent(new Event('change', { bubbles: true }))
    }, { bytes: [...buffer], mib })
    if (mib > 128) {
      await page.locator('.form-error').filter({ hasText: '128' }).waitFor()
      console.log('PASS oversized file rejected before upload')
      continue
    }
    const start = Date.now()
    const submit = page.locator('.upload-page button[type=submit]')
    const parts = []
    const record = request => {
      if (request.method() === 'PUT' && request.url().includes('/parts/')) parts.push(request.url())
    }
    page.on('request', record)
    if (mib === 8) {
      await page.route('**/parts/1', route => route.abort(), { times: 1 })
      await submit.click()
      await page.locator('.form-error').waitFor()
    }
    await submit.click()
    await page.waitForURL(/\?video=\d+$/, { timeout: 90000 })
    page.off('request', record)
    assert.equal(new Set(parts).size, Math.ceil(mib / 4))
    if (mib === 8) assert.deepEqual(parts.map(url => url.split('/').at(-1)), ['0', '1', '1'])
    else assert.equal(parts.length, Math.ceil(mib / 4))
    console.log('PASS upload MiB', mib, 'part attempts', parts.length, 'elapsed ms', Date.now() - start)
  }
}

// A local send receipt must not disguise a gap larger than a full page.
async function messageRecovery(sender, recipient) {
  const inbox = recipient.page
  await inbox.route('**/api/v1/events', route => route.abort())
  await inbox.reload({ waitUntil: 'domcontentloaded' })
  await inbox.locator('.message-bubble').filter({ hasText: title }).waitFor()
  for (let i = 1; i <= 35; i++) {
    await delay(520) // respect the two messages per second limit
    const res = await sender.page.request.post('/api/v1/users/' + recipient.id + '/messages', {
      headers: { Origin: baseURL }, data: { body: 'offline-' + i, request_id: suffix + '-' + i },
    })
    assert.ok(res.ok(), 'message ' + i + ' returned ' + res.status())
  }
  await inbox.fill('#message-draft', 'offline-reply')
  await inbox.click('.message-compose button')
  await inbox.getByRole('log').getByText('offline-reply', { exact: true }).waitFor()
  await inbox.getByRole('log').getByText('offline-35', { exact: true }).waitFor({ timeout: 65000 })
  const cursors = []
  await inbox.route('**/api/v1/users/*/messages?*', route => {
    const before = new URL(route.request().url()).searchParams.get('before_id')
    if (before) {
      cursors.push(before)
      if (cursors.length === 1) return route.fulfill({ status: 500, json: {} })
    }
    return route.continue()
  })
  await inbox.locator('.older-messages').click()
  await inbox.getByRole('button', { name: '重试加载更早消息' }).click()
  await inbox.locator('.message-bubble').filter({ hasText: title }).waitFor()
  assert.equal(cursors.length, 2)
  assert.equal(cursors[0], cursors[1])
  assert.deepEqual(await inbox.locator('.message-bubble').allTextContents(),
    [title, ...Array.from({ length: 35 }, (_, i) => 'offline-' + (i + 1)), 'offline-reply'])
  console.log('PASS SSE outage, 35 incoming messages, local reply and same-cursor retry after HTTP 500')
}

async function changedCookie(page, authorID) {
  await page.goto('/settings')
  await page.locator('.session-current').waitFor()
  await page.fill('.settings-grid [autocomplete=nickname]', 'stale-draft')
  // Change the shared cookie without navigating the page holding the draft.
  const login = await page.request.post('/api/v1/auth/login', {
    headers: { Origin: baseURL }, data: { username: 'author' + suffix, password: 'Only-test-' + suffix },
  })
  assert.equal((await login.json()).user.id, authorID)
  const patch = page.waitForResponse(r => r.request().method() === 'PATCH' && r.url().endsWith('/api/v1/me'))
  await page.getByRole('button', { name: '保存资料' }).click()
  const conflict = await patch
  assert.equal(conflict.status(), 409)
  assert.equal((await conflict.json()).error.code, 'session_changed')
  await page.locator('.account-trigger[aria-label="用户菜单：author"]').waitFor()
  const me = await (await page.request.get('/api/v1/me')).json()
  assert.equal(me.id, authorID)
  assert.equal(me.display_name, 'author')
  console.log('PASS shared cookie changed, stale draft refused and current account refreshed')
}

async function switchedConversation(page, peerID) {
  await page.goto('/messages/' + peerID)
  await page.locator('.message-bubble').first().waitFor()
  await page.fill('#message-draft', 'previous-account-draft')
  const headers = { Origin: baseURL }
  const data = { username: 'other' + suffix, password: 'Only-test-' + suffix }
  const account = await page.request.post('/api/v1/auth/register', { headers, data: { ...data, display_name: 'other' } })
  assert.equal(account.status(), 201)
  const login = await page.request.post('/api/v1/auth/login', { headers, data })
  const userID = String((await login.json()).user.id)
  const unexpected = []
  page.on('request', req => {
    if (req.headers()['x-strata-user'] === userID && req.url().includes('/users/' + peerID + '/')) unexpected.push(req.url())
  })
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await page.waitForURL('**/messages')
  await page.locator('.account-trigger[aria-label="用户菜单：other"]').waitFor()
  assert.equal(await page.locator('#message-draft').count(), 0)
  assert.deepEqual(unexpected, [])
  console.log('PASS account switch returned to contacts without opening the old peer')
}

async function watch(page, id, width, height, latency) {
  await page.setViewportSize({ width, height })
  if (latency) await page.route('**/media/**', async route => { await delay(latency); await route.continue() })
  await page.goto('/?video=' + id, { waitUntil: 'domcontentloaded' })
  const player = page.locator('.video-player video')
  await player.waitFor()
  await page.locator('.video-player video[data-first-frame]').waitFor()
  const ms = await player.getAttribute('data-first-frame')
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  const buttons = await page.locator('.actions button').evaluateAll(all => all.map(b => [b.offsetWidth, b.offsetHeight]))
  assert.ok(buttons.length >= 3 && buttons.every(([w, h]) => w >= 44 && h >= 44), JSON.stringify(buttons))
  if (process.env.STRATA_SCREENSHOTS) {
    await page.waitForFunction(() => document.querySelector('.video-player video')?.currentTime >= 0.25)
    await page.screenshot({ path: process.env.STRATA_SCREENSHOTS + '/feed-' + width + '.png', animations: 'disabled' })
  }
  if (latency) await page.unroute('**/media/**')
  console.log('PASS viewport', width, height, 'media delay', latency, 'ms, first frame at', ms, 'ms')
}

try {
  const author = await register('author')
  const reader = await register('reader')
  const page = reader.page
  console.log('PASS two isolated registrations, login and session restoration')
  // Deterministic VP8 testsrc2, 180x320 at 12 fps for two seconds.
  const buffer = readFileSync(new URL('../cmd/smoke/testdata/clip.webm', import.meta.url))
  const headers = { Origin: baseURL }
  const uploaded = await author.page.request.post('/api/v1/media', {
    headers, multipart: { video: { name: 'broken.webm', mimeType: 'video/webm', buffer: buffer.subarray(0, 110) } },
  })
  assert.equal(uploaded.status(), 201)
  const broken = await author.page.request.post('/api/v1/videos', {
    headers, data: { title, media_path: (await uploaded.json()).media_path, request_id: 'broken-' + suffix },
  })
  assert.equal(broken.status(), 400)
  assert.equal((await broken.json()).error.code, 'unplayable_video')
  console.log('PASS truncated WebM rejected at publication')
  const id = await publish(author.page, buffer)
  await watch(page, id, 1366, 768, 0)
  await watch(page, id, 820, 1024, 0)
  await watch(page, id, 390, 844, 250)
  await page.click('[aria-label="关注作者"]')
  await page.locator('[aria-label="取消关注作者"]:enabled').waitFor()
  for (const name of ['点赞', '收藏']) {
    await page.click('[aria-label="' + name + '"]')
    await page.locator('[aria-label="' + name + '"][aria-pressed=true]:enabled').waitFor()
  }
  await page.click('[aria-label="查看评论"]')
  await page.fill('#comment-draft', title)
  await page.click('.comment-form button')
  await page.locator('.comment-row p').filter({ hasText: title }).first().waitFor()
  page.once('dialog', dialog => dialog.accept())
  await page.click('.comment-row button')
  await page.locator('.comment-row').waitFor({ state: 'hidden' })
  await page.click('[aria-label="关闭评论"]')
  for (const path of ['/favorites', '/following']) {
    await page.goto(path)
    await page.getByRole('heading', { name: title }).waitFor()
    await page.locator('[aria-label="点赞"][aria-pressed=true]').waitFor()
  }
  console.log('PASS follow, reactions, comment create/delete, favorites and following')
  await author.page.goto('/users/' + reader.id)
  await author.page.click('.profile-actions .primary')
  await author.page.locator('.profile-actions .ghost:enabled').filter({ hasText: /已关注|取消关注/ }).waitFor()
  await page.goto('/messages/' + author.id)
  await page.fill('#message-draft', title)
  await page.click('.message-compose button')
  await page.locator('.message-bubble').filter({ hasText: title }).waitFor()
  await author.page.goto('/messages/' + reader.id)
  await author.page.locator('.message-bubble').filter({ hasText: title }).waitFor()
  console.log('PASS mutual follow and private message delivery')
  if (process.env.STRATA_STEPS === '1') await messageRecovery(reader, author)
  await page.route('**/api/v1/feed?*', route => route.abort(), { times: 1 })
  await page.goto('/latest')
  await page.getByRole('button', { name: '重新加载' }).click()
  await page.getByRole('heading', { name: title }).waitFor()
  console.log('PASS feed network failure and retry')
  await uploadLimits(author.page, buffer)
  await changedCookie(page, author.id)
  await switchedConversation(page, reader.id)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
