// Optional: node --test next/test/model-cost-browser.cjs with Playwright and local Chrome.
const assert = require('node:assert/strict')
const { test } = require('node:test')
const { chromium } = require('playwright')

test('model cost notices follow the chat choice, selected duties, lead and actual device', async t => {
  const { start } = await import('../start.mjs')
  const models = {
    'Qwen-local': { type: 'chat' }, 'MiniCPM-local': { type: 'chat' },
    writer: { type: 'chat' }, coder: { type: 'cli' },
  }
  const devices = { desk: { token: crypto.randomUUID(), name: '书房', models: ['Qwen-local'] } }
  const house = await start({ port: 0, localAI: true,
    config: { life: false, users: { me: { models, devices, defaultModel: 'Qwen-local' } } },
    generate: assert.fail, execute: assert.fail,
  })
  let browser
  t.after(async () => {
    await browser?.close()
    await house.close()
  })
  browser = await chromium.launch({ channel: 'chrome' })
  const page = await browser.newPage({ locale: 'zh-CN' })
  page.setDefaultTimeout(10_000)
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  page.on('request', r => { if (r.method() === 'POST') errors.push(r.url()) })
  const dialog = page.getByRole('dialog')
  const local = /本机 CPU.*(?:不消耗|无需账号)/
  async function metered(pattern) {
    const text = await dialog.innerText()
    assert.doesNotMatch(text, local)
    assert.match(text, pattern)
  }
  await page.goto(house.url)
  await page.locator('#settingsButton').click()
  const choice = dialog.getByLabel('当前页面的聊天模型')
  assert.match(await dialog.innerText(), local)
  await choice.selectOption({ label: 'writer · 直达' })
  await metered(/可能消耗.*额度|可能产生费用/)
  await choice.selectOption('coder')
  await metered(/命令行.*额度/)
  await choice.selectOption('desk/Qwen-local')
  await metered(/电脑.*额度/)
  await choice.selectOption('')
  assert.doesNotMatch(await dialog.innerText(), /无需账号|不消耗|可能消耗/)
  await choice.selectOption({ label: 'MiniCPM-local · 直达' })
  assert.match(await dialog.innerText(), local)
  await page.keyboard.press('Escape')

  await page.locator('#assign').click()
  const kind = dialog.getByLabel('想做什么')
  const writer = dialog.getByRole('checkbox', { name: 'writer' })
  assert.match(await dialog.innerText(), local)
  await writer.check()
  await metered(/可能消耗.*额度|可能产生费用/)
  await writer.uncheck()
  assert.match(await dialog.innerText(), local)
  await dialog.getByRole('checkbox', { name: 'Qwen-local' }).uncheck()
  assert.doesNotMatch(await dialog.innerText(), /无需账号|不消耗|可能消耗/)
  await dialog.getByLabel('执行设备').selectOption('desk')
  await metered(/电脑.*额度/)
  await kind.selectOption('inventory')
  assert.doesNotMatch(await dialog.innerText(), /无需账号|不消耗|可能消耗/)
  await kind.selectOption('group')
  assert.match(await dialog.innerText(), local)
  const lead = dialog.getByLabel('最后由谁汇总')
  await lead.selectOption('desk/Qwen-local')
  await metered(/其中 1 次调用.*电脑.*额度/)
  await lead.selectOption('MiniCPM-local')
  assert.match(await dialog.innerText(), local)
  const duty = dialog.getByLabel('writer 的分工')
  await duty.fill('核对费用')
  await metered(/其中 1 次调用.*可能消耗.*额度/)
  assert.equal(await page.locator('#confirm').textContent(), '开始 · 4 次调用')
  await lead.selectOption('writer')
  await metered(/其中 2 次调用.*可能消耗.*额度/)
  await lead.selectOption('Qwen-local')
  await duty.fill('  ')
  assert.match(await dialog.innerText(), local)
  assert.equal(await page.locator('#confirm').textContent(), '开始 · 3 次调用')

  // A configured HTTP model can use the same label as a bundled CPU model.
  const personal = await start({ port: 0, config: { life: false, users: { me: {
    defaultModel: 'Qwen-local', models: { 'Qwen-local': { type: 'chat' }, codex: { type: 'chat' } },
  } } }, generate: assert.fail, execute: assert.fail })
  t.after(() => personal.close())
  await page.goto(personal.url)
  await page.locator('#settingsButton').click()
  await metered(/可能消耗.*额度/)
  assert.doesNotMatch(await dialog.innerText(), /使用当前 CLI 账号/)
  assert.deepEqual(errors, [])
})
