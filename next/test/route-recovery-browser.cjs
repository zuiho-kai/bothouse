// Optional: node --test next/test/route-recovery-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const { after, before, test } = require('node:test')
const { chromium } = require('playwright')

let house, browser
const token = randomUUID()
const task = { taskId: '周末/站台 #2', title: '确定集合站台' }
const link = '#group/trip/' + encodeURIComponent(task.taskId)
const viewOf = request => new URL(request.url()).searchParams.get('view')
const offline = route => route.fulfill({ status: 503, json: { message: '测试断开' } })

async function post(path, body) {
  const headers = { 'Content-Type': 'application/json' }
  if (path.startsWith('/worker/')) headers.Authorization = 'Bearer ' + token
  const response = await fetch(house.url + path, { method: 'POST', headers, body: JSON.stringify(body) })
  const data = await response.json()
  assert.ok(response.ok, JSON.stringify(data))
  return data
}
const job = text => post('/api/jobs', { role: 'gpt', kind: 'model', device: 'desk', model: 'Ana', text })

before(async () => {
  const { start } = await import('../start.mjs')
  const desk = { token, models: ['Ana', 'Bo'] }
  house = await start({ port: 0, config: { life: false, users: { me: { devices: { desk } } } } })
  const { hive } = await (await fetch(house.url + '/api/state?view=hive')).json()
  const members = hive.agents.filter(a => a.kind === 'model').map(a => a.id)
  const group = (op, data) => post('/api/hive', { op, id: 'trip', role: 'deepseek', requestId: randomUUID(), ...data })
  await group('create', { mode: 'chat', title: '周末出行', members })
  await group('task', task)
  for (let i = 1; i <= 14; i++) await job('核对候车路线 ' + i)
  browser = await chromium.launch({ channel: 'chrome' })
})
after(async () => {
  await browser?.close()
  await house?.close()
})

async function mobile(t) {
  const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 360, height: 740 }, hasTouch: true })
  page.setDefaultTimeout(15_000)
  const errors = []
  page.on('pageerror', err => errors.push(err.message))
  t.after(async () => {
    await page.close()
    assert.deepEqual(errors, [])
  })
  const panel = page.locator('#page')
  const row = panel.getByRole('button', { name: new RegExp(task.title) })
  const retry = panel.getByRole('button', { name: '重试', exact: true })
  const dialog = page.getByRole('dialog', { name: task.title, exact: true })
  const hash = () => new URL(page.url()).hash
  return { page, panel, row, retry, dialog, hash }
}

test('503 gives a retry on the requested task; polling recovers the next failure without a click', async t => {
  const { page, panel, row, retry, dialog, hash } = await mobile(t)
  // Keep the background poll from racing the manual retry, then let it recover the second outage.
  const now = Date.now()
  await page.clock.install({ time: new Date(now) })
  await page.clock.pauseAt(new Date(now + 60_000))
  let down = true
  await page.route('**/api/state*', route =>
    down && viewOf(route.request()) === 'group/trip' ? offline(route) : route.continue())
  await page.goto(house.url + '/#progress')
  await row.click()
  await retry.waitFor()
  assert.equal(hash(), link)
  assert.match(await panel.innerText(), /重连/)
  assert.equal(await dialog.count(), 0)
  down = false
  await retry.click()
  await dialog.waitFor()
  assert.equal(hash(), link)
  await page.goBack()
  await row.waitFor()
  assert.equal(hash(), '#progress')

  down = true
  await page.goForward()
  await retry.waitFor()
  down = false
  await page.clock.resume()
  await dialog.waitFor()
  assert.equal(hash(), link)
  assert.equal(await retry.count(), 0)
})

test('Back from a group task returns to the same part of a long progress list', async t => {
  const { page, panel, row, dialog, hash } = await mobile(t)
  await page.goto(house.url + '/#progress')
  await row.scrollIntoViewIfNeeded()
  const before = await panel.evaluate(node => node.scrollTop)
  assert.ok(before > 0)
  await row.click()
  await dialog.waitFor()
  await page.goBack()
  await row.waitFor()
  assert.equal(hash(), '#progress')
  await t.waitFor(async () => {
    assert.equal(await panel.evaluate(node => node.scrollTop), before, 'Back lost the progress position')
  })
  await page.goForward()
  await dialog.waitFor()
  assert.equal(hash(), link)
})

test('late group replies cannot replace a newer route or a draft', async t => {
  const { page, row, dialog, retry, hash } = await mobile(t)
  const release = Promise.withResolvers()
  await page.route('**/api/state*', async route => {
    if (viewOf(route.request()) !== 'group/trip') return route.continue()
    await release.promise
    await route.continue()
  })
  await page.goto(house.url + '/#chat/claude')
  const editor = page.locator('#text')
  const draft = '还没有发出去的会面地点'
  await editor.fill(draft)
  await page.locator('#progressButton').click()
  const slow = page.waitForRequest(r => viewOf(r) === 'group/trip')
  await row.click()
  await slow
  await page.goBack()
  await row.waitFor()
  await page.goForward()
  await page.getByText('正在打开…', { exact: true }).waitFor()
  await page.goBack()
  await row.waitFor()
  await page.goBack()
  await editor.waitFor()
  const late = page.waitForResponse(r => viewOf(r) === 'group/trip')
  release.resolve()
  await (await late).finished()
  await page.waitForResponse(r => viewOf(r) === 'desk')
  assert.equal(hash(), '#chat/claude')
  assert.equal(await editor.inputValue(), draft)
  assert.equal(await dialog.count(), 0)
  assert.equal(await retry.count(), 0)
})

test('mobile progress toast stays below the toolbar and dismisses on entry', async t => {
  const { page, row } = await mobile(t)
  await page.goto(house.url + '/#chat/claude')
  await page.locator('#text').waitFor()
  const { job: active } = await post('/worker/claim', {})
  const receipt = await post('/worker/finish', { id: active.id, revision: active.revision, result: '私人回执：北门集合' })
  assert.equal(receipt.accepted, true)
  const toast = page.locator('#toast')
  await toast.waitFor()
  assert.doesNotMatch(await toast.innerText(), /私人回执|核对候车路线/)
  const toolbar = await page.locator('#toolbar').boundingBox()
  assert.ok((await toast.boundingBox()).y >= toolbar.y + toolbar.height, 'toast covered the toolbar')
  await page.locator('#progressButton').click()
  await row.waitFor()
  assert.equal(await toast.isVisible(), false)
})
