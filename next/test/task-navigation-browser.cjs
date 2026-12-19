// Optional: node --test next/test/task-navigation-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const test = require('node:test')
const { chromium } = require('playwright')

test('task links keep the selected receipt and group dialog across navigation and refresh', async t => {
  const { start } = await import('../start.mjs')
  const token = randomUUID()
  const desk = { token, models: ['Ana', 'Bo'] }
  const house = await start({ port: 0, config: { life: false, users: { me: { devices: { desk } } } } })
  let browser
  t.after(async () => {
    await browser?.close()
    await house.close()
  })
  browser = await chromium.launch({ channel: 'chrome' })
  const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 360, height: 740 }, hasTouch: true })
  page.setDefaultTimeout(15_000)
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  async function post(path, data) {
    const headers = path.startsWith('/worker/') ? { Authorization: 'Bearer ' + token } : {}
    const response = await page.request.post(house.url + path, { data, headers })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const job = text => post('/api/jobs', { role: 'gpt', kind: 'model', model: 'Ana', device: 'desk', text })
  const hive = (op, data) => post('/api/hive', { role: 'deepseek', id: 'trip', op, requestId: randomUUID(), ...data })
  const panel = page.locator('#page')
  const detail = panel.locator('article.detail')
  const warning = panel.getByText(/这项任务不在最近/)
  const hash = () => new URL(page.url()).hash

  const target = await job('核对出行费用')
  const { job: lease } = await post('/worker/claim', {})
  const receipt = await post('/worker/finish', { id: lease.id, revision: lease.revision, result: '车费共计三十元' })
  assert.equal(receipt.accepted, true)
  for (const text of ['确定人数', '订票', '选餐厅', '查天气']) await job(text)

  // A stale link must never show another actionable task, even after a poll or reload.
  await page.goto(house.url + '/#jobs/unavailable')
  await warning.waitFor()
  assert.equal(hash(), '#jobs/unavailable')
  assert.equal(await detail.count(), 0)
  await job('确认时间')
  await panel.getByText('确认时间', { exact: true }).waitFor()
  await page.reload()
  await warning.waitFor()
  assert.equal(hash(), '#jobs/unavailable')
  assert.equal(await detail.count(), 0)
  await panel.getByRole('button', { name: /核对出行费用/ }).click()
  await warning.waitFor({ state: 'detached' })
  assert.equal(hash(), '#jobs/' + target.id)

  await page.locator('#progressButton').click()
  await panel.getByRole('button', { name: /核对出行费用/ }).click()
  const result = detail.getByText('车费共计三十元', { exact: true })
  await result.waitFor()
  const box = await result.boundingBox()
  assert.ok(box.y >= 0 && box.y + box.height <= (await page.locator('#dock').boundingBox()).y, 'receipt hidden below dock')
  const surface = page.locator('#surface')
  assert.ok(await surface.evaluate(node => node.scrollTop > 0))
  await surface.evaluate(node => { node.scrollTop = 0 })
  await job('整理行程')
  await panel.getByText('整理行程', { exact: true }).waitFor()
  assert.equal(await surface.evaluate(node => node.scrollTop), 0, 'a poll moved the reader')

  const state = await page.request.get(house.url + '/api/state?view=hive')
  const { agents } = (await state.json()).hive
  await hive('create', { mode: 'chat', title: '周末出行', members: agents.filter(a => a.kind === 'model').map(a => a.id) })
  const first = { taskId: '地点/站台 #2', title: '确定站台' }
  const second = { taskId: 'rail', title: '核对车次' }
  await hive('task', first)
  await hive('task', second)
  await page.locator('#progressButton').click()
  const dialog = task => page.getByRole('dialog', { name: task.title, exact: true })
  const link = task => '#group/trip/' + encodeURIComponent(task.taskId)
  await panel.getByRole('button', { name: /确定站台/ }).click()
  await dialog(first).waitFor()
  assert.equal(hash(), link(first))
  await dialog(first).getByRole('button', { name: '关闭' }).click()
  await page.waitForURL(url => url.hash === '#group/trip')
  await panel.getByRole('button', { name: second.title, exact: true }).click()
  await dialog(second).waitFor()
  assert.equal(hash(), link(second))
  await page.reload()
  await dialog(second).waitFor()
  await page.keyboard.press('Escape')
  await page.waitForURL(url => url.hash === '#group/trip')
  await page.reload()
  await panel.getByRole('button', { name: second.title, exact: true }).waitFor()
  assert.equal(await page.getByRole('dialog').count(), 0)
  await page.goBack()
  await page.waitForURL(url => url.hash === '#progress')
  await panel.getByRole('button', { name: /核对车次/ }).waitFor()
  assert.deepEqual(errors, [])
})
