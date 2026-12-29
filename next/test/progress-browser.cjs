// Optional: node --test next/test/progress-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const test = require('node:test')
const { chromium } = require('playwright')

test('progress follows ordinary and hive jobs across roles, with private receipts and narrow-screen deep links', async t => {
  const { start } = await import('../start.mjs')
  const token = randomUUID()
  const desk = { token, models: ['draft', 'Ana', 'Bo'] }
  const house = await start({ port: 0, config: { life: false, users: { me: { devices: { desk } } } } })
  let browser
  t.after(async () => {
    await browser?.close()
    await house.close()
  })
  browser = await chromium.launch({ channel: 'chrome' })
  const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 1360, height: 840 } })
  page.setDefaultTimeout(10_000)
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  page.on('response', r => { if (r.status() >= 400) errors.push(r.status() + ' ' + r.url()) })

  // Only the external device is synthetic. Use the real queue, worker lease and state polling.
  async function post(path, data) {
    const headers = path.startsWith('/worker/') ? { Authorization: 'Bearer ' + token } : {}
    const response = await page.request.post(house.url + path, { data, headers })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  async function claim(model) {
    const { job } = await post('/worker/claim', {})
    assert.equal(job.model, model)
    return job
  }
  async function finish({ id, revision }, result) {
    const receipt = await post('/worker/finish', { id, revision, ...result })
    assert.equal(receipt.accepted, true)
  }
  const hive = (op, data) => post('/api/hive', { op, id: 'trip', role: 'deepseek', requestId: randomUUID(), ...data })
  const panel = page.locator('#page')
  const row = title => panel.locator('a,button').filter({ hasText: title })
  async function progress() {
    const button = page.locator('#progressButton')
    await button.waitFor()
    const { x, y, width, height } = await button.boundingBox()
    assert.ok(x >= 0 && y >= 0 && x + width <= page.viewportSize().width && y + height <= page.viewportSize().height)
    await button.click()
    await page.waitForURL(url => url.hash === '#progress')
    await panel.waitFor()
  }
  const draft = '还没发给 Claude 的草稿'
  await page.goto(house.url + '/#chat/claude')
  await page.locator('#text').fill(draft)
  assert.equal(await page.locator('#actor').inputValue(), 'claude')
  const toasts = []
  await page.exposeFunction('captureToast', text => toasts.push(text))
  await page.locator('#toast').evaluate(node => {
    new MutationObserver(records => {
      for (const record of records) for (const item of record.addedNodes) window.captureToast(item.textContent)
    }).observe(node, { childList: true })
  })

  const title = '准备会场路线'
  const job = await post('/api/jobs', {
    role: 'gpt', kind: 'model', device: 'desk', model: 'draft', text: title, requestId: randomUUID(),
  })
  assert.equal(job.status, 'queued')
  await progress()
  await row(title).filter({ hasText: /待领取|等待|排队/ }).waitFor()
  const active = await claim('draft')
  assert.equal(active.id, job.id)
  await row(title).filter({ hasText: /执行中|进行中/ }).waitFor()
  const result = '私人回执：北门碰面'
  await finish(active, { result })
  await row(title).filter({ hasText: /已完成|已返回|已回执/ }).waitFor()
  await t.waitFor(() => assert.ok(toasts.some(text => text.includes('GPT'))))
  await row(title).click()
  await page.waitForURL(url => url.hash === '#jobs/' + job.id)
  const detail = panel.getByRole('article')
  await detail.getByRole('heading', { name: title, exact: true }).waitFor()
  assert.equal(await detail.locator('.deliverable').textContent(), result)

  const response = await page.request.get(house.url + '/api/state?view=hive')
  const { agents } = (await response.json()).hive
  const ids = Object.fromEntries(agents.map(a => [a.name, a.id]))
  const decision = { taskId: '结论/地点 #2', title: '确定集合点', assignee: ids.Ana }
  const failed = { taskId: 'rail', title: '核对车次', assignee: ids.Bo }
  await hive('create', { mode: 'chat', title: '周末出行', members: [ids.Ana, ids.Bo] })
  await hive('task', decision)
  await hive('task', failed)
  const ana = await claim('Ana')
  await progress()
  await row(decision.title).filter({ hasText: /执行中|进行中/ }).waitFor()
  await finish(ana, { result: '需要决定：私人选项甲还是乙？' })
  await finish(await claim('Bo'), { error: '私人错误：车次查询超时' })
  await row(decision.title).filter({ hasText: /待决定|等你决定/ }).waitFor()
  await row(failed.title).filter({ hasText: /失败/ }).waitFor()

  await page.setViewportSize({ width: 360, height: 740 })
  assert.ok(await panel.evaluate(el => [document.documentElement, el].every(box => box.scrollWidth <= box.clientWidth)))
  for (const task of [decision, failed]) {
    await row(task.title).click()
    await page.waitForURL(url => url.hash === '#group/trip/' + encodeURIComponent(task.taskId))
    const dialog = page.getByRole('dialog', { name: task.title, exact: true })
    await dialog.waitFor()
    if (task === decision) await dialog.getByRole('button', { name: '给出决定' }).waitFor()
    else await dialog.getByText(/未完成 · 私人错误/).waitFor()
    await dialog.getByRole('button', { name: '关闭' }).click()
    await progress()
  }
  await row(title).click()
  await detail.getByRole('heading', { name: title, exact: true }).waitFor()
  assert.doesNotMatch(toasts.join('\n'), /私人|准备会场路线|确定集合点|核对车次/)
  await page.goto(house.url + '/#chat/claude')
  await page.locator('#text').waitFor()
  assert.equal(await page.locator('#text').inputValue(), draft)
  assert.deepEqual(errors, [])
})
