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
  await metered(/命令行.*额度.*一次派发可能触发多次模型请求/)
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
  const coder = dialog.getByRole('checkbox', { name: 'coder' })
  async function textOnly(names) {
    const notices = (await dialog.innerText()).split('\n').filter(line => line.includes('仅返回文本'))
    assert.deepEqual(notices, names ? [names + ' 仅返回文本，无法操作本机文件或运行测试。'] : [])
  }
  assert.match(await dialog.innerText(), local)
  await textOnly('Qwen-local')
  await writer.check()
  await metered(/可能消耗.*额度|可能产生费用/)
  assert.doesNotMatch(await dialog.innerText(), /一次派发可能触发多次模型请求/)
  await coder.check()
  await metered(/其中 2 次派发.*一次派发可能触发多次模型请求/)
  await textOnly('Qwen-local、writer')
  await writer.uncheck()
  await dialog.getByRole('checkbox', { name: 'Qwen-local' }).uncheck()
  await textOnly()
  await metered(/命令行.*额度/)
  await coder.uncheck()
  assert.doesNotMatch(await dialog.innerText(), /无需账号|不消耗|可能消耗/)
  await textOnly()
  await dialog.getByRole('checkbox', { name: 'Qwen-local' }).check()
  assert.match(await dialog.innerText(), local)
  await dialog.getByLabel('执行设备').selectOption('desk')
  await metered(/电脑.*额度/)
  await textOnly()
  await kind.selectOption('inventory')
  assert.doesNotMatch(await dialog.innerText(), /无需账号|不消耗|可能消耗/)
  await kind.selectOption('group')
  const lead = dialog.getByLabel('最后由谁汇总')
  assert.equal(await lead.inputValue(),'')
  assert.ok(await page.locator('#confirm').isDisabled())
  for (const [name,text] of [['Qwen-local','核对数量'],['MiniCPM-local','核对来源']]) {
    const input=dialog.getByLabel(name+' 的分工',{exact:true})
    assert.equal(await input.inputValue(),'')
    await input.fill(text)
  }
  assert.ok(await page.locator('#confirm').isDisabled())
  await lead.selectOption('Qwen-local')
  assert.ok(await page.locator('#confirm').isEnabled())
  assert.match(await dialog.innerText(), local)
  await textOnly('Qwen-local、MiniCPM-local')
  await lead.selectOption('desk/Qwen-local')
  await metered(/其中 1 次派发.*电脑.*额度.*一次派发可能触发多次模型请求/)
  await textOnly('Qwen-local、MiniCPM-local')
  await lead.selectOption('MiniCPM-local')
  assert.match(await dialog.innerText(), local)
  const duty = dialog.getByLabel('writer 的分工')
  await duty.fill('核对费用')
  await metered(/其中 1 次派发.*可能消耗.*额度/)
  assert.equal(await page.locator('#confirm').textContent(), '开始 · 4 次派发')
  await lead.selectOption('writer')
  await metered(/其中 2 次派发.*可能消耗.*额度/)
  await textOnly('Qwen-local、MiniCPM-local、writer')
  await lead.selectOption('Qwen-local')
  await duty.fill('  ')
  await textOnly('Qwen-local、MiniCPM-local')
  assert.match(await dialog.innerText(), local)
  assert.equal(await page.locator('#confirm').textContent(), '开始 · 3 次派发')
  await kind.selectOption('inventory')
  await textOnly()

  // A configured HTTP model can use the same label as a bundled CPU model.
  const personal = await start({ port: 0, config: { life: false, users: { me: {
    defaultModel: 'Qwen-local', models: { 'Qwen-local': { type: 'chat' }, codex: { type: 'anthropic' } },
  } } }, generate: assert.fail, execute: assert.fail })
  t.after(() => personal.close())
  await page.goto(personal.url)
  await page.locator('#settingsButton').click()
  await metered(/可能消耗.*额度/)
  assert.doesNotMatch(await dialog.innerText(), /使用当前 CLI 账号/)
  await page.keyboard.press('Escape')
  await page.locator('#assign').click()
  await dialog.getByRole('checkbox', { name: 'codex' }).check()
  await textOnly('Qwen-local、codex')
  assert.deepEqual(errors, [])
})
