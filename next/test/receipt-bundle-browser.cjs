// Optional: node --test next/test/receipt-bundle-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const test = require('node:test')
const { chromium } = require('playwright')

test('chat folds only adjacent deliveries and keeps the originals usable after a poll', async t => {
  const { start } = await import('../start.mjs')
  const desk = { token: randomUUID(), models: ['Ana'] }
  const house = await start({ port: 0, config: { life: false, users: { me: { devices: { desk } } } } })
  let browser
  t.after(async () => { await browser?.close(); await house.close() })
  browser = await chromium.launch({ channel: 'chrome' })
  const page = await browser.newPage({ locale: 'zh-CN', permissions: ['clipboard-read', 'clipboard-write'] })
  page.setDefaultTimeout(15_000)
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  const state = async () => {
    const response = await page.request.get(house.url + '/api/state?role=gpt&view=desk')
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const assignee = (await state()).hive.agents.find(a => a.name === 'Ana').id
  async function post(path, data) {
    const headers = path.startsWith('/worker/') ? { Authorization: 'Bearer ' + desk.token } : {}
    const response = await page.request.post(house.url + path, { data, headers })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const hive = (op, data) => post('/api/hive', { role: 'gpt', id: 'trip', op, requestId: randomUUID(), ...data })
  async function finish(reply) {
    const { job } = await post('/worker/claim', {})
    const { accepted } = await post('/worker/finish', { id: job.id, revision: job.revision, ...reply })
    assert.equal(accepted, true)
  }
  async function task(title, reply) {
    await hive('task', { taskId: title, title, assignee })
    await finish(reply)
  }
  await hive('create', { mode: 'chat', title: '出行', members: [assignee] })
  await task('查车次', { result: '上午九点出发' })
  await task('找站台', { result: '三号站台\n从北门进站' })
  const [first, second] = (await state()).messages
  assert.match(second.text, /#找站台 v1 · #[\da-f]{8}\n三号站台\n从北门进站/)
  await page.goto(house.url + '/#chat/gpt')
  const chat = page.locator('#messages')
  const bundle = chat.locator('.receipt-bundle')
  const summary = bundle.locator('summary')
  await chat.getByText('出行群 · 2 条结果', { exact: true }).waitFor()
  const bodies = bundle.locator('article .body p')
  assert.equal(await bodies.first().isVisible(), false)
  await summary.click()
  assert.deepEqual(await bodies.allTextContents(), [first.text, second.text])
  const original = bundle.locator('article[data-id="' + second.id + '"]')
  await original.getByRole('button', { name: '复制消息' }).click()
  await page.locator('#toast').filter({ hasText: '已复制' }).waitFor()
  assert.equal((await page.evaluate(() => navigator.clipboard.readText())).replaceAll('\r\n', '\n'), second.text)

  // The page learns about these changes through its own poll. No navigation or reload.
  await task('查票价', { result: '成人票二十元' })
  await chat.getByText('出行群 · 3 条结果', { exact: true }).waitFor()
  await bundle.getByText(/成人票二十元/).waitFor()
  await task('查余票', { error: '库存查询超时' })
  await task('确认返程', { result: '需要决定：是否当天返回？' })
  await hive('message', { to: assignee, private: true, text: '单独告诉我在哪里集合' })
  await finish({ result: '已收到 Ana 的回复，待你核对。\n私信集合点' })
  await task('查天气', { result: '下午有雨' })
  const separate = chat.locator(':scope > article .body p')
  await separate.filter({ hasText: '下午有雨' }).waitFor()
  assert.equal(await bodies.last().isVisible(), true)
  await summary.click()
  const messages = (await state()).messages
  assert.deepEqual(messages.map(m => m.delivered === true), [true, true, true, false, false, false, true])
  assert.equal(await bodies.last().isVisible(), false)
  assert.deepEqual(await bodies.allTextContents(), messages.slice(0, 3).map(m => m.text))
  assert.deepEqual(await separate.allTextContents(), messages.slice(3).map(m => m.text))
  for (const text of ['库存查询超时', '是否当天返回', '私信集合点', '下午有雨'])
    assert.ok(await separate.filter({ hasText: text }).isVisible())
  await summary.click()
  await original.getByRole('button', { name: '打开协作群' }).click()
  await page.waitForURL(url => url.hash === '#group/trip')
  await page.locator('.bh-group').getByRole('heading', { name: '出行', exact: true }).waitFor()
  assert.deepEqual(errors, [])
})
