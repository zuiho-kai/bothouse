// Optional: node --test next/test/reply-engine-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const test = require('node:test')
const { chromium } = require('playwright')

test('each chat reply keeps the engine that answered it, including on narrow screens and reload', async t => {
  const { start } = await import('../start.mjs')
  const device = 'workstation-long-device-name-in-the-study'
  const editor = 'editor-with-a-long-unbroken-model-identifier-2026'
  const remote = device + '/' + editor
  const token = randomUUID()
  const me = { models: { writer: { model: 'writer' }, editor: { model: 'editor' } }, defaultModel: 'writer',
    devices: { [device]: { token, models: [editor] } } }
  const calls = []
  const house = await start({ port: 0, config: { life: false, users: { me } },
    generate(model, input) {
      calls.push([model.model, input.text])
      return input.sources?.[0]?.text ?? '我们去湖边走走。'
    },
  })
  let browser
  t.after(async () => { await browser?.close(); await house.close() })
  browser = await chromium.launch({ channel: 'chrome' })
  const context = await browser.newContext({ locale: 'zh-CN' })
  context.setDefaultTimeout(15_000)
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  const saved = await page.request.post(house.url + '/api/save-document', {
    data: { name: '日程.md', topic: '湖畔活动', text: '集合地点是花园。' },
  })
  assert.ok(saved.ok(), await saved.text())
  await page.goto(house.url + '/#chat/gpt')
  const choice = page.getByLabel('聊天模型', { exact: true })
  const replies = page.locator('#messages article.assistant')
  async function send(text) {
    await page.getByLabel('消息', { exact: true }).fill(text)
    await page.getByRole('button', { name: '发送', exact: true }).click()
  }
  async function worker(op, body) {
    const response = await page.request.post(house.url + '/worker/' + op, {
      headers: { Authorization: 'Bearer ' + token }, data: { foreground: true, ...body },
    })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  async function answer(text, result, direct) {
    let job
    await t.waitFor(async () => {
      job = (await worker('claim')).job
      assert.ok(job)
    })
    assert.equal(job.model, editor)
    assert.equal(job.input.text, text)
    if (direct) assert.deepEqual(job.input, { text })
    else assert.ok(job.input.persona)
    // Changing the next model while the worker is busy must not relabel this turn.
    if (direct) await choice.selectOption('writer')
    assert.ok((await worker('finish', { id: job.id, result })).accepted)
    await replies.getByText(result, { exact: true }).waitFor()
  }
  await send('今天有什么安排？')
  await replies.getByText('我们去湖边走走。').waitFor()
  await choice.selectOption({ label: remote })
  await send('把安排写短一点')
  await answer('把安排写短一点', '湖边散步。', false)
  await choice.selectOption({ label: remote + ' · 直达' })
  await send('/进度')
  await answer('/进度', '原文已收到。', true)
  const question = '湖畔活动在哪里集合？'
  await send(question)
  await replies.nth(3).locator('.body > p').filter({ hasText: '集合地点是花园。' }).waitFor()
  await send(question)
  await replies.nth(4).getByText(/沿用上次回答/).waitFor()
  await send('/进度')
  await replies.nth(5).waitFor()
  await choice.selectOption('')
  await send('你好')
  await replies.nth(6).waitFor()
  assert.match(await replies.nth(6).innerText(), /本地工具/)
  assert.deepEqual(calls, [['writer', '今天有什么安排？'], ['writer', question]])

  async function history() {
    await replies.nth(6).waitFor()
    const labels = await replies.evaluateAll(rows => rows.map(row =>
      [...row.querySelectorAll('.meta .reply-engine')].map(label => label.textContent)))
    assert.deepEqual(labels, [['writer'], [remote], [remote], ['writer'], [], [], []])
    assert.equal(await page.locator('#messages article.user .reply-engine').count(), 0)
    assert.equal(await replies.nth(2).getByText('直达', { exact: true }).count(), 1)
    assert.doesNotMatch(await replies.nth(4).textContent(), /实际引擎/)
  }
  await history()
  await page.reload()
  await history()
  assert.equal(await choice.inputValue(), 'writer')

  // Changing the account's model list in another tab must not change who
  // receives a draft, even when the ordinary and direct options share a value.
  const settings = await context.newPage()
  settings.on('pageerror', e => errors.push(e.message))
  await settings.goto(house.url + '/#engines')
  const row = name => settings.locator('.eng-row').filter({ has: settings.getByText(name, { exact: true }) })
  const change = async (name, action) => {
    await row(name).getByRole('button', { name: action, exact: true }).click()
    await page.bringToFront()
    await choice.locator('option[value="' + name + '"]').first().waitFor({
      state: action === '断开' ? 'detached' : 'attached',
    })
  }
  const draft = page.getByLabel('消息', { exact: true })
  const submit = page.getByRole('button', { name: '发送', exact: true })
  await choice.selectOption('')
  await draft.fill('只留在本地的内容')
  await change('editor', '断开')
  assert.equal(await choice.inputValue(), '')
  assert.equal(await draft.inputValue(), '只留在本地的内容')
  await submit.click()
  await replies.nth(7).waitFor()
  assert.match(await replies.nth(7).innerText(), /本地工具/)
  assert.equal(calls.length, 2)

  await choice.selectOption({ label: 'writer · 直达' })
  await draft.fill('/进度')
  await change('editor', '重新启用')
  assert.equal(await choice.getAttribute('title'), 'writer · 直达')
  await settings.getByRole('button', { name: '改用本地工具' }).click()
  await row('writer').getByRole('button', { name: '设为默认' }).waitFor()
  assert.equal(await settings.locator('#model').inputValue(), '')
  await row('writer').getByRole('button', { name: '设为默认' }).click()
  await settings.getByRole('button', { name: '改用本地工具' }).waitFor()
  assert.equal(await settings.locator('#model').inputValue(), 'writer')
  await page.bringToFront()
  await submit.click()
  await replies.nth(8).getByText('直达', { exact: true }).waitFor()
  assert.deepEqual(calls.at(-1), ['writer', '/进度'])

  await choice.selectOption('editor')
  await choice.selectOption('')
  assert.doesNotMatch(await page.locator('#toast').innerText(), /消耗账号额度/)
  await choice.selectOption({ label: 'editor · 直达' })
  await draft.fill('不允许转给其他模型')
  await page.locator('#settingsButton').click()
  const panel = page.getByRole('dialog')
  // The dialog keeps the old list. This index becomes writer · 直达 when
  // editor disappears, so copying the numeric index could send the draft.
  await panel.getByLabel('当前页面的聊天模型').selectOption({ label: 'editor' })
  await change('editor', '断开')
  assert.equal(await choice.inputValue(), '')
  assert.match(await page.locator('#toast').innerText(), /本地工具/)
  await panel.getByRole('button', { name: '完成' }).click()
  assert.equal(await choice.inputValue(), '')
  assert.equal(await choice.getAttribute('title'), '本地工具')
  assert.equal(await draft.inputValue(), '不允许转给其他模型')
  await submit.click()
  await replies.nth(9).waitFor()
  assert.match(await replies.nth(9).innerText(), /本地工具/)
  assert.equal(calls.length, 3)
  await settings.close()

  const meta = replies.nth(2).locator('.meta')
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: 700 })
    await meta.evaluate(node => node.scrollIntoView({ block: 'center' }))
    assert.ok(await meta.evaluate(node => {
      const chat = node.closest('#messages')
      return chat.scrollWidth <= chat.clientWidth && [...node.querySelectorAll('.reply-engine,button')].every(el => {
        const { x, y, width, height } = el.getBoundingClientRect()
        return width > 0 && x >= 0 && x + width <= innerWidth && el.contains(document.elementFromPoint(x + width / 2, y + height / 2))
      })
    }), 'model label or message controls clipped at ' + width)
    for (const name of ['复制消息', '发到论坛']) await meta.getByRole('button', { name }).click({ trial: true })
  }
  assert.deepEqual(errors, [])
})
