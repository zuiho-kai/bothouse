// node --test next/test/expression-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const { join } = require('node:path')
const { test, before, after } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel: 'chrome', timeout: 60_000 }) })
after(() => browser?.close())

const picture = '#portrait .talk-to-resident img'
const button = (page, name) => page.getByRole('button', { name, exact: true })
async function portrait(page, src) {
  const img = page.locator(picture)
  await img.waitFor()
  await page.waitForFunction(({ picture, src }) => {
    const node = document.querySelector(picture)
    return node?.getAttribute('src') === src && node.complete && node.naturalWidth > 0
  }, { picture, src })
  assert.ok(await img.isVisible())
}

// Only the device is simulated. The queue, role-specific polling and receipts are real.
async function setup(t) {
  const { start } = await import('../start.mjs')
  const token = randomUUID()
  const desk = { token, models: ['draft'] }
  const house = await start({ port: 0, config: { life: false, users: { me: { devices: { desk } } } } })
  const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 1440, height: 900 } })
  page.setDefaultTimeout(30_000)
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  page.on('response', r => { if (r.status() >= 400) errors.push(r.status() + ' ' + r.url()) })
  t.after(async () => {
    await page.close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  async function post(path, data) {
    const headers = path.startsWith('/worker/') ? { Authorization: 'Bearer ' + token } : {}
    const response = await page.request.post(house.url + path, { data, headers })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  async function run(role, text, idle) {
    const task = await post('/api/jobs', { role, kind: 'model', device: 'desk', model: 'draft', text })
    assert.equal(task.status, 'queued')
    if (idle) {
      await page.locator('#continuation .list-row').filter({ hasText: text }).filter({ hasText: '等待设备领取' }).waitFor()
      await portrait(page, idle)
    }
    const { job } = await post('/worker/claim', {})
    assert.equal(job.id, task.id)
    const { id, revision } = job
    await button(page, '正在处理 · ' + text).waitFor()
    return { id, finish: async receipt => {
      const result = await post('/worker/finish', { id, revision, ...receipt })
      assert.equal(result.accepted, true)
    } }
  }
  await page.goto(house.url + '/#home')
  await page.locator(picture).waitFor()
  return { page, run }
}

test('the selected resident shows real progress, celebrates a returned receipt and stops on failure', async t => {
  const { page, run } = await setup(t)
  for (const [name, id, thinking] of [['Claude', 'claude', 'think'], ['GPT', 'gpt', 'original-hero']]) {
    const idle = '/art/' + id + '-original-hero.webp'
    const active = '/art/' + id + '-' + thinking + '.webp'
    await button(page, '切换到 ' + name).click()
    await portrait(page, idle)
    assert.equal(await page.inputValue('#actor'), id)
    await button(page, '继续与' + name + '的对话').waitFor()
    const title = '核对' + name + '的清单'
    const task = await run(id, title, idle)
    await portrait(page, active)
    await task.finish({ result: '清单核对完毕' })
    await button(page, '有回执了 · ' + title).waitFor()
    await portrait(page, '/art/' + id + '-happy.webp')
    const failed = await run(id, '检查缺失的附件')
    await portrait(page, active)
    await failed.finish({ error: '没有找到附件' })
    await button(page, '继续与' + name + '的对话').waitFor()
    await portrait(page, idle)
  }
  await button(page, '切换到 DeepSeek').click()
  await portrait(page, '/art/deepseek-talk.webp')
  assert.equal(await page.inputValue('#actor'), 'deepseek')
  const detail = page.locator('article.detail')
  const title = '核对周五的车次'
  const first = await run('deepseek', title, '/art/deepseek-talk.webp')
  await portrait(page, '/art/deepseek-think.webp')
  await button(page, '正在处理 · ' + title).click()
  await page.waitForURL('**/#jobs/' + first.id)
  await detail.locator('.badge.running').waitFor()
  assert.equal(await detail.locator('.deliverable').count(), 0)
  await page.goBack()
  await portrait(page, '/art/deepseek-think.webp')
  await button(page, '切换到 Claude').click()
  await portrait(page, '/art/claude-original-hero.webp')
  await button(page, '继续与Claude的对话').waitFor()
  await button(page, '切换到 DeepSeek').click()
  await portrait(page, '/art/deepseek-think.webp')
  const result = '周五十点在南站集合'
  await first.finish({ result })
  await portrait(page, '/art/deepseek-original-hero.webp')
  await button(page, '有回执了 · ' + title).click()
  await page.waitForURL('**/#jobs/' + first.id)
  await detail.locator('.badge.done').waitFor()
  assert.equal(await detail.locator('.deliverable').textContent(), result)
  await page.goBack()
  await portrait(page, '/art/deepseek-original-hero.webp')
  const second = await run('deepseek', '核实返程票')
  await portrait(page, '/art/deepseek-think.webp')
  await second.finish({ error: '未查到返程票' })
  await portrait(page, '/art/deepseek-talk.webp')
  await button(page, '继续与DeepSeek的对话').waitFor()
  await button(page, '任务进度').click()
  await page.locator('.progress-entry').filter({ hasText: '核实返程票' }).filter({ hasText: '失败' }).click()
  await page.waitForURL('**/#jobs/' + second.id)
  await detail.locator('.badge.failed').waitFor()
  await detail.getByText(/未查到返程票/).waitFor()
})

test('daily, picture-book and uploaded portraits survive running and completed tasks for the same resident', async t => {
  const { page, run } = await setup(t)
  await portrait(page, '/art/claude-original-hero.webp')
  for (const [mode, file] of [['daily', 'claude-walk.webp'], ['paint', 'claude-hero.webp'], ['upload']]) {
    await button(page, '切换外观').click()
    assert.equal(await page.inputValue('#artRole'), 'claude')
    let src
    if (mode === 'upload') {
      await page.locator('[data-art=original]').click()
      await page.locator('#artUpload').setInputFiles(join(__dirname, '../examples/遥川.png'))
      await page.locator(picture + '[src^="data:image/"]').waitFor()
      src = await page.locator(picture).getAttribute('src')
    } else {
      await page.locator('[data-art=' + mode + ']').click()
      src = '/art/' + file
    }
    await button(page, '关闭外观').click()
    await portrait(page, src)
    const title = '核对书目 ' + mode
    const task = await run('claude', title)
    await portrait(page, src)
    await task.finish({ result: '已核对' })
    await button(page, '有回执了 · ' + title).waitFor()
    await portrait(page, src)
    assert.equal(await page.inputValue('#actor'), 'claude')
  }
})
