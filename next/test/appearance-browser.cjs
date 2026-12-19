// Optional: node --test next/test/appearance-browser.cjs with Playwright and Chrome.
const assert = require('node:assert/strict')
const test = require('node:test')
const { chromium } = require('playwright')

const button = (page, name) => page.getByRole('button', { name, exact: true })
const editor = page => page.getByRole('textbox', { name: '消息', exact: true })

async function visibleOnPhone(page, control) {
  const box = await control.boundingBox()
  const { width, height } = page.viewportSize()
  assert.ok(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= width + 1 && box.y + box.height <= height + 1,
    control + ' clipped at ' + width + 'x' + height + ' ' + JSON.stringify(box))
}

test('appearance follows both tabs without switching residents, sending drafts or losing history', async t => {
  const { start } = await import('../start.mjs')
  const browser = await chromium.launch({ channel: 'chrome' })
  const house = await start({ port: 0, config: { life: false } })
  const context = await browser.newContext({ viewport: { width: 1360, height: 840 }, locale: 'zh-CN' })
  context.setDefaultTimeout(12_000)
  const errors = []
  context.on('page', page => page.on('pageerror', e => errors.push(e.message)))
  context.on('response', res => { if (!res.ok() && res.status() !== 304) errors.push(res.url()) })
  t.after(async () => {
    await browser.close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  const home = await context.newPage()
  const chat = await context.newPage()
  await chat.setViewportSize({ width: 360, height: 740 })
  await home.goto(house.url)
  await chat.goto(house.url + '/#chat/gpt')
  await editor(home).fill('Claude 的草稿')
  await editor(chat).fill('你好')
  await button(chat, '发送').click()
  const reply = chat.getByRole('log').locator('article.assistant .body').filter({ hasText: 'GPT' })
  await reply.waitFor()
  await editor(chat).fill('GPT 的草稿')

  async function check(skin, mode) {
    for (const page of [home, chat]) {
      await page.locator('html[data-skin="' + skin + '"][data-theme="' + mode + '"]').waitFor()
      assert.equal(await page.locator('[data-skin-choice][aria-pressed=true]').getAttribute('data-skin-choice'), skin)
      assert.equal(await page.locator('[data-mode][aria-pressed=true]').getAttribute('data-mode'), mode)
    }
    assert.equal(await home.locator('#actor').inputValue(), 'claude')
    assert.equal(await chat.locator('#actor').inputValue(), 'gpt')
    assert.equal(await editor(home).inputValue(), 'Claude 的草稿')
    assert.equal(await editor(chat).inputValue(), 'GPT 的草稿')
    assert.equal(chat.url(), house.url + '/#chat/gpt')
    assert.equal(await reply.count(), 1)
    assert.equal(await home.locator('#portrait .talk-to-resident img').isVisible(), skin !== 'plain', 'portrait for ' + skin)
    if (skin !== 'plain') {
      const background = await home.locator('.landscape').evaluate(el => getComputedStyle(el).backgroundImage)
      assert.ok(background.includes('/art/' + skin + '.webp'), 'scene for ' + skin)
    }
    await visibleOnPhone(chat, editor(chat))
    await visibleOnPhone(chat, button(chat, '发送'))
    await visibleOnPhone(chat, button(chat, '切换外观'))
    await visibleOnPhone(chat, button(chat, mode === 'dark' ? '浅色模式' : '深色模式'))
  }

  await check('coast', 'light')
  await home.locator('#portrait .talk-to-resident img').evaluate(image => image.decode())
  await button(chat, '切换外观').click()
  const picker = chat.getByRole('dialog', { name: '外观' })
  for (const skin of ['coast', 'signal', 'plain'])
    await visibleOnPhone(chat, picker.locator('[data-skin-choice="' + skin + '"]'))
  await button(picker, '深色').click()
  await check('coast', 'dark')
  await picker.locator('[data-skin-choice=signal]').click()
  await check('signal', 'dark')
  await button(chat, '浅色模式').click()
  await check('signal', 'light')
  await button(home, '切换外观').click()
  await home.locator('[data-skin-choice=coast]').click()
  await check('coast', 'light')
  await button(home, '切换外观').click()
  await home.locator('[data-skin-choice=plain]').click()
  await check('plain', 'light')
  await button(home, '深色模式').click()
  await check('plain', 'dark')

  assert.deepEqual(await home.evaluate(() => [localStorage.getItem('bh-skin'), localStorage.getItem('bh-theme')]),
    ['plain', 'dark'])
  await chat.reload()
  await reply.waitFor()
  await chat.locator('html[data-skin=plain][data-theme=dark]').waitFor()
  assert.equal(await chat.locator('#actor').inputValue(), 'gpt')
  const state = await (await context.request.get(house.url + '/api/state')).json()
  assert.deepEqual(state.messages.map(m => [m.role, m.from]), [['gpt', 'user'], ['gpt', 'assistant']])
  assert.equal(await editor(home).inputValue(), 'Claude 的草稿')
})
