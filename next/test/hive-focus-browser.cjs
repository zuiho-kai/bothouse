// Optional: node --test next/test/hive-focus-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const test = require('node:test')
const { chromium } = require('playwright')

test('a real 304 hive poll keeps keyboard focus on the Claude sidebar button', async t => {
  const { start } = await import('../start.mjs')
  const room = await start({ port: 0, config: { life: false } })
  let browser
  t.after(async () => {
    await browser?.close()
    await room.close()
  })
  browser = await chromium.launch({ channel: 'chrome' })
  const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 1360, height: 860 } })
  page.setDefaultTimeout(15_000)
  const errors = []
  page.on('pageerror', err => errors.push(err.message))
  const nextUnchangedPoll = () => page.waitForResponse(response => {
    const url = new URL(response.url())
    return url.pathname === '/api/state' && url.searchParams.get('view') === 'hive' && response.status() === 304
  })
  await page.goto(room.url + '/#hive')
  await page.locator('.hv-board').waitFor()
  // The initial request lacks a role. Let the role-specific poll establish its ETag first.
  await (await nextUnchangedPoll()).finished()
  const claude = page.locator('#roles').getByRole('button', { name: 'Claude', exact: true })
  await claude.focus()
  const focused = () => claude.evaluate(button => document.activeElement === button)
  assert.ok(await focused(), 'Claude did not receive focus')
  const response = await nextUnchangedPoll()
  assert.ok(response.request().headers()['if-none-match'])
  await response.finished()
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  assert.ok(await focused(), 'an unchanged hive poll removed focus from Claude')
  assert.deepEqual(errors, [])
})
